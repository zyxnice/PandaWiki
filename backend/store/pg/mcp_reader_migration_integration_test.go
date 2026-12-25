//go:build integration

package pg

import (
	"context"
	"os"
	"testing"

	"github.com/chaitin/panda-wiki/internal/mysqlit"
)

// TestIntegrationMySQLMCPReaderMigration, on a database of its own that an
// image without readers' keys made: upgrade, start again, go back to that
// image, up again, the rollback script and up again. (A new database is what
// the other tests start with.) PostgreSQL:
// repo/pg/mcp_reader_migration_integration_test.go.
func TestIntegrationMySQLMCPReaderMigration(t *testing.T) {
	name, dsn := mysqlit.NewDatabase(t, "reader")
	all, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	var older []mysqlMigration
	for _, m := range all {
		if m.version != 12 {
			older = append(older, m)
		}
	}
	if len(older) != len(all)-1 {
		t.Fatal("no migration 12")
	}
	start := func(what string, migrations []mysqlMigration) {
		t.Helper()
		expect, err := expectedMySQLSchema(migrations)
		if err != nil {
			t.Fatal(err)
		}
		if err := runMySQLSetup(context.Background(), dsn, name, migrations, expect); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	db := openDSN(t, dsn)
	count := func(q string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d (%v), want %d", q, n, err, want)
		}
	}
	const (
		tables   = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name IN ('mcp_reader_tokens', 'mcp_reader_settings')"
		keys     = "SELECT COUNT(*) FROM mcp_reader_tokens"
		existing = "SELECT COUNT(*) FROM kb_users WHERE kb_id = 'old'"
	)

	start("older image, new database", older)
	count(tables, 0)
	mysqlit.Exec(t, dsn, "INSERT INTO kb_users (kb_id, user_id, perm) VALUES ('old', 'u', 'full_control')")
	start("upgrade", all)
	count(tables, 2)
	mysqlit.Exec(t, dsn, "INSERT INTO mcp_reader_tokens (id, kb_id, auth_id, wecom_userid, name, token_hash, token_prefix, expires_at) VALUES ('k', 'kb', 1, 'jia', 'n', 'h', 'pwread_x', NOW())")
	start("again", all)
	start("back to the older image", older)
	start("up again", all)
	count(keys, 1)
	count(existing, 1)

	b, err := os.ReadFile("migration_mysql_down/000012_create_mcp_reader.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range splitSQLStatements(string(b)) {
		mysqlit.Exec(t, dsn, q)
	}
	count(tables, 0)
	start("after the rollback script", all)
	count(keys, 0)
	count(existing, 1)
}
