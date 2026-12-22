package pg

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Schema verification.
//
// Migrations are idempotent (CREATE TABLE IF NOT EXISTS, "already exists"
// errors ignored) so a half-applied run can be repeated, but that also means a
// table created by hand, or a half-fixed one, is silently accepted. After
// migrating, every start compares the live schema with the one the business
// migrations (versions 1..99) declare: every column (type, length, datetime
// precision, nullability, utf8mb4_bin collation, generation expression), every
// primary, unique and secondary key (exact column list, no prefix indexes on
// unique keys) and every foreign key. Any difference refuses the start.
//
// The expectation is parsed from the migration files themselves, so it cannot
// drift from them. The parser only understands the CREATE TABLE layout used in
// migration_mysql (one column or key per line); a migration in 1..99 with an
// ALTER TABLE makes it fail loudly until it is taught the new statement.
// Extra tables and columns (e.g. the built-in retrieval tables, versions 100+)
// are not checked.

type mysqlColumn struct {
	table, name string
	dataType    string
	length      int64 // character_maximum_length for (VAR)CHAR/(VAR)BINARY, else 0
	precision   int64 // datetime_precision for DATETIME/TIMESTAMP, else -1
	nullable    bool
	generated   string // normalised generation expression, "" for stored columns
}

type mysqlIndex struct {
	table, name string // name is informational; keys are matched by columns
	primary     bool
	unique      bool
	columns     []string
}

type mysqlForeignKey struct {
	table, name string
	columns     []string
	refTable    string
	refColumns  []string
	onDelete    string // "" when the migration does not say
}

type mysqlSchema struct {
	columns []mysqlColumn
	indexes []mysqlIndex
	fks     []mysqlForeignKey
}

var (
	createTableRe = regexp.MustCompile("(?is)^CREATE TABLE (?:IF NOT EXISTS )?`?([a-z0-9_]+)`?\\s*\\((.*)\\)\\s*ENGINE=")
	columnDefRe   = regexp.MustCompile("^`?([a-z0-9_]+)`?\\s+([A-Z]+)(?:\\((\\d+)\\))?(.*)$")
	keyDefRe      = regexp.MustCompile("^(PRIMARY KEY|UNIQUE KEY\\s+`?([a-z0-9_]+)`?|KEY\\s+`?([a-z0-9_]+)`?)\\s*\\(([^)]*)\\)$")
	fkDefRe       = regexp.MustCompile("^CONSTRAINT\\s+`?([a-z0-9_]+)`?\\s+FOREIGN KEY\\s*\\(([^)]*)\\)\\s*REFERENCES\\s+`?([a-z0-9_]+)`?\\s*\\(([^)]*)\\)(?:\\s+ON DELETE\\s+(CASCADE|SET NULL|RESTRICT|NO ACTION))?$")
	generatedRe   = regexp.MustCompile(`(?i)GENERATED ALWAYS AS \((.*)\)\s*(VIRTUAL|STORED)`)
	alterTableRe  = regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE`)
)

var mysqlLengthTypes = map[string]bool{"varchar": true, "char": true, "varbinary": true, "binary": true}
var mysqlTextTypes = map[string]bool{"varchar": true, "char": true, "tinytext": true, "text": true, "mediumtext": true, "longtext": true}

func expectedMySQLSchema(migrations []mysqlMigration) (*mysqlSchema, error) {
	return expectedMySQLSchemaRange(migrations, 0, 100)
}

// expectedMySQLSchemaRange is the schema created by migrations with
// from <= version < to.
func expectedMySQLSchemaRange(migrations []mysqlMigration, from, to int) (*mysqlSchema, error) {
	s := &mysqlSchema{}
	for _, m := range migrations {
		if m.version < from || m.version >= to {
			continue
		}
		for _, stmt := range m.statements {
			if alterTableRe.MatchString(stmt) {
				return nil, fmt.Errorf("mysql schema check: %s uses ALTER TABLE, which expectedMySQLSchema does not understand yet", m.name)
			}
			mt := createTableRe.FindStringSubmatch(strings.TrimSpace(stmt))
			if mt == nil {
				continue
			}
			if err := s.addTable(strings.ToLower(mt[1]), mt[2]); err != nil {
				return nil, fmt.Errorf("mysql schema check: %s: %w", m.name, err)
			}
		}
	}
	return s, nil
}

func splitIdentList(list string) []string {
	var out []string
	for _, c := range strings.Split(list, ",") {
		out = append(out, strings.ToLower(strings.Trim(strings.TrimSpace(c), "`")))
	}
	return out
}

