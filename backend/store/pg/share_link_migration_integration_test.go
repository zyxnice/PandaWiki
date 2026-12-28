//go:build integration

package pg

import (
	"context"
	"os"
	"testing"

	"github.com/chaitin/panda-wiki/internal/mysqlit"
)

// TestIntegrationMySQLShareLinkMigration, on a database of its own that an
// image without share links made: upgrade, start again, go back to that
// image, up again, the rollback script and up again. PostgreSQL:
// repo/pg/share_link_migration_integration_test.go.
func TestIntegrationMySQLShareLinkMigration(t *testing.T) {
	name, dsn := mysqlit.NewDatabase(t, "share")
	all, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	var older []mysqlMigration
	for _, m := range all {
		if m.version != 13 {
			older = append(older, m)
		}
	}
	if len(older) != len(all)-1 {
		t.Fatal("no migration 13")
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
		tables   = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name IN ('share_links', 'share_link_settings', 'share_link_visits', 'share_link_audits')"
		links    = "SELECT COUNT(*) FROM share_links"
		existing = "SELECT COUNT(*) FROM kb_users WHERE kb_id = 'old'"
	)

	start("older image, new database", older)
	count(tables, 0)
	mysqlit.Exec(t, dsn, "INSERT INTO kb_users (kb_id, user_id, perm) VALUES ('old', 'u', 'full_control')")
	start("upgrade", all)
	count(tables, 4)
	mysqlit.Exec(t, dsn, "INSERT INTO share_links (id, kb_id, node_id, node_name, node_type, token_hash, token_prefix, creator_id) VALUES ('l', 'kb', 'n', 'name', 2, 'h', 'abcdef', 'u')")
	mysqlit.Exec(t, dsn, "INSERT INTO share_link_visits (link_id, kb_id, kind, created_at) VALUES ('l', 'kb', 'view', NOW())")
	// a second link with the same token hash is refused
	if _, err := db.Exec("INSERT INTO share_links (id, kb_id, node_id, node_name, node_type, token_hash, token_prefix, creator_id) VALUES ('l2', 'kb', 'n', 'name', 2, 'h', 'abcdef', 'u')"); err == nil {
		t.Fatal("two links with one token")
	}
	start("again", all)
	start("back to the older image", older)
	start("up again", all)
	count(links, 1)
	count(existing, 1)

	b, err := os.ReadFile("migration_mysql_down/000013_create_share_links.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range splitSQLStatements(string(b)) {
		mysqlit.Exec(t, dsn, q)
	}
	count(tables, 0)
	start("after the rollback script", all)
	count(links, 0)
	count(existing, 1)
}
