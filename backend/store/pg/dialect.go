package pg

import (
	"errors"
	"fmt"
	"regexp"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// Small SQL fragments whose spelling differs between PostgreSQL and MySQL.
// The postgres branch always returns the exact SQL used before MySQL
// support was added.

var jsonKeyPattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

func mustJSONKey(key string) string {
	if !jsonKeyPattern.MatchString(key) {
		panic(fmt.Sprintf("invalid json key %q", key))
	}
	return key
}

// JSONText is the text value of a top-level key of a JSON column
// (PostgreSQL col->>'key'); NULL when the key is missing.
func (d *DB) JSONText(col, key string) string {
	key = mustJSONKey(key)
	if d.IsMySQL() {
		return fmt.Sprintf("JSON_UNQUOTE(JSON_EXTRACT(%s, '$.%s'))", col, key)
	}
	return fmt.Sprintf("%s->>'%s'", col, key)
}

// JSONSetText wraps expr so that key is set to the string bound to the
// next "?" placeholder (PostgreSQL jsonb_set(expr, '{key}', to_jsonb(?::text))).
func (d *DB) JSONSetText(expr, key string) string {
	key = mustJSONKey(key)
	if d.IsMySQL() {
		return fmt.Sprintf("JSON_SET(%s, '$.%s', CAST(? AS CHAR))", expr, key)
	}
	return fmt.Sprintf("jsonb_set(%s, '{%s}', to_jsonb(?::text))", expr, key)
}

// JSONOrEmpty is COALESCE(col, '{}').
func (d *DB) JSONOrEmpty(col string) string {
	if d.IsMySQL() {
		return fmt.Sprintf("COALESCE(%s, JSON_OBJECT())", col)
	}
	return fmt.Sprintf("COALESCE(%s, '{}'::jsonb)", col)
}

// IntArrayContains matches rows whose integer-array column holds the value
// bound to "?". MySQL stores the PostgreSQL array literal ("{1,2,3}") in a
// TEXT column.
func (d *DB) IntArrayContains(col string) string {
	if d.IsMySQL() {
		// strip the surrounding braces: "{1,2,3}" -> "1,2,3"
		return fmt.Sprintf("FIND_IN_SET(?, SUBSTRING(%s, 2, CHAR_LENGTH(%s) - 2)) > 0", col, col)
	}
	return fmt.Sprintf("? = ANY(%s)", col)
}

// QuoteIdent quotes a column name that is a reserved word in MySQL
// (e.g. settings.key).
func (d *DB) QuoteIdent(name string) string {
	if d.IsMySQL() {
		return "`" + name + "`"
	}
	return name
}

// IsUniqueViolation reports a duplicate-key error from either database
// (PostgreSQL 23505, MySQL 1062), also when gorm translated it to
// gorm.ErrDuplicatedKey.
func IsUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	var myErr *mysqldriver.MySQLError
	if errors.As(err, &myErr) {
		return myErr.Number == 1062
	}
	return false
}
