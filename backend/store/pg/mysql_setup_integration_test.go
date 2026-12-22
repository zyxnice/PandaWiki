//go:build integration

package pg

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"

	"github.com/chaitin/panda-wiki/internal/mysqlit"
)

// H1: a DSN that points at another service's database must be refused before
// a single object is created or a row written, whatever names its tables have.
func TestIntegrationMySQLRefusesForeignDatabase(t *testing.T) {
	biz, bizDSN := mysqlit.NewDatabase(t, "biz")
	mysqlit.SeedBusinessTables(t, bizDSN)

	// a database whose only "marker" is a same-named table without PandaWiki's
	// comment, next to business tables
	fake, fakeDSN := mysqlit.NewDatabase(t, "fake")
	mysqlit.SeedBusinessTables(t, fakeDSN)
	mysqlit.Exec(t, fakeDSN, "CREATE TABLE "+mysqlOwnerTable+" (id TINYINT NOT NULL PRIMARY KEY) ENGINE=InnoDB COMMENT='ours'")

	// an empty database with only a same-named table
	lone, loneDSN := mysqlit.NewDatabase(t, "lone")
	mysqlit.Exec(t, loneDSN, "CREATE TABLE "+mysqlOwnerTable+" (id TINYINT NOT NULL PRIMARY KEY) ENGINE=InnoDB")

	cases := []struct {
		name, dsn, expected string
		want                []string
	}{
		{"business tables, matching MYSQL_DATABASE", bizDSN, biz, []string{`database "` + biz + `" is not empty`, "users", "refusing"}},
		{"business tables, MYSQL_DATABASE names another database", bizDSN, "pandawiki", []string{`MYSQL_DATABASE is "pandawiki"`, `"` + biz + `"`, "refusing"}},
		{"same-named marker table without the marker comment", fakeDSN, fake, []string{"not PandaWiki's ownership marker", fake}},
		{"empty except a same-named marker table", loneDSN, lone, []string{"not PandaWiki's ownership marker", lone}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := mysqlit.Snapshot(t, c.dsn)
			_, err := NewDB(mysqlTestConfig(c.dsn, c.expected, 0))
			if err == nil {
				t.Fatal("start-up was not refused")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("error %q does not mention %q", err, w)
				}
			}
			cfg, _ := mysqldriver.ParseDSN(c.dsn)
			if strings.Contains(err.Error(), c.dsn) || (cfg.Passwd != "" && strings.Contains(err.Error(), cfg.Passwd)) {
				t.Fatalf("error leaks the DSN: %q", err)
			}
			if after := mysqlit.Snapshot(t, c.dsn); after != before {
				t.Fatalf("database changed although start-up was refused:\n--- before\n%s\n--- after\n%s", before, after)
			}
		})
	}
}

// H1: a first initialisation that dies half way is re-run on the next start
// (the marker is the first object, so the half-built database is still ours),
// and two processes initialising the same empty database are serialised.
func TestIntegrationMySQLFirstInitIsRerunnable(t *testing.T) {
	name, dsn := mysqlit.NewDatabase(t, "init")
	migrations, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	broken := append([]mysqlMigration(nil), migrations...)
	first := broken[0]
	half := len(first.statements) / 2
	first.statements = append(append([]string(nil), first.statements[:half]...), "THIS IS NOT SQL")
	broken[0] = first
	ctx := context.Background()
	if err := runMySQLSetup(ctx, dsn, name, broken, nil); err == nil {
		t.Fatal("broken migration did not fail")
	}
	var tables int
	db := openDSN(t, dsn)
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&tables); err != nil || tables < 3 {
		t.Fatalf("expected a half-built database, got %d tables (%v)", tables, err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = NewDB(mysqlTestConfig(dsn, name, 0))
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("re-run after a failed first initialisation: %v", err)
		}
	}
	var marker string
	if err := db.QueryRow("SELECT table_comment FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", mysqlOwnerTable).Scan(&marker); err != nil || marker != mysqlOwnerComment {
		t.Fatalf("marker %q (%v)", marker, err)
	}
}

