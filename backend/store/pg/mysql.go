package pg

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/chaitin/panda-wiki/config"
)

const (
	defaultMySQLMaxOpenConns = 10
	defaultMySQLMaxIdleConns = 2
	defaultMySQLQueryTimeout = 10 * time.Second
	// mysqlDatetimePrecision: fractional second digits of every DATETIME and
	// TIMESTAMP column of the MySQL schema (microseconds)
	mysqlDatetimePrecision = 6
)

// IsMySQL reports whether the business database is MySQL. Repositories use
// it to pick dialect-specific SQL; the postgres path stays unchanged.
func (d *DB) IsMySQL() bool {
	return d != nil && d.DB != nil && d.Name() == "mysql"
}

// mysqlConfig normalises a user-supplied DSN: utf8mb4 with a binary
// connection collation, UTC DATETIMEs, a deterministic session sql_mode (the
// shared instance's global settings are never changed), bounded
// dial/read/write and statement timeouts.
func mysqlConfig(raw string, queryTimeout time.Duration) (*mysqldriver.Config, error) {
	cfg, err := mysqldriver.ParseDSN(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid MYSQL_DSN: %w", err)
	}
	if cfg.DBName == "" {
		return nil, fmt.Errorf("invalid MYSQL_DSN: database name is required")
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	// Same as every column: literals and expressions (CONCAT, string
	// comparisons without a column) compare case-sensitively too.
	cfg.Collation = "utf8mb4_bin"
	// RowsAffected counts matched rows, as in PostgreSQL, instead of only the
	// rows whose values changed.
	cfg.ClientFoundRows = true
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.ReadTimeout == 0 {
		cfg.ReadTimeout = queryTimeout + 20*time.Second
	}
	if cfg.WriteTimeout == 0 {
		cfg.WriteTimeout = queryTimeout + 20*time.Second
	}
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	// session variables, sent as SET on every new connection
	// ("SET NAMES utf8mb4 COLLATE utf8mb4_bin" for charset)
	cfg.Params["charset"] = "utf8mb4"
	cfg.Params["time_zone"] = "'+00:00'"
	cfg.Params["sql_mode"] = "'STRICT_TRANS_TABLES,NO_ZERO_IN_DATE,NO_ZERO_DATE,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION'"
	// SELECT statements are killed by the server after this (MySQL >= 5.7.8)
	cfg.Params["max_execution_time"] = fmt.Sprint(queryTimeout.Milliseconds())
	// never queue behind a lock for long on the shared instance
	cfg.Params["innodb_lock_wait_timeout"] = "10"
	// READ COMMITTED regardless of the instance default (MySQL's default is
	// REPEATABLE READ): it is what production uses, what the upstream code
	// was written for (PostgreSQL's default), and it takes no gap locks on
	// the shared instance. Needs MySQL >= 5.7.20 (transaction_isolation) and
	// a row-based or mixed binlog (checked at start-up).
	cfg.Params["transaction_isolation"] = "'READ-COMMITTED'"
	return cfg, nil
}

func mysqlDSN(raw string, queryTimeout time.Duration) (string, error) {
	cfg, err := mysqlConfig(raw, queryTimeout)
	if err != nil {
		return "", err
	}
	return cfg.FormatDSN(), nil
}

// mysqlMigrationDSN is the DSN of the dedicated start-up connection that
// checks ownership and runs migrations. It may wait up to
// mysqlMigrationLockWait for another process's migration lock and then up to
// lock_wait_timeout per DDL, so its read timeout is longer than both; the
// statements it runs are bounded by those server-side waits instead of
// max_execution_time.
func mysqlMigrationDSN(raw string) (string, error) {
	cfg, err := mysqlConfig(raw, defaultMySQLQueryTimeout)
	if err != nil {
		return "", err
	}
	cfg.ReadTimeout = mysqlMigrationLockWait + 2*mysqlDDLLockWait
	cfg.WriteTimeout = cfg.ReadTimeout
	cfg.Params["max_execution_time"] = "0"
	return cfg.FormatDSN(), nil
}

func newMySQLDB(c *config.Config) (*DB, error) {
	timeout := defaultMySQLQueryTimeout
	if c.DB.QueryTimeoutSeconds > 0 {
		timeout = time.Duration(c.DB.QueryTimeoutSeconds) * time.Second
	}
	dsn, err := mysqlDSN(c.DB.MySQLDSN, timeout)
	if err != nil {
		return nil, err
	}
	// Ownership check, migrations and schema verification run first, on a
	// separate connection, before the application pool exists.
	if err := setupMySQL(context.Background(), c.DB.MySQLDSN, c.DB.MySQLDatabase); err != nil {
		return nil, err
	}
	newLogger := logger.New(log.New(os.Stdout, "\r\n", log.LstdFlags), logger.Config{
		SlowThreshold:             200 * time.Millisecond,
		LogLevel:                  logger.Warn,
		IgnoreRecordNotFoundError: true,
		Colorful:                  false,
	})
	datetimePrecision := mysqlDatetimePrecision
	db, err := gorm.Open(mysql.New(mysql.Config{
		DSN: dsn,
		// times gorm fills in (created_at, updated_at) as precise as the
		// DATETIME(6) columns, as on PostgreSQL; the driver's default rounds
		// them to milliseconds, so rows saved within the same millisecond
		// (a question and its refusal) could not be told apart by time
		DefaultDatetimePrecision: &datetimePrecision,
	}), &gorm.Config{
		TranslateError: true,
		Logger:         newLogger,
		// a single INSERT/UPDATE/DELETE is atomic on its own: skip gorm's
		// BEGIN/COMMIT around it (two round trips less per write on the
		// shared instance). Multi-statement work uses explicit transactions.
		SkipDefaultTransaction: true,
	})
	if err != nil {
		return nil, err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	maxOpen := c.DB.MaxOpenConns
	if maxOpen == 0 {
		maxOpen = defaultMySQLMaxOpenConns
	}
	maxIdle := c.DB.MaxIdleConns
	if maxIdle == 0 {
		maxIdle = defaultMySQLMaxIdleConns
	}
	if maxIdle > maxOpen {
		maxIdle = maxOpen
	}
	sqlDB.SetMaxOpenConns(maxOpen)
	sqlDB.SetMaxIdleConns(maxIdle)
	sqlDB.SetConnMaxIdleTime(time.Minute)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)

	if err := db.Use(statementTimeout{timeout: timeout}); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("connect mysql: %w", err)
	}
	return &DB{DB: db}, nil
}