func (s *mysqlSchema) addTable(table, body string) error {
	for _, line := range strings.Split(body, "\n") {
		def := strings.TrimSuffix(strings.TrimSpace(line), ",")
		if def == "" || strings.HasPrefix(def, "--") {
			continue
		}
		if m := keyDefRe.FindStringSubmatch(def); m != nil {
			idx := mysqlIndex{table: table, columns: splitIdentList(m[4])}
			switch {
			case m[1] == "PRIMARY KEY":
				idx.name, idx.primary, idx.unique = "PRIMARY", true, true
			case m[2] != "":
				idx.name, idx.unique = m[2], true
			default:
				idx.name = m[3]
			}
			s.indexes = append(s.indexes, idx)
			continue
		}
		if m := fkDefRe.FindStringSubmatch(def); m != nil {
			s.fks = append(s.fks, mysqlForeignKey{table: table, name: m[1], columns: splitIdentList(m[2]),
				refTable: strings.ToLower(m[3]), refColumns: splitIdentList(m[4]), onDelete: m[5]})
			continue
		}
		m := columnDefRe.FindStringSubmatch(def)
		if m == nil {
			return fmt.Errorf("table %s: cannot parse %q", table, def)
		}
		col := mysqlColumn{table: table, name: strings.ToLower(m[1]), dataType: strings.ToLower(m[2]), precision: -1}
		if col.dataType == "integer" {
			col.dataType = "int"
		}
		rest := strings.ToUpper(m[4])
		col.nullable = !strings.Contains(rest, "NOT NULL") && !strings.Contains(rest, "PRIMARY KEY")
		if m[3] != "" {
			n, _ := strconv.ParseInt(m[3], 10, 64)
			switch {
			case mysqlLengthTypes[col.dataType]:
				col.length = n
			case col.dataType == "datetime" || col.dataType == "timestamp":
				col.precision = n
			}
		} else if col.dataType == "datetime" || col.dataType == "timestamp" {
			col.precision = 0
		}
		if mysqlLengthTypes[col.dataType] && col.length == 0 {
			return fmt.Errorf("table %s: column %s needs an explicit length", table, col.name)
		}
		if g := generatedRe.FindStringSubmatch(m[4]); g != nil {
			col.generated = normaliseGenerationExpr(g[1])
		}
		s.columns = append(s.columns, col)
		if strings.Contains(rest, "PRIMARY KEY") {
			s.indexes = append(s.indexes, mysqlIndex{table: table, name: "PRIMARY", primary: true, unique: true, columns: []string{col.name}})
		}
	}
	return nil
}

// normaliseGenerationExpr makes the expression in a migration comparable with
// information_schema.columns.generation_expression, which MySQL rewrites
// (backticks, extra parentheses, and on 8.0 charset introducers).
func normaliseGenerationExpr(e string) string {
	e = strings.ToLower(e)
	for _, cut := range []string{"_utf8mb4", "_utf8mb3", "_utf8", "_binary", "`", "(", ")", " ", "\t", "\n", "\\"} {
		e = strings.ReplaceAll(e, cut, "")
	}
	return e
}

type liveMySQLIndex struct {
	name    string
	unique  bool
	prefix  bool
	columns []string
}

