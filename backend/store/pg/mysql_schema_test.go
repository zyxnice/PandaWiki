package pg

import (
	"strings"
	"testing"
)

func TestExpectedMySQLSchemaParsesMigrations(t *testing.T) {
	migrations, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	s, err := expectedMySQLSchema(migrations)
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string]bool{}
	cols := map[string]mysqlColumn{}
	for _, c := range s.columns {
		tables[c.table] = true
		cols[c.table+"."+c.name] = c
	}
	if len(tables) != 45 {
		t.Fatalf("%d tables parsed, want 45", len(tables))
	}
	primaries := 0
	for _, idx := range s.indexes {
		if idx.primary {
			primaries++
		}
	}
	if primaries != len(tables) {
		t.Fatalf("%d primary keys for %d tables", primaries, len(tables))
	}
	if c := cols["auths.wecom_union_id"]; c.dataType != "varbinary" || c.length != 191 || !c.nullable ||
		c.generated != "ifsource_type='wecom',union_id,null" {
		t.Fatalf("generated column: %+v", c)
	}
	if c := cols["api_tokens.token"]; c.dataType != "varbinary" || c.nullable {
		t.Fatalf("token: %+v", c)
	}
	if c := cols["node_releases.updated_at"]; c.dataType != "datetime" || c.precision != 6 || c.nullable {
		t.Fatalf("node_releases.updated_at: %+v", c)
	}
	if c := cols["settings.key"]; c.dataType != "varchar" || c.length != 191 {
		t.Fatalf("settings.key: %+v", c)
	}
	if c := cols["conversation_message_sources.node_id"]; c.dataType != "varbinary" || c.length != 191 || c.nullable {
		t.Fatalf("conversation_message_sources.node_id: %+v", c)
	}
	if c := cols["node_draft_snapshots.content"]; c.dataType != "longtext" || !c.nullable {
		t.Fatalf("node_draft_snapshots.content: %+v", c)
	}
	if c := cols["node_draft_snapshots.version"]; c.dataType != "varbinary" || c.length != 64 || c.nullable {
		t.Fatalf("node_draft_snapshots.version: %+v", c)
	}
	if c := cols["node_acl_inherits.inherit"]; c.dataType != "tinyint" || c.nullable {
		t.Fatalf("node_acl_inherits.inherit: %+v", c)
	}
	if c := cols["contribute_reviews.pending_slot"]; c.dataType != "int" || !c.nullable {
		t.Fatalf("contribute_reviews.pending_slot: %+v", c)
	}
	if c := cols["wecom_dept_syncs.run_id"]; c.dataType != "varbinary" || c.length != 64 || c.nullable {
		t.Fatalf("wecom_dept_syncs.run_id: %+v", c)
	}
	if c := cols["wecom_dept_groups.disabled_at"]; c.dataType != "datetime" || c.precision != 6 || !c.nullable {
		t.Fatalf("wecom_dept_groups.disabled_at: %+v", c)
	}
	if c := cols["file_refs.key_hash"]; c.dataType != "varbinary" || c.length != 64 || c.nullable {
		t.Fatalf("file_refs.key_hash: %+v", c)
	}
	if c := cols["mcp_audit_logs.id"]; c.dataType != "bigint" || c.nullable {
		t.Fatalf("mcp_audit_logs.id: %+v", c)
	}
	if c := cols["mcp_audit_logs.user_agent"]; c.dataType != "varchar" || c.length != 255 || c.nullable {
		t.Fatalf("mcp_audit_logs.user_agent: %+v", c)
	}
	if c := cols["mcp_audit_logs.created_at"]; c.dataType != "datetime" || c.precision != 6 || c.nullable {
		t.Fatalf("mcp_audit_logs.created_at: %+v", c)
	}
	if c := cols["mcp_tokens.token_hash"]; c.dataType != "varbinary" || c.length != 64 || c.nullable {
		t.Fatalf("mcp_tokens.token_hash: %+v", c)
	}
	if c := cols["mcp_tokens.expires_at"]; c.dataType != "datetime" || c.precision != 6 || c.nullable {
		t.Fatalf("mcp_tokens.expires_at: %+v", c)
	}
	hashUnique := false
	for _, idx := range s.indexes {
		if idx.table == "mcp_tokens" && idx.unique && strings.Join(idx.columns, ",") == "token_hash" {
			hashUnique = true
		}
	}
	if !hashUnique {
		t.Fatal("mcp_tokens.token_hash is not unique")
	}
	found := false
	for _, idx := range s.indexes {
		if idx.table == "auths" && idx.unique && strings.Join(idx.columns, ",") == "kb_id,wecom_union_id" {
			found = true
		}
	}
	if !found || len(s.fks) != 1 || s.fks[0].onDelete != "CASCADE" {
		t.Fatalf("keys: auths unique found=%t fks=%+v", found, s.fks)
	}
	// MySQL's rewritten forms on 5.7 and 8.0
	for _, live := range []string{"if((`source_type` = 'wecom'),`union_id`,NULL)", "if((`source_type` = _utf8mb4\\'wecom\\'),`union_id`,NULL)"} {
		if normaliseGenerationExpr(live) != cols["auths.wecom_union_id"].generated {
			t.Fatalf("%q normalises to %q", live, normaliseGenerationExpr(live))
		}
	}
}

func TestExpectedMySQLSchemaRejectsUnknownStatements(t *testing.T) {
	if _, err := expectedMySQLSchema([]mysqlMigration{{version: 2, name: "000002_x.sql", statements: []string{"ALTER TABLE users ADD COLUMN x INT"}}}); err == nil {
		t.Fatal("ALTER TABLE accepted")
	}
	if _, err := expectedMySQLSchema([]mysqlMigration{{version: 2, name: "000002_x.sql", statements: []string{"CREATE TABLE t (\n  id SERIAL NOT NULL WEIRD,\n  PRIMARY KEY (id)\n) ENGINE=InnoDB"}}}); err != nil {
		t.Fatal(err) // SERIAL parses as a type word; only unparsable lines fail
	}
	if _, err := expectedMySQLSchema([]mysqlMigration{{version: 2, name: "000002_x.sql", statements: []string{"CREATE TABLE t (\n  id VARCHAR NOT NULL,\n  PRIMARY KEY (id)\n) ENGINE=InnoDB"}}}); err == nil {
		t.Fatal("VARCHAR without length accepted")
	}
	// the retrieval range is not parsed
	if _, err := expectedMySQLSchema([]mysqlMigration{{version: 100, name: "000100_x.sql", statements: []string{"ALTER TABLE x ADD y INT"}}}); err != nil {
		t.Fatal(err)
	}
}
