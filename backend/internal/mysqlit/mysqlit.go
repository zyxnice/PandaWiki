//go:build integration

// Package mysqlit holds helpers for MySQL integration tests that need
// throw-away databases (start-up safety, migrations, schema drift).
//
//	PW_IT_MYSQL_DSN        the application account and database
//	PW_IT_MYSQL_ADMIN_DSN  an account that may CREATE/DROP DATABASE, e.g.
//	                       root:rootpw@tcp(127.0.0.1:3306)/ (test instances only)
//
// When PW_IT_MYSQL_DSN is set the admin DSN is required, so these tests never
// skip silently in CI.
package mysqlit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
)

// Admin returns the admin connection, skipping the test when no MySQL is
// configured at all.
func Admin(t *testing.T) (*sql.DB, *mysqldriver.Config) {
	t.Helper()
	raw := os.Getenv("PW_IT_MYSQL_ADMIN_DSN")
	if raw == "" {
		if os.Getenv("PW_IT_MYSQL_DSN") != "" {
			t.Fatal("PW_IT_MYSQL_ADMIN_DSN is required with PW_IT_MYSQL_DSN")
		}
		t.Skip("PW_IT_MYSQL_DSN / PW_IT_MYSQL_ADMIN_DSN not set")
	}
	cfg, err := mysqldriver.ParseDSN(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MultiStatements = false
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, cfg
}

// NewDatabase creates an empty utf8mb4_general_ci database (the target
// instance's server default) and returns its name and a DSN for it with the
// admin account. It is dropped when the test ends.
func NewDatabase(t *testing.T, prefix string) (name, dsn string) {
	t.Helper()
	admin, cfg := Admin(t)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name = "pw_it_" + prefix + "_" + hex.EncodeToString(b)
	if _, err := admin.Exec("CREATE DATABASE " + name + " DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + name) })
	c := cfg.Clone()
	c.DBName = name
	return name, c.FormatDSN()
}

// Exec runs statements in the given database as admin.
func Exec(t *testing.T, dsn string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// Snapshot renders everything observable about a database: its objects, the
// full DDL of every table (including AUTO_INCREMENT counters), every row and
// a checksum per table. Two equal snapshots mean nothing was created, altered
// or written.
func Snapshot(t *testing.T, dsn string) string {
	t.Helper()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var out strings.Builder
	var tables []string
	rows, err := db.Query("SELECT table_name, table_type FROM information_schema.tables WHERE table_schema = DATABASE() ORDER BY table_name")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n, typ string
		if err := rows.Scan(&n, &typ); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "object %s %s\n", n, typ)
		tables = append(tables, n)
	}
	_ = rows.Close()
	for _, q := range []string{
		"SELECT CONCAT('routine ', routine_name) FROM information_schema.routines WHERE routine_schema = DATABASE() ORDER BY 1",
		"SELECT CONCAT('trigger ', trigger_name) FROM information_schema.triggers WHERE trigger_schema = DATABASE() ORDER BY 1",
	} {
		for _, line := range strings1(t, db, q) {
			out.WriteString(line + "\n")
		}
	}
	for _, tbl := range tables {
		var name, ddl string
		if err := db.QueryRow("SHOW CREATE TABLE `"+tbl+"`").Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "--- %s\n%s\n", tbl, ddl)
		// CHECKSUM TABLE is not deterministic for JSON columns on MySQL 5.7
		// (same rows, different sums between calls); those tables are compared
		// by their DDL and full row dump only.
		var jsonCols int
		if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND data_type = 'json'", tbl).Scan(&jsonCols); err != nil {
			t.Fatal(err)
		}
		if jsonCols == 0 {
			var sum sql.NullInt64
			if err := db.QueryRow("CHECKSUM TABLE `"+tbl+"` EXTENDED").Scan(&name, &sum); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&out, "checksum %d\n", sum.Int64)
		}
		r, err := db.Query("SELECT * FROM `" + tbl + "`")
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := r.Columns()
		var lines []string
		for r.Next() {
			vals := make([]sql.RawBytes, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			parts := make([]string, len(vals))
			for i, v := range vals {
				if v == nil {
					parts[i] = "NULL"
				} else {
					parts[i] = fmt.Sprintf("%q", string(v))
				}
			}
			lines = append(lines, strings.Join(parts, "|"))
		}
		_ = r.Close()
		sort.Strings(lines)
		for _, l := range lines {
			out.WriteString("row " + l + "\n")
		}
	}
	return out.String()
}

