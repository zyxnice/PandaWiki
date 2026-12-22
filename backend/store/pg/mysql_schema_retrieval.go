package pg

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// VerifyMySQLRetrievalSchema checks the tables of the built-in retrieval
// engine (migrations 000100 and up) the way start-up checks the business
// schema: every column (type, length, nullability, utf8mb4_bin), primary,
// unique and plain keys must match the migrations. RAG_PROVIDER=builtin
// refuses to start otherwise, instead of failing later on a table that was
// changed by hand.
func (db *DB) VerifyMySQLRetrievalSchema(ctx context.Context) error {
	if !db.IsMySQL() {
		return errors.New("retrieval schema check needs MySQL")
	}
	migrations, err := loadMySQLMigrations(mysqlMigrationFS)
	if err != nil {
		return err
	}
	expect, err := expectedMySQLSchemaRange(migrations, 100, math.MaxInt)
	if err != nil {
		return err
	}
	sqlDB, err := db.DB.DB()
	if err != nil {
		return fmt.Errorf("retrieval schema check: %w", err)
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("retrieval schema check: %w", err)
	}
	defer func() { _ = conn.Close() }()
	var dbName string
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&dbName); err != nil {
		return fmt.Errorf("retrieval schema check: %w", err)
	}
	return verifyMySQLSchema(ctx, conn, dbName, expect)
}