// statementTimeout gives every statement without a deadline a bounded
// context, so a slow or unreachable database fails fast instead of piling
// up goroutines and connections.
type statementTimeout struct {
	timeout time.Duration
}

func (statementTimeout) Name() string { return "pandawiki:statement_timeout" }

const (
	cancelKey  = "pandawiki:statement_cancel"
	origCtxKey = "pandawiki:statement_orig_ctx"
)

func (p statementTimeout) Initialize(db *gorm.DB) error {
	before := func(tx *gorm.DB) {
		ctx := tx.Statement.Context
		if ctx == nil {
			ctx = context.Background()
		}
		if _, ok := ctx.Deadline(); ok {
			return
		}
		c, cancel := context.WithTimeout(ctx, p.timeout)
		tx.Statement.Context = c
		tx.InstanceSet(cancelKey, cancel)
		tx.InstanceSet(origCtxKey, ctx)
	}
	// A *gorm.DB chain may be executed more than once (Count then Find), so
	// the original context is put back after each statement.
	restore := func(tx *gorm.DB, cancelNow bool) {
		v, ok := tx.InstanceGet(cancelKey)
		if !ok {
			return
		}
		if cancel, ok := v.(context.CancelFunc); ok && cancelNow {
			cancel()
		}
		if orig, ok := tx.InstanceGet(origCtxKey); ok {
			if ctx, ok := orig.(context.Context); ok {
				tx.Statement.Context = ctx
			}
		}
		prefix := fmt.Sprintf("%p", tx.Statement)
		tx.Statement.Settings.Delete(prefix + cancelKey)
		tx.Statement.Settings.Delete(prefix + origCtxKey)
	}
	after := func(tx *gorm.DB) { restore(tx, true) }
	// Row/Rows (Raw(...).Scan, Rows()) hand back an open cursor that still
	// reads through the context, so it is not cancelled here: the deadline
	// stays on the cursor and its timer releases the context at the latest
	// when it expires.
	afterRow := func(tx *gorm.DB) { restore(tx, false) }
	cb := db.Callback()
	if err := cb.Create().Before("gorm:create").Register("pandawiki:timeout_before_create", before); err != nil {
		return err
	}
	if err := cb.Create().After("gorm:create").Register("pandawiki:timeout_after_create", after); err != nil {
		return err
	}
	if err := cb.Query().Before("gorm:query").Register("pandawiki:timeout_before_query", before); err != nil {
		return err
	}
	if err := cb.Query().After("gorm:query").Register("pandawiki:timeout_after_query", after); err != nil {
		return err
	}
	if err := cb.Update().Before("gorm:update").Register("pandawiki:timeout_before_update", before); err != nil {
		return err
	}
	if err := cb.Update().After("gorm:update").Register("pandawiki:timeout_after_update", after); err != nil {
		return err
	}
	if err := cb.Delete().Before("gorm:delete").Register("pandawiki:timeout_before_delete", before); err != nil {
		return err
	}
	if err := cb.Delete().After("gorm:delete").Register("pandawiki:timeout_after_delete", after); err != nil {
		return err
	}
	if err := cb.Raw().Before("gorm:raw").Register("pandawiki:timeout_before_raw", before); err != nil {
		return err
	}
	if err := cb.Raw().After("gorm:raw").Register("pandawiki:timeout_after_raw", after); err != nil {
		return err
	}
	if err := cb.Row().Before("gorm:row").Register("pandawiki:timeout_before_row", before); err != nil {
		return err
	}
	return cb.Row().After("gorm:row").Register("pandawiki:timeout_after_row", afterRow)
}