func strings1(t *testing.T, db *sql.DB, q string) []string {
	t.Helper()
	rows, err := db.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// SeedBusinessTables fills a database with tables whose names collide with
// PandaWiki's (users, settings, migrations, system_settings, ...) and some
// data, like another service's production schema.
func SeedBusinessTables(t *testing.T, dsn string) {
	t.Helper()
	Exec(t, dsn,
		"CREATE TABLE users (id INT NOT NULL AUTO_INCREMENT PRIMARY KEY, account VARCHAR(64) NOT NULL, password VARCHAR(128) NOT NULL, role VARCHAR(16) NOT NULL DEFAULT 'member', created_at DATETIME NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
		"INSERT INTO users (account, password, role, created_at) VALUES ('alice', 'x1', 'admin', '2024-01-02 03:04:05'), ('bob', 'x2', 'member', NULL), ('Alice ', 'x3', 'member', '2025-06-07 08:09:10')",
		"CREATE TABLE settings (id INT NOT NULL AUTO_INCREMENT PRIMARY KEY, `key` VARCHAR(64) NOT NULL, value TEXT NULL, UNIQUE KEY uk_key (`key`)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
		"INSERT INTO settings (`key`, value) VALUES ('site_name', '示例站点'), ('theme', 'dark')",
		"CREATE TABLE migrations (id INT NOT NULL AUTO_INCREMENT PRIMARY KEY, name VARCHAR(191) NOT NULL, batch INT NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
		"INSERT INTO migrations (name, batch) VALUES ('2019_01_01_create_users', 1), ('2020_02_02_add_role', 2)",
		"CREATE TABLE system_settings (`key` VARCHAR(191) NOT NULL PRIMARY KEY, value JSON NULL, description VARCHAR(255) NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
		"INSERT INTO system_settings (`key`, value, description) VALUES ('mode', JSON_OBJECT('a', 1), 'business')",
		"CREATE TABLE orders (id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, user_id INT NOT NULL, amount DECIMAL(10,2) NOT NULL, KEY idx_user (user_id)) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
		"INSERT INTO orders (user_id, amount) VALUES (1, 9.90), (2, 120.00)",
	)
}

// RunMainEnv is set when a test binary re-executes itself as the real main.
const RunMainEnv = "PW_IT_RUN_MAIN"

// AssertStartupRefused runs the current test binary as the program's main
// (the package's TestMain must call main() when RunMainEnv is set) against a
// database full of another service's tables, and checks that the process
// exits with an error naming the database (not the DSN) and that the
// database is byte-for-byte unchanged.
func AssertStartupRefused(t *testing.T, extraEnv ...string) {
	t.Helper()
	name, dsn := NewDatabase(t, "proc")
	SeedBusinessTables(t, dsn)
	before := Snapshot(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), RunMainEnv+"=1", "DB_DRIVER=mysql", "MYSQL_DSN="+dsn, "MYSQL_DATABASE="+name)
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("process did not exit with an error (err=%v):\n%s", err, out)
	}
	if want := `database "` + name + `" is not empty`; !strings.Contains(string(out), want) {
		t.Fatalf("output does not contain %q:\n%s", want, out)
	}
	if strings.Contains(string(out), dsn) {
		t.Fatalf("output contains the DSN:\n%s", out)
	}
	if after := Snapshot(t, dsn); after != before {
		t.Fatalf("database changed:\n--- before\n%s\n--- after\n%s", before, after)
	}
}
