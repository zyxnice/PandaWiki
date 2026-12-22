package pg

import (
	"math"
	"testing"
)

// The retrieval migrations parse into an expected schema covering every
// rag_* table (unparseable definitions would fail here, not at start-up).
func TestExpectedRetrievalSchema(t *testing.T) {
	migrations, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		t.Fatal(err)
	}
	s, err := expectedMySQLSchemaRange(migrations, 100, math.MaxInt)
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string]bool{}
	for _, c := range s.columns {
		tables[c.table] = true
	}
	for _, want := range []string{"rag_datasets", "rag_documents", "rag_chunks", "rag_changes", "rag_models"} {
		if !tables[want] {
			t.Errorf("%s missing from the expected retrieval schema", want)
		}
	}
	for c := range tables {
		if len(c) < 4 || c[:4] != "rag_" {
			t.Errorf("business table %s in the retrieval schema", c)
		}
	}
	core, err := expectedMySQLSchema(migrations)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range core.columns {
		if len(c.table) >= 4 && c.table[:4] == "rag_" {
			t.Fatalf("retrieval table %s in the business schema", c.table)
		}
	}
}