// M1: whatever "already exists" hid is found by the schema verification.
func TestIntegrationMySQLSchemaDriftRefused(t *testing.T) {
	cases := []struct {
		name   string
		break_ func(t *testing.T, dsn, db string)
		want   []string
	}{
		{"unique key of the wecom upsert dropped", func(t *testing.T, dsn, _ string) {
			mysqlit.Exec(t, dsn, "ALTER TABLE auths DROP INDEX auths_wecom_kb_union_uniq")
		}, []string{"auths: missing unique key auths_wecom_kb_union_uniq (kb_id, wecom_union_id)"}},
		{"unique key replaced by a non-unique one", func(t *testing.T, dsn, _ string) {
			mysqlit.Exec(t, dsn, "ALTER TABLE api_tokens DROP INDEX api_tokens_token_key, ADD INDEX api_tokens_token_key (token)")
		}, []string{"api_tokens: missing unique key api_tokens_token_key (token)"}},
		{"identifier column made case-insensitive", func(t *testing.T, dsn, _ string) {
			mysqlit.Exec(t, dsn, "ALTER TABLE api_tokens MODIFY token VARCHAR(191) COLLATE utf8mb4_general_ci NOT NULL")
		}, []string{"api_tokens.token is varchar, want varbinary"}},
		{"text column with the server's default collation", func(t *testing.T, dsn, _ string) {
			mysqlit.Exec(t, dsn, "ALTER TABLE users MODIFY account VARCHAR(191) COLLATE utf8mb4_general_ci NULL")
		}, []string{`users.account has collation "utf8mb4_general_ci", want utf8mb4_bin`}},
		{"generated column rewritten", func(t *testing.T, dsn, _ string) {
			mysqlit.Exec(t, dsn, "ALTER TABLE auths DROP INDEX auths_wecom_kb_union_uniq",
				"ALTER TABLE auths MODIFY wecom_union_id VARBINARY(191) GENERATED ALWAYS AS (union_id) VIRTUAL",
				"ALTER TABLE auths ADD UNIQUE KEY auths_wecom_kb_union_uniq (kb_id, wecom_union_id)")
		}, []string{"auths.wecom_union_id generation expression"}},
		{"nullability changed", func(t *testing.T, dsn, _ string) {
			mysqlit.Exec(t, dsn, "ALTER TABLE node_releases MODIFY updated_at DATETIME(6) NULL")
		}, []string{"node_releases.updated_at nullable=YES, want nullable=false"}},
		{"foreign key dropped", func(t *testing.T, dsn, _ string) {
			mysqlit.Exec(t, dsn, "ALTER TABLE user_identities DROP FOREIGN KEY user_identities_user_id_fkey")
		}, []string{"user_identities: missing foreign key user_identities_user_id_fkey"}},
		{"hand-made table left from a failed first run", func(t *testing.T, dsn, db string) {
			// drop everything but the marker, as if the first run died right
			// after it, then "repair" auths by hand
			conn := openDSN(t, dsn)
			rows, err := conn.Query("SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name <> ?", mysqlOwnerTable)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for rows.Next() {
				var n string
				_ = rows.Scan(&n)
				names = append(names, n)
			}
			_ = rows.Close()
			stmts := []string{"SET FOREIGN_KEY_CHECKS = 0"}
			for _, n := range names {
				stmts = append(stmts, "DROP TABLE `"+n+"`")
			}
			stmts = append(stmts, `CREATE TABLE auths (id INT NOT NULL AUTO_INCREMENT PRIMARY KEY, user_info JSON NULL,
  union_id VARBINARY(191) NOT NULL, ip VARCHAR(64) NOT NULL, kb_id VARBINARY(191) NOT NULL, source_type VARCHAR(64) NOT NULL,
  last_login_time DATETIME(6) NOT NULL, created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`)
			mysqlit.Exec(t, dsn, stmts...)
		}, []string{"missing column auths.wecom_union_id", "auths: missing unique key auths_wecom_kb_union_uniq"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name, dsn := mysqlit.NewDatabase(t, "drift")
			if err := setupMySQL(context.Background(), dsn, name); err != nil {
				t.Fatal(err)
			}
			c.break_(t, dsn, name)
			_, err := NewDB(mysqlTestConfig(dsn, name, 0))
			if err == nil {
				t.Fatal("start-up with a drifted schema was not refused")
			}
			for _, w := range append(c.want, `schema of database "`+name+`" does not match`) {
				if !strings.Contains(err.Error(), w) {
					t.Fatalf("error %q does not mention %q", err, w)
				}
			}
		})
	}
}

