//go:build integration

package pg

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/chaitin/panda-wiki/config"
	"github.com/chaitin/panda-wiki/store/pg"
)

// TestIntegrationPGMCPReaderMigration, on a database of its own: a new one, one
// an image without readers' keys (52) made, starting again, and going back to
// that image as deploy/ack/README.md 11 says and up again. What is in the
// tables stays. MySQL: store/pg/mcp_reader_migration_integration_test.go.
func TestIntegrationPGMCPReaderMigration(t *testing.T) {
	dsn := os.Getenv("PW_IT_PG_DSN")
	if dsn == "" || os.Getenv("PW_IT_MYSQL_DSN") != "" {
		t.Skip("PW_IT_PG_DSN not set")
	}
	admin := newIntegrationDB(t) // working directory is store/pg now
	current, err := os.Getwd()
	must(t, err)

	// the migrations of the older image
	older := t.TempDir()
	must(t, os.Mkdir(filepath.Join(older, "migration"), 0o755))
	files, err := filepath.Glob("migration/*.sql")
	must(t, err)
	for _, f := range files {
		if filepath.Base(f) >= "000053" {
			continue
		}
		b, err := os.ReadFile(f)
		must(t, err)
		must(t, os.WriteFile(filepath.Join(older, f), b, 0o600))
	}

	dbname := regexp.MustCompile(`dbname=\S+`)
	if !dbname.MatchString(dsn) {
		t.Fatal("PW_IT_PG_DSN needs dbname=")
	}
	newDatabase := func(name string) string {
		name += "_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
		must(t, admin.Exec("CREATE DATABASE "+name).Error)
		t.Cleanup(func() { admin.Exec("DROP DATABASE IF EXISTS " + name) })
		return dbname.ReplaceAllString(dsn, "dbname="+name)
	}
	// start starts the image whose migrations are in dir, runs sql and stops
	start := func(dir, dsn string, sql ...string) error {
		t.Helper()
		t.Chdir(dir)
		db, err := pg.NewDB(&config.Config{PG: config.PGConfig{DSN: dsn}})
		if err != nil {
			return err
		}
		for _, q := range sql {
			must(t, db.Exec(q).Error)
		}
		sqlDB, err := db.DB.DB()
		must(t, err)
		return sqlDB.Close()
	}
	const (
		insert = "INSERT INTO mcp_reader_tokens (id, kb_id, auth_id, wecom_userid, name, token_hash, token_prefix, expires_at) VALUES ('k', 'kb', 1, 'jia', 'n', 'h', 'pwread_x', now())"
		still  = "SELECT 1 / (SELECT COUNT(*) FROM mcp_reader_tokens WHERE id = 'k')" // fails without it
		closed = "SELECT 1 / (SELECT COUNT(*) FROM kb_users WHERE kb_id = 'old')"
	)

	fresh := newDatabase("pw_it_reader_fresh")
	must(t, start(current, fresh, insert))
	must(t, start(current, fresh, still))

	old := newDatabase("pw_it_reader_old")
	must(t, start(older, old, "INSERT INTO kb_users (kb_id, user_id, perm) VALUES ('old', 'u', 'full_control')"))
	must(t, start(current, old, closed, insert))
	// the database is at the newest version, which the older image does not know
	if err := start(older, old); err == nil || !strings.Contains(err.Error(), "no migration found for version") {
		t.Fatalf("older image without the step of the README: %v", err)
	}
	must(t, start(current, old, "UPDATE schema_migrations SET version = 52"))
	must(t, start(older, old, closed, still))
	must(t, start(current, old, closed, still))
}
