//go:build integration

package pg

import (
	"context"
	"testing"

	"github.com/chaitin/panda-wiki/internal/mysqlit"
)

// Rolling back the image after migration 5 (MCP audit log): a binary
// without it starts on the migrated database and leaves the table alone.
func TestIntegrationMySQLImageWithoutMCPAuditStarts(t *testing.T) {
	name, dsn := mysqlit.NewDatabase(t, "mcpaudit")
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
	var older []mysqlMigration
	for _, m := range all {
		if m.version != 5 {
			older = append(older, m)
		}
	}
	if len(older) == len(all) {
		t.Fatal("migration 5 not found")
	}
	expectOlder, err := expectedMySQLSchema(older)
	if err != nil {
		t.Fatal(err)
	}
	if err := runMySQLSetup(ctx, dsn, name, older, expectOlder); err != nil {
		t.Fatalf("image without migration 5 refused the migrated database: %v", err)
	}
	var n int
	if err := openDSN(t, dsn).QueryRow("SELECT COUNT(*) FROM mcp_audit_logs").Scan(&n); err != nil {
		t.Fatalf("mcp_audit_logs after the older start: %v", err)
	}
}
