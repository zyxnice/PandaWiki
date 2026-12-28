//go:build integration

package pg

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/chaitin/panda-wiki/config"
)

//	PW_IT_MYSQL_DSN=user:pass@tcp(host:3306)/db PW_IT_MYSQL_ADMIN_DSN=root:...@tcp(host:3306)/ \
//	  go test -tags integration ./store/pg -run MySQL
func itMySQLDSN(t *testing.T) (raw, dbName string) {
	t.Helper()
	raw = os.Getenv("PW_IT_MYSQL_DSN")
	if raw == "" {
		t.Skip("PW_IT_MYSQL_DSN not set")
	}
	cfg, err := mysqldriver.ParseDSN(raw)
	if err != nil {
		t.Fatal(err)
	}
	return raw, cfg.DBName
}

func openMySQL(t *testing.T) *sql.DB {
	t.Helper()
	raw, _ := itMySQLDSN(t)
	dsn, err := mysqlDSN(raw, defaultMySQLQueryTimeout)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func mysqlTestConfig(raw, dbName string, timeoutSeconds int) *config.Config {
	return &config.Config{DB: config.DBConfig{Driver: config.DBDriverMySQL, MySQLDSN: raw, MySQLDatabase: dbName, QueryTimeoutSeconds: timeoutSeconds}}
}

func TestIntegrationMySQLMigrateConcurrentAndRerun(t *testing.T) {
	raw, dbName := itMySQLDSN(t)
	db := openMySQL(t)
	ctx := context.Background()

	// several api replicas starting at once
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- setupMySQL(ctx, raw, dbName)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + mysqlMigrationTable + " WHERE version < 100").Scan(&n); err != nil {
		t.Fatal(err)
	}
	var mine int
	for _, m := range all {
		if m.version < 100 {
			mine++
		}
	}
	if n != mine {
		t.Fatalf("recorded %d migrations, want %d", n, mine)
	}
	var goMigrations int
	if err := db.QueryRow("SELECT COUNT(*) FROM migrations").Scan(&goMigrations); err != nil || goMigrations != 5 {
		t.Fatalf("seeded go migrations: %d %v", goMigrations, err)
	}

	// A migration that dies half way (DDL is not transactional) is simply
	// re-run from the start.
	bad := []mysqlMigration{{version: 99001, name: "999001_it.sql", statements: []string{
		"CREATE TABLE IF NOT EXISTS pw_it_half (id INT PRIMARY KEY)",
		"ALTER TABLE pw_it_half ADD COLUMN a INT",
		"ALTER TABLE pw_it_half ADD INDEX idx_a (a)",
		"THIS IS NOT SQL",
	}}}
	t.Cleanup(func() {
		_, _ = db.Exec("DROP TABLE IF EXISTS pw_it_half")
		_, _ = db.Exec("DELETE FROM " + mysqlMigrationTable + " WHERE version = 99001")
	})
	if err := runMySQLSetup(ctx, raw, dbName, bad, nil); err == nil {
		t.Fatal("expected failure")
	}
	bad[0].statements[3] = "ALTER TABLE pw_it_half ADD COLUMN b INT"
	if err := runMySQLSetup(ctx, raw, dbName, bad, nil); err != nil {
		t.Fatalf("re-run after partial failure: %v", err)
	}
	if err := runMySQLSetup(ctx, raw, dbName, bad, nil); err != nil {
		t.Fatal(err)
	}
}

