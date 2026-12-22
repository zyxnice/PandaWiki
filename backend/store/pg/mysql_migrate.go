package pg

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
)

// MySQL schema migrations.
//
// Files live in store/pg/migration_mysql and are embedded in the binary:
//
//	000001_init.sql ... 000099_*.sql   business schema (this package)
//	000100_*.sql and up                built-in retrieval tables
//
// Each file is a list of statements separated by ";" at the end of a line.
// MySQL DDL cannot be rolled back, so a migration that fails half way is
// simply re-run from its first statement: "already exists" errors on
// CREATE TABLE / ADD COLUMN / ADD INDEX / ADD CONSTRAINT and "does not
// exist" errors on DROP are treated as success. Write statements so that
// re-running them is harmless (CREATE TABLE IF NOT EXISTS, INSERT IGNORE).
//
// Concurrent starts are serialised with GET_LOCK (no privilege needed); a
// version is recorded only after all of its statements succeeded.

//go:embed migration_mysql/*.sql
var mysqlMigrationFS embed.FS

const mysqlMigrationTable = "pw_schema_migrations"

var mysqlMigrationName = regexp.MustCompile(`^(\d{6})_[a-z0-9_]+\.sql$`)

// MySQL error numbers that mean "this DDL already took effect".
var mysqlIdempotentErrors = map[uint16]bool{
	1050: true, // ER_TABLE_EXISTS_ERROR
	1060: true, // ER_DUP_FIELDNAME
	1061: true, // ER_DUP_KEYNAME
	1091: true, // ER_CANT_DROP_FIELD_OR_KEY
	1826: true, // ER_FK_DUP_NAME
}

type mysqlMigration struct {
	version    int
	name       string
	statements []string
}

func loadMySQLMigrations(fsys fs.FS) ([]mysqlMigration, error) {
	entries, err := fs.ReadDir(fsys, "migration_mysql")
	if err != nil {
		return nil, err
	}
	var out []mysqlMigration
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := mysqlMigrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("mysql migration %q: name must look like 000001_name.sql", e.Name())
		}
		v, _ := strconv.Atoi(m[1])
		if prev, ok := seen[v]; ok {
			return nil, fmt.Errorf("mysql migrations %q and %q share version %d", prev, e.Name(), v)
		}
		seen[v] = e.Name()
		body, err := fs.ReadFile(fsys, "migration_mysql/"+e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, mysqlMigration{version: v, name: e.Name(), statements: splitSQLStatements(string(body))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// splitSQLStatements splits on ";" at the end of a line, outside quotes,
// and drops "--" comment lines.
func splitSQLStatements(body string) []string {
	var stmts []string
	var cur strings.Builder
	var quote rune
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if quote == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "--")) {
			continue
		}
		for _, r := range line {
			switch {
			case quote != 0 && r == quote:
				quote = 0
			case quote == 0 && (r == '\'' || r == '"' || r == '`'):
				quote = r
			}
		}
		cur.WriteString(line)
		cur.WriteString("\n")
		if quote == 0 && strings.HasSuffix(trimmed, ";") {
			s := strings.TrimSuffix(strings.TrimSpace(cur.String()), ";")
			if s != "" {
				stmts = append(stmts, s)
			}
			cur.Reset()
		}
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		stmts = append(stmts, strings.TrimSuffix(s, ";"))
	}
	return stmts
}

// MigrateMySQL applies pending migrations from store/pg/migration_mysql.
func MigrateMySQL(ctx context.Context, db *sql.DB) error {
	migrations, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		return err
	}
	return migrateMySQL(ctx, db, migrations)
}

func migrateMySQL(ctx context.Context, db *sql.DB, migrations []mysqlMigration) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("mysql migrate: get connection: %w", err)
	}
	defer conn.Close()

	// GET_LOCK is scoped to this connection and released when it closes.
	var dbName string
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&dbName); err != nil {
		return fmt.Errorf("mysql migrate: %w", err)
	}
	lockName := "pw_migrate_" + dbName
	if len(lockName) > 64 {
		lockName = lockName[:64]
	}
	var got sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 300)", lockName).Scan(&got); err != nil {
		return fmt.Errorf("mysql migrate: lock: %w", err)
	}
	if !got.Valid || got.Int64 != 1 {
		return errors.New("mysql migrate: another process holds the migration lock for more than 300s")
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "SELECT RELEASE_LOCK(?)", lockName)
	}()

	// DDL waits for metadata locks; never queue behind a busy table for long
	// on the shared instance (the default lock_wait_timeout is one year).
	if _, err := conn.ExecContext(ctx, "SET SESSION lock_wait_timeout = 30"); err != nil {
		return fmt.Errorf("mysql migrate: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+mysqlMigrationTable+` (
  version BIGINT NOT NULL PRIMARY KEY,
  name VARCHAR(191) NOT NULL,
  applied_at DATETIME(6) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`); err != nil {
		return fmt.Errorf("mysql migrate: create %s: %w", mysqlMigrationTable, err)
	}
	applied := map[int]bool{}
	rows, err := conn.QueryContext(ctx, "SELECT version FROM "+mysqlMigrationTable)
	if err != nil {
		return fmt.Errorf("mysql migrate: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			_ = rows.Close()
			return err
		}
		applied[v] = true
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		for i, stmt := range m.statements {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				var myErr *mysqldriver.MySQLError
				if errors.As(err, &myErr) && mysqlIdempotentErrors[myErr.Number] {
					continue
				}
				return fmt.Errorf("mysql migrate %s statement %d: %w", m.name, i+1, err)
			}
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO "+mysqlMigrationTable+" (version, name, applied_at) VALUES (?, ?, ?)",
			m.version, m.name, time.Now().UTC()); err != nil {
			return fmt.Errorf("mysql migrate: record %s: %w", m.name, err)
		}
	}
	return nil
}