// verifyMySQLSchema compares the live schema of the current database with
// expect and refuses the start on any difference.
func verifyMySQLSchema(ctx context.Context, conn *sql.Conn, dbName string, expect *mysqlSchema) error {
	var problems []string

	type liveCol struct {
		dataType, nullable, collation, generated string
		length, precision                        int64
	}
	cols := map[string]liveCol{}
	rows, err := conn.QueryContext(ctx, `SELECT table_name, column_name, data_type,
  IFNULL(character_maximum_length, 0), IFNULL(datetime_precision, -1), is_nullable,
  IFNULL(collation_name, ''), IFNULL(generation_expression, '')
FROM information_schema.columns WHERE table_schema = DATABASE()`)
	if err != nil {
		return fmt.Errorf("mysql schema check: %w", err)
	}
	for rows.Next() {
		var table, name string
		var c liveCol
		if err := rows.Scan(&table, &name, &c.dataType, &c.length, &c.precision, &c.nullable, &c.collation, &c.generated); err != nil {
			_ = rows.Close()
			return fmt.Errorf("mysql schema check: %w", err)
		}
		cols[strings.ToLower(table)+"."+strings.ToLower(name)] = c
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("mysql schema check: %w", err)
	}
	for _, want := range expect.columns {
		key := want.table + "." + want.name
		got, ok := cols[key]
		if !ok {
			problems = append(problems, "missing column "+key)
			continue
		}
		dataType := strings.ToLower(got.dataType)
		switch {
		case dataType != want.dataType:
			problems = append(problems, fmt.Sprintf("%s is %s, want %s", key, dataType, want.dataType))
		case mysqlLengthTypes[want.dataType] && got.length != want.length:
			problems = append(problems, fmt.Sprintf("%s has length %d, want %d", key, got.length, want.length))
		case want.precision >= 0 && got.precision != want.precision:
			problems = append(problems, fmt.Sprintf("%s has precision %d, want %d", key, got.precision, want.precision))
		}
		if (got.nullable == "YES") != want.nullable {
			problems = append(problems, fmt.Sprintf("%s nullable=%s, want nullable=%t", key, got.nullable, want.nullable))
		}
		if mysqlTextTypes[want.dataType] && got.collation != "utf8mb4_bin" {
			problems = append(problems, fmt.Sprintf("%s has collation %q, want utf8mb4_bin", key, got.collation))
		}
		if g := normaliseGenerationExpr(got.generated); g != want.generated {
			problems = append(problems, fmt.Sprintf("%s generation expression %q, want %q", key, got.generated, want.generated))
		}
	}

	live := map[string][]*liveMySQLIndex{}
	rows, err = conn.QueryContext(ctx, `SELECT table_name, index_name, non_unique, column_name, sub_part IS NOT NULL
FROM information_schema.statistics WHERE table_schema = DATABASE()
ORDER BY table_name, index_name, seq_in_index`)
	if err != nil {
		return fmt.Errorf("mysql schema check: %w", err)
	}
	byName := map[string]*liveMySQLIndex{}
	for rows.Next() {
		var table, name, column string
		var nonUnique int
		var prefix bool
		if err := rows.Scan(&table, &name, &nonUnique, &column, &prefix); err != nil {
			_ = rows.Close()
			return fmt.Errorf("mysql schema check: %w", err)
		}
		table = strings.ToLower(table)
		idx, ok := byName[table+"."+name]
		if !ok {
			idx = &liveMySQLIndex{name: name, unique: nonUnique == 0}
			byName[table+"."+name] = idx
			live[table] = append(live[table], idx)
		}
		idx.columns = append(idx.columns, strings.ToLower(column))
		idx.prefix = idx.prefix || prefix
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("mysql schema check: %w", err)
	}
	for _, want := range expect.indexes {
		found := false
		for _, got := range live[want.table] {
			if strings.Join(got.columns, ",") != strings.Join(want.columns, ",") {
				continue
			}
			if want.primary && got.name != "PRIMARY" {
				continue
			}
			if want.unique && (!got.unique || got.prefix) {
				continue
			}
			found = true
			break
		}
		if !found {
			kind := "key"
			switch {
			case want.primary:
				kind = "primary key"
			case want.unique:
				kind = "unique key"
			}
			problems = append(problems, fmt.Sprintf("%s: missing %s %s (%s)", want.table, kind, want.name, strings.Join(want.columns, ", ")))
		}
	}

	if len(expect.fks) > 0 {
		type liveFK struct {
			table, refTable, onDelete string
			columns, refColumns       []string
		}
		fks := map[string]*liveFK{}
		var order []string
		rows, err = conn.QueryContext(ctx, `SELECT k.constraint_name, k.table_name, k.column_name, k.referenced_table_name,
  k.referenced_column_name, r.delete_rule
FROM information_schema.key_column_usage k
JOIN information_schema.referential_constraints r
  ON r.constraint_schema = k.constraint_schema AND r.constraint_name = k.constraint_name
WHERE k.table_schema = DATABASE() AND k.referenced_table_name IS NOT NULL
ORDER BY k.constraint_name, k.ordinal_position`)
		if err != nil {
			return fmt.Errorf("mysql schema check: %w", err)
		}
		for rows.Next() {
			var name, table, column, refTable, refColumn, rule string
			if err := rows.Scan(&name, &table, &column, &refTable, &refColumn, &rule); err != nil {
				_ = rows.Close()
				return fmt.Errorf("mysql schema check: %w", err)
			}
			key := strings.ToLower(table) + "." + name
			fk, ok := fks[key]
			if !ok {
				fk = &liveFK{table: strings.ToLower(table), refTable: strings.ToLower(refTable), onDelete: rule}
				fks[key] = fk
				order = append(order, key)
			}
			fk.columns = append(fk.columns, strings.ToLower(column))
			fk.refColumns = append(fk.refColumns, strings.ToLower(refColumn))
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("mysql schema check: %w", err)
		}
		for _, want := range expect.fks {
			found := false
			for _, key := range order {
				got := fks[key]
				if got.table == want.table && got.refTable == want.refTable &&
					strings.Join(got.columns, ",") == strings.Join(want.columns, ",") &&
					strings.Join(got.refColumns, ",") == strings.Join(want.refColumns, ",") &&
					(want.onDelete == "" || strings.EqualFold(got.onDelete, want.onDelete)) {
					found = true
					break
				}
			}
			if !found {
				problems = append(problems, fmt.Sprintf("%s: missing foreign key %s (%s) -> %s (%s) on delete %s", want.table, want.name,
					strings.Join(want.columns, ", "), want.refTable, strings.Join(want.refColumns, ", "), want.onDelete))
			}
		}
	}

	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	shown := problems
	if len(shown) > 10 {
		shown = shown[:10]
	}
	return fmt.Errorf("mysql: schema of database %q does not match the migrations (%d problems: %s); refusing to start",
		dbName, len(problems), strings.Join(shown, "; "))
}
