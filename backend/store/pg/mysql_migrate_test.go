package pg

import (
	"testing"
	"testing/fstest"
)

func TestSplitSQLStatementsEmbedded(t *testing.T) {
	ms, err := loadMySQLMigrations(fstest.MapFS{
		"migration_mysql/000001_a.sql": {Data: []byte("-- c\nCREATE TABLE a (x VARCHAR(3) DEFAULT ';');\n\nINSERT INTO a VALUES ('x;\ny');\n")},
	})
	if err != nil || len(ms) != 1 || len(ms[0].statements) != 2 {
		t.Fatalf("%+v %v", ms, err)
	}
}
