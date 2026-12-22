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
)

// IsMySQL reports whether the business database is MySQL. Repositories use
// it to pick dialect-specific SQL; the postgres path stays unchanged.
func (d *DB) IsMySQL() bool {
	return d != nil && d.DB != nil && d.Name() == "mysql"
}

// mysqlDSN normalises a user-supplied DSN: utf8mb4, UTC DATETIMEs, a
// deterministic session sql_mode (the shared instance's global settings are
// never changed), bounded dial/read/write and statement timeouts.
func mysqlDSN(raw string, queryTimeout time.Duration) (string, error) {
	cfg, err := mysqldriver.ParseDSN(raw)
	if err != nil {
		return "", fmt.Errorf("invalid MYSQL_DSN: %w", err)
	}
	if cfg.DBName == "" {
		return "", fmt.Errorf("invalid MYSQL_DSN: database name is required")
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.Collation = "utf8mb4_unicode_ci"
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
	cfg.Params["charset"] = "utf8mb4"
	cfg.Params["time_zone"] = "'+00:00'"
	cfg.Params["sql_mode"] = "'STRICT_TRANS_TABLES,NO_ZERO_IN_DATE,NO_ZERO_DATE,ERROR_FOR_DIVISION_BY_ZERO,NO_ENGINE_SUBSTITUTION'"
	// SELECT statements are killed by the server after this (MySQL >= 5.7.8)
	cfg.Params["max_execution_time"] = fmt.Sprint(queryTimeout.Milliseconds())
	// never queue behind a lock for long on the shared instance
	cfg.Params["innodb_lock_wait_timeout"] = "10"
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
	newLogger := logger.New(log.New(os.Stdout, "\r\n", log.LstdFlags), logger.Config{
		SlowThreshold:             200 * time.Millisecond,
		LogLevel:                  logger.Warn,
		IgnoreRecordNotFoundError: true,
		Colorful:                  false,
	})
	db, err := gorm.Open(mysql.New(mysql.Config{DSN: dsn}), &gorm.Config{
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
		return nil, fmt.Errorf("connect mysql: %w", err)
	}
	if err := MigrateMySQL(context.Background(), sqlDB); err != nil {
		return nil, err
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
	after := func(tx *gorm.DB) {
		v, ok := tx.InstanceGet(cancelKey)
		if !ok {
			return
		}
		if cancel, ok := v.(context.CancelFunc); ok {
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
	// Row/Rows hand back an open cursor whose context must outlive the
	// callback; those SELECTs are bounded server-side by max_execution_time
	// and client-side by the DSN read timeout.
	return cb.Raw().After("gorm:raw").Register("pandawiki:timeout_after_raw", after)
}