func newMySQLGorm(t *testing.T, timeoutSeconds int) *DB {
	t.Helper()
	raw, dbName := itMySQLDSN(t)
	db, err := NewDB(mysqlTestConfig(raw, dbName, timeoutSeconds))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// The target instance runs with sql_mode=” (silent truncation) and
// collation_server=utf8mb4_general_ci; PandaWiki sets strict mode per session
// and declares utf8mb4_bin on every table.
func TestIntegrationMySQLSessionAndStrictMode(t *testing.T) {
	db := newMySQLGorm(t, 0)
	ctx := context.Background()
	var mode, tz string
	var maxExec int64
	if err := db.WithContext(ctx).Raw("SELECT @@SESSION.sql_mode, @@SESSION.time_zone, @@SESSION.max_execution_time").Row().Scan(&mode, &tz, &maxExec); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mode, "STRICT_TRANS_TABLES") || tz != "+00:00" || maxExec != 10000 {
		t.Fatalf("session: sql_mode=%q time_zone=%q max_execution_time=%d", mode, tz, maxExec)
	}
	sqlDB, _ := db.DB.DB()
	if got := sqlDB.Stats().MaxOpenConnections; got != 10 {
		t.Fatalf("max open conns %d, want 10", got)
	}

	// too long for VARCHAR(255): rejected instead of silently truncated
	err := db.WithContext(ctx).Exec("INSERT INTO navs (id, name, kb_id) VALUES (?, ?, ?)", "it-strict-"+strings.Repeat("x", 10), strings.Repeat("长", 256), "kb").Error
	var myErr *mysqldriver.MySQLError
	if !errors.As(err, &myErr) || myErr.Number != 1406 {
		t.Fatalf("over-long value: %v", err)
	}
	// invalid JSON is rejected
	if err := db.WithContext(ctx).Exec("INSERT INTO settings (kb_id, `key`, value) VALUES ('kb', 'it-bad-json', ?)", "{not json").Error; err == nil {
		t.Fatal("invalid JSON accepted")
	}
	// every PandaWiki table compares case- and trailing-space-sensitively
	var tables []string
	if err := db.WithContext(ctx).Raw(`SELECT table_name FROM information_schema.tables
WHERE table_schema = DATABASE() AND table_collation <> 'utf8mb4_bin'`).Scan(&tables).Error; err != nil {
		t.Fatal(err)
	}
	if len(tables) > 0 {
		t.Fatalf("tables without utf8mb4_bin: %v", tables)
	}
	var cols []string
	if err := db.WithContext(ctx).Raw(`SELECT CONCAT(table_name, '.', column_name) FROM information_schema.columns
WHERE table_schema = DATABASE() AND collation_name IS NOT NULL AND collation_name <> 'utf8mb4_bin'`).Scan(&cols).Error; err != nil {
		t.Fatal(err)
	}
	if len(cols) > 0 {
		t.Fatalf("columns without utf8mb4_bin: %v", cols)
	}
	// identifiers are binary: trailing spaces and case matter, as in PostgreSQL
	tok := "it-tok-" + strings.Repeat("A", 8)
	if err := db.WithContext(ctx).Exec("INSERT INTO api_tokens (id, kb_id, name, user_id, token, permission) VALUES (?, 'kb', 'n', 'u', ?, 'p')", tok, tok).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM api_tokens WHERE id = ?", tok) })
	for _, probe := range []string{tok + " ", strings.ToLower(tok)} {
		var n int64
		if err := db.WithContext(ctx).Raw("SELECT COUNT(*) FROM api_tokens WHERE token = ?", probe).Scan(&n).Error; err != nil || n != 0 {
			t.Fatalf("token %q matched %d rows (%v)", probe, n, err)
		}
	}
	if err := db.WithContext(ctx).Exec("INSERT INTO api_tokens (id, kb_id, name, user_id, token, permission) VALUES (?, 'kb', 'n', 'u', ?, 'p')", tok+" ", tok+" ").Error; err != nil {
		t.Fatalf("token differing only by a trailing space must be distinct: %v", err)
	}
	t.Cleanup(func() { db.Exec("DELETE FROM api_tokens WHERE id = ?", tok+" ") })
}

// A slow statement is cancelled by the per-statement timeout instead of
// holding a connection.
func TestIntegrationMySQLStatementTimeout(t *testing.T) {
	db := newMySQLGorm(t, 1)
	start := time.Now()
	var v []int
	err := db.WithContext(context.Background()).Raw("SELECT SLEEP(5)").Find(&v).Error
	if err == nil && (len(v) == 0 || v[0] == 0) {
		t.Fatalf("SLEEP(5) finished normally in %s", time.Since(start))
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("statement not cut off: %s (%v)", time.Since(start), err)
	}
	// the pool is still usable afterwards
	var one int
	if err := db.WithContext(context.Background()).Raw("SELECT 1").Scan(&one).Error; err != nil || one != 1 {
		t.Fatalf("after timeout: %v", err)
	}
}

