//go:build integration

package pg

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

// PW_IT_MYSQL_DSN=user:pass@tcp(host:3306)/db go test -tags integration ./store/pg -run MySQL
func openMySQL(t *testing.T) *sql.DB {
	t.Helper()
	raw := os.Getenv("PW_IT_MYSQL_DSN")
	if raw == "" {
		t.Skip("PW_IT_MYSQL_DSN not set")
	}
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

func TestIntegrationMySQLMigrateConcurrentAndRerun(t *testing.T) {
	db := openMySQL(t)
	ctx := context.Background()

	// several api replicas starting at once
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- MigrateMySQL(ctx, db)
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
	if err := migrateMySQL(ctx, db, bad); err == nil {
		t.Fatal("expected failure")
	}
	bad[0].statements[3] = "ALTER TABLE pw_it_half ADD COLUMN b INT"
	if err := migrateMySQL(ctx, db, bad); err != nil {
		t.Fatalf("re-run after partial failure: %v", err)
	}
	if err := migrateMySQL(ctx, db, bad); err != nil {
		t.Fatal(err)
	}
}