// M2: a process that waits longer than the application read timeout (query
// timeout 10s + 20s) for another process's migration lock still starts.
func TestIntegrationMySQLWaitsForMigrationLock(t *testing.T) {
	if testing.Short() {
		t.Skip("waits 35s")
	}
	name, dsn := mysqlit.NewDatabase(t, "lock")
	holder := openDSN(t, dsn)
	conn, err := holder.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var got int
	if err := conn.QueryRowContext(context.Background(), "SELECT GET_LOCK(?, 0)", "pw_migrate_"+name).Scan(&got); err != nil || got != 1 {
		t.Fatalf("take lock: %d %v", got, err)
	}
	const hold = 35 * time.Second
	go func() {
		time.Sleep(hold)
		_, _ = conn.ExecContext(context.Background(), "SELECT RELEASE_LOCK(?)", "pw_migrate_"+name)
	}()
	start := time.Now()
	db, err := NewDB(mysqlTestConfig(dsn, name, 0))
	if err != nil {
		t.Fatalf("start-up while another process held the migration lock for %s: %v (after %s)", hold, err, time.Since(start))
	}
	if d := time.Since(start); d < hold {
		t.Fatalf("did not wait for the lock: %s", d)
	}
	sqlDB, _ := db.DB.DB()
	_ = sqlDB.Close()
}

// L2, L8: matched-row counts and a binary connection collation.
func TestIntegrationMySQLConnectionSemantics(t *testing.T) {
	db := newMySQLGorm(t, 0)
	ctx := context.Background()
	var coll string
	var ci int
	if err := db.WithContext(ctx).Raw("SELECT @@SESSION.collation_connection, 'a' = 'A'").Row().Scan(&coll, &ci); err != nil {
		t.Fatal(err)
	}
	if coll != "utf8mb4_bin" || ci != 0 {
		t.Fatalf("collation_connection=%s, 'a'='A' is %d", coll, ci)
	}
	// READ COMMITTED whatever the instance default is (CI: 5.7 READ-COMMITTED,
	// 8.0 REPEATABLE-READ), also inside transactions
	var iso, txIso string
	if err := db.WithContext(ctx).Raw("SELECT @@SESSION.transaction_isolation").Row().Scan(&iso); err != nil {
		t.Fatal(err)
	}
	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw("SELECT @@SESSION.transaction_isolation").Row().Scan(&txIso)
	}); err != nil {
		t.Fatal(err)
	}
	if iso != "READ-COMMITTED" || txIso != "READ-COMMITTED" {
		t.Fatalf("session isolation %q, in a transaction %q; want READ-COMMITTED", iso, txIso)
	}
	key := "it-found-rows"
	t.Cleanup(func() { db.Exec("DELETE FROM system_settings WHERE `key` = ?", key) })
	if err := db.WithContext(ctx).Exec("INSERT INTO system_settings (`key`, value, description) VALUES (?, JSON_OBJECT(), 'd')", key).Error; err != nil {
		t.Fatal(err)
	}
	// same value: PostgreSQL reports 1 matched row; so must MySQL
	res := db.WithContext(ctx).Exec("UPDATE system_settings SET description = 'd' WHERE `key` = ?", key)
	if res.Error != nil || res.RowsAffected != 1 {
		t.Fatalf("unchanged UPDATE: rows=%d err=%v", res.RowsAffected, res.Error)
	}
}

