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
// A version is recorded only after all of its statements succeeded. See
// setupMySQL for the start-up sequence (database name and ownership checks,
// GET_LOCK, migrations, schema verification) and mysql_schema.go for the
// verification that catches what "already exists" would otherwise hide.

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

const (
	// mysqlMigrationLockWait is how long a starting process waits for another
	// process that is migrating the same database.
	mysqlMigrationLockWait = 300 * time.Second
	// mysqlDDLLockWait bounds each DDL's wait for metadata locks, so it never
	// queues behind a busy table for long on the shared instance (the server
	// default lock_wait_timeout is one year).
	mysqlDDLLockWait = 30 * time.Second

	// mysqlOwnerTable marks a database as PandaWiki's. It is the first object
	// created in an empty database and carries mysqlOwnerComment as its table
	// comment (set atomically with CREATE TABLE), so an unrelated table that
	// happens to have the same name is not mistaken for it.
	mysqlOwnerTable   = "pandawiki_owner"
	mysqlOwnerComment = "PandaWiki ownership marker 4f1c9a7e-2d6b-4b8e-9a35-0c7d1e5f8b26; do not drop"
)

// setupMySQL prepares the PandaWiki database before the application pool is
// opened. On a dedicated connection with a long read timeout it
//
//  1. refuses to start unless DATABASE() is expectedDB (MYSQL_DATABASE);
//  2. takes the migration lock (GET_LOCK, no privilege needed);
//  3. checks ownership: a database without PandaWiki's marker is initialised
//     only if it is completely empty, and the marker is created before any
//     other DDL, so a first initialisation that dies half way can be re-run;
//  4. applies pending migrations;
//  5. verifies columns, keys and generated columns against the migrations.
//
// Nothing is created or written before steps 1 and 3 have passed. It runs on
// every start of api and consumer.
func setupMySQL(ctx context.Context, rawDSN, expectedDB string) error {
	migrations, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		return err
	}
	expect, err := expectedMySQLSchema(migrations)
	if err != nil {
		return err
	}
	return runMySQLSetup(ctx, rawDSN, expectedDB, migrations, expect)
}

// checkMySQLBinlogFormat refuses to start when the binlog is statement-based:
// InnoDB rejects every write of a READ COMMITTED transaction then (error
// 1665), and changing the session binlog_format needs SUPER.
func checkMySQLBinlogFormat(ctx context.Context, conn *sql.Conn) error {
	var logBin int
	var format string
	if err := conn.QueryRowContext(ctx, "SELECT @@GLOBAL.log_bin, @@SESSION.binlog_format").Scan(&logBin, &format); err != nil {
		return fmt.Errorf("mysql: read binlog settings: %w", err)
	}
	if logBin == 1 && strings.EqualFold(format, "STATEMENT") {
		return errors.New("mysql: binlog_format is STATEMENT, which cannot log READ COMMITTED writes; PandaWiki needs binlog_format=ROW (or MIXED)")
	}
	return nil
}

// runMySQLSetup is setupMySQL with explicit migrations; a nil expect skips
// the schema verification.
func runMySQLSetup(ctx context.Context, rawDSN, expectedDB string, migrations []mysqlMigration, expect *mysqlSchema) error {
	if expectedDB == "" {
		return errors.New("mysql: MYSQL_DATABASE (the database PandaWiki owns) is required")
	}
	dsn, err := mysqlMigrationDSN(rawDSN)
	if err != nil {
		return err
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	connCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, err := db.Conn(connCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("connect mysql: %w", err)
	}
	defer conn.Close()

	var current sql.NullString
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&current); err != nil {
		return fmt.Errorf("connect mysql: %w", err)
	}
	if current.String != expectedDB {
		return fmt.Errorf("mysql: MYSQL_DATABASE is %q but MYSQL_DSN connects to database %q; refusing to start", expectedDB, current.String)
	}
	dbName := current.String
	if err := checkMySQLBinlogFormat(ctx, conn); err != nil {
		return err
	}

	// GET_LOCK is scoped to this connection and released when it closes.
	lockName := "pw_migrate_" + dbName
	if len(lockName) > 64 {
		lockName = lockName[:64]
	}
	var got sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, ?)", lockName, int(mysqlMigrationLockWait.Seconds())).Scan(&got); err != nil {
		return fmt.Errorf("mysql migrate: lock: %w", err)
	}
	if !got.Valid || got.Int64 != 1 {
		return fmt.Errorf("mysql migrate: another process held the migration lock of database %q for more than %s", dbName, mysqlMigrationLockWait)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "SELECT RELEASE_LOCK(?)", lockName)
	}()
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION lock_wait_timeout = %d", int(mysqlDDLLockWait.Seconds()))); err != nil {
		return fmt.Errorf("mysql migrate: %w", err)
	}

	if err := claimMySQLDatabase(ctx, conn, dbName); err != nil {
		return err
	}
	if err := applyMySQLMigrations(ctx, conn, migrations); err != nil {
		return err
	}
	if expect != nil {
		return verifyMySQLSchema(ctx, conn, dbName, expect)
	}
	return nil
}

// claimMySQLDatabase returns nil when dbName carries PandaWiki's ownership
// marker, or when it is empty and the marker was just created. Anything else
// (another service's tables, a same-named table without the marker comment)
// is refused before a single object is created or written.
func claimMySQLDatabase(ctx context.Context, conn *sql.Conn, dbName string) error {
	var comment string
	err := conn.QueryRowContext(ctx, `SELECT table_comment FROM information_schema.tables
WHERE table_schema = DATABASE() AND table_name = ?`, mysqlOwnerTable).Scan(&comment)
	switch {
	case err == nil:
		if comment == mysqlOwnerComment {
			return nil
		}
		return fmt.Errorf("mysql: database %q has a table %q that is not PandaWiki's ownership marker; refusing to start", dbName, mysqlOwnerTable)
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("mysql: check ownership of database %q: %w", dbName, err)
	}

	var tables, routines int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&tables); err != nil {
		return fmt.Errorf("mysql: check ownership of database %q: %w", dbName, err)
	}
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.routines WHERE routine_schema = DATABASE()").Scan(&routines); err != nil {
		return fmt.Errorf("mysql: check ownership of database %q: %w", dbName, err)
	}
	if tables > 0 || routines > 0 {
		var names []string
		rows, err := conn.QueryContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() ORDER BY table_name LIMIT 5")
		if err == nil {
			for rows.Next() {
				var n string
				if rows.Scan(&n) == nil {
					names = append(names, n)
				}
			}
			_ = rows.Close()
		}
		return fmt.Errorf("mysql: database %q is not empty (%d tables, e.g. %s; %d routines) and has no PandaWiki ownership marker; "+
			"refusing to initialise it. Point MYSQL_DSN and MYSQL_DATABASE at an empty database dedicated to PandaWiki",
			dbName, tables, strings.Join(names, ", "), routines)
	}
	if _, err := conn.ExecContext(ctx, "CREATE TABLE "+mysqlOwnerTable+` (
  id TINYINT NOT NULL PRIMARY KEY
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin COMMENT='`+mysqlOwnerComment+`'`); err != nil {
		return fmt.Errorf("mysql: mark database %q as PandaWiki's: %w", dbName, err)
	}
	return nil
}

// applyMySQLMigrations applies pending migrations on conn, which holds the
// migration lock and has passed the ownership check.
func applyMySQLMigrations(ctx context.Context, conn *sql.Conn, migrations []mysqlMigration) error {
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