// An unreachable database fails start-up quickly instead of retrying forever.
func TestMySQLUnreachableFailsFast(t *testing.T) {
	start := time.Now()
	_, err := NewDB(mysqlTestConfig("pw:pw@tcp(127.0.0.1:1)/pw", "pw", 0))
	if err == nil {
		t.Fatal("expected an error")
	}
	if time.Since(start) > 15*time.Second {
		t.Fatalf("took %s", time.Since(start))
	}
}

// Rolling back the image: a binary built before migration 4 (draft
// snapshots), 6 (permission inheritance), 7 (contribution reviews), 9 (last
// use of API tokens), 10 (WeCom department sync), 11 (attachment access)
// 12 (readers' MCP keys) or 13 (share links) still starts on a database a newer one migrated. Tables and versions it
// does not know are left alone and not verified.
func TestIntegrationMySQLOlderImageStartsOnNewerSchema(t *testing.T) {
	raw, dbName := itMySQLDSN(t)
	ctx := context.Background()
	if err := setupMySQL(ctx, raw, dbName); err != nil {
		t.Fatal(err)
	}
	all, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		before int
		table  string
	}{{4, "node_draft_snapshots"}, {6, "node_acl_inherits"}, {7, "contribute_reviews"}, {9, "api_token_uses"}, {10, "wecom_dept_syncs"}, {11, "file_refs"}, {12, "mcp_reader_tokens"}, {13, "share_links"}} {
		var older []mysqlMigration
		for _, m := range all {
			if m.version < c.before || m.version >= 100 {
				older = append(older, m)
			}
		}
		if len(older) == len(all) {
			t.Fatalf("migration %d not found", c.before)
		}
		expect, err := expectedMySQLSchema(older)
		if err != nil {
			t.Fatal(err)
		}
		if err := runMySQLSetup(ctx, raw, dbName, older, expect); err != nil {
			t.Fatalf("image older than migration %d refused the migrated database: %v", c.before, err)
		}
		var n int
		if err := openMySQL(t).QueryRow("SELECT COUNT(*) FROM " + c.table).Scan(&n); err != nil {
			t.Fatalf("%s: %v", c.table, err)
		}
	}
}

// A database that images without contributions brought to migration 11 (the
// numbers up to it, except 7) gets migration 7 from the next image: what has
// run is recorded by number, not as "up to 11".
func TestIntegrationMySQLFillsInMissedMigration(t *testing.T) {
	raw, dbName := itMySQLDSN(t)
	db, ctx := openMySQL(t), context.Background()
	if err := setupMySQL(ctx, raw, dbName); err != nil {
		t.Fatal(err)
	}
	all, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	var without []mysqlMigration
	for _, m := range all {
		if m.version != 7 {
			without = append(without, m)
		}
	}
	for _, q := range []string{"DROP TABLE contribute_reviews", "DELETE FROM " + mysqlMigrationTable + " WHERE version = 7"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	versions := func() map[int]bool {
		t.Helper()
		rows, err := db.Query("SELECT version FROM " + mysqlMigrationTable)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[int]bool{}
		for rows.Next() {
			var v int
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out[v] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	expect, err := expectedMySQLSchema(without)
	if err != nil {
		t.Fatal(err)
	}
	if err := runMySQLSetup(ctx, raw, dbName, without, expect); err != nil {
		t.Fatalf("image without contributions: %v", err)
	}
	if v := versions(); v[7] || !v[9] || !v[10] || !v[11] {
		t.Fatalf("recorded before the upgrade: %v", v)
	}

	// setupMySQL also compares every table with the migrations
	if err := setupMySQL(ctx, raw, dbName); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if v := versions(); !v[7] || len(v) != len(all) {
		t.Fatalf("recorded after the upgrade: %v", v)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM contribute_reviews").Scan(&n); err != nil {
		t.Fatal(err)
	}
}