// A statement-based binlog cannot log READ COMMITTED writes (error 1665 on
// every write): start-up refuses with a clear message instead.
func TestIntegrationMySQLRefusesStatementBinlog(t *testing.T) {
	admin, _ := mysqlit.Admin(t)
	var logBin int
	var global string
	if err := admin.QueryRow("SELECT @@GLOBAL.log_bin, @@GLOBAL.binlog_format").Scan(&logBin, &global); err != nil {
		t.Fatal(err)
	}
	if logBin != 1 {
		t.Skip("binary log disabled on this instance")
	}
	name, dsn := mysqlit.NewDatabase(t, "binlog")
	if _, err := admin.Exec("SET GLOBAL binlog_format = 'STATEMENT'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("SET GLOBAL binlog_format = '" + global + "'"); err != nil {
			t.Errorf("restore binlog_format: %v", err)
		}
	})
	err := setupMySQL(context.Background(), dsn, name)
	if err == nil || !strings.Contains(err.Error(), "binlog_format is STATEMENT") {
		t.Fatalf("got %v, want a binlog_format refusal", err)
	}
	var tables int
	if err := openDSN(t, dsn).QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("refused start-up created %d tables (%v)", tables, err)
	}
}

// L3: a JSON null is SQL NULL, as with PostgreSQL ->>; the string "null" is not.
func TestIntegrationMySQLJSONTextNull(t *testing.T) {
	db := newMySQLGorm(t, 0)
	for doc, want := range map[string]*string{
		`{"score": null}`:   nil,
		`{"score": "null"}`: ptrString("null"),
		`{"other": 1}`:      nil,
		`{"score": 1}`:      ptrString("1"),
		`{"score": "a\"b"}`: ptrString(`a"b`),
	} {
		var got *string
		if err := db.Raw("SELECT "+db.JSONText("j", "score")+" FROM (SELECT CAST(? AS JSON) AS j) t", doc).Row().Scan(&got); err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Fatalf("%s: got %v, want %v", doc, deref(got), deref(want))
		}
	}
}

// L6: Raw(...).Scan goes through gorm's Row callback, which is bounded too.
func TestIntegrationMySQLRowCallbackTimeout(t *testing.T) {
	raw, dbName := itMySQLDSN(t)
	cfg := mysqlTestConfig(raw, dbName, 1)
	cfg.DB.MaxOpenConns = 1
	db, err := NewDB(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	// take max_execution_time out of the picture on the single connection
	if err := db.Exec("SET SESSION max_execution_time = 0").Error; err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var v []int
	err = db.Raw("SELECT SLEEP(4)").Scan(&v).Error
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Raw().Scan not bounded by the statement timeout: %s (err %v)", d, err)
	}
	if err == nil && len(v) == 1 && v[0] == 0 {
		t.Fatal("SLEEP finished normally")
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(err.Error(), "invalid connection") {
		t.Logf("timeout error: %v", err)
	}
	var one int
	if err := db.Raw("SELECT 1").Scan(&one).Error; err != nil || one != 1 {
		t.Fatalf("pool unusable after timeout: %v", err)
	}
}

func ptrString(s string) *string { return &s }

func deref(s *string) string {
	if s == nil {
		return "<NULL>"
	}
	return *s
}

func openDSN(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// An image older than a migration still starts on a database that a newer
// image already migrated (a rollback of the image): it applies nothing,
// ignores the newer tables and versions, and finds its own schema intact.
func TestIntegrationMySQLOlderImageStartsOnMigratedDatabase(t *testing.T) {
	name, dsn := mysqlit.NewDatabase(t, "older")
	all, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	expectAll, err := expectedMySQLSchema(all)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := runMySQLSetup(ctx, dsn, name, all, expectAll); err != nil {
		t.Fatal(err)
	}
	newest := 0
	for _, m := range all {
		if m.version < 100 && m.version > newest {
			newest = m.version
		}
	}
	var older []mysqlMigration
	for _, m := range all {
		if m.version != newest {
			older = append(older, m)
		}
	}
	expectOlder, err := expectedMySQLSchema(older)
	if err != nil {
		t.Fatal(err)
	}
	if err := runMySQLSetup(ctx, dsn, name, older, expectOlder); err != nil {
		t.Fatalf("image without migration %d refused a migrated database: %v", newest, err)
	}
	var tables int
	if err := openDSN(t, dsn).QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = 'mcp_tokens'").Scan(&tables); err != nil || tables != 1 {
		t.Fatalf("mcp_tokens after the older start: %d (%v)", tables, err)
	}
}
