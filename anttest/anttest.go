// Package anttest holds helpers for testing code that uses ant, against a real
// database:
//
//	func TestSignup(t *testing.T) {
//		db := anttest.Isolate(t, shared)                   // rolled back at the end
//		anttest.Load(t, db, fixtures, "plans.json")        // rows from a file
//		user := users.Create(t, &db.Users)                 // a row from a factory
//		...
//	}
package anttest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/meta"
)

// Isolate returns a context bound to a transaction that rolls back when t ends, so
// a test leaves nothing behind and tests can share a database. It is the same type
// as db, and tracks as db does: wrap it in ant.Session for a test that saves
// through SaveChanges. The rollback forgets what the test began tracking, so the
// next test on a tracking db finds nothing to save. Code that commits for real,
// such as through a second connection, does not see its rows, so a test of
// concurrency needs a database of its own.
//
// Every statement through the returned context counts as one scope for
// ant.Diagnostics, and a warning fails the test: a read that runs more than
// ant.DefaultRepeatLimit times, which looks like N+1, or a query that joins
// several one-to-many relations. An ant.Session taken from the context, as a
// handler takes one per request, is a scope of its own. Diagnostics changes the
// limits, and NoDiagnostics turns the check off for a test.
func Isolate[DB any](t testing.TB, db *DB, options ...Option) *DB {
	t.Helper()

	config := isolation{diagnostics: &ant.Diagnostics{}}

	for _, option := range options {
		option(&config)
	}

	// Detached, because the test's context ends before its cleanups run.
	tx, err := ant.Begin(context.WithoutCancel(t.Context()), db)
	if err != nil {
		t.Fatalf("anttest: begin: %v", err)
	}

	// Registered first, so it runs last: a statement from a goroutine the test
	// left behind must not fail a test that has already ended.
	var ended atomic.Bool

	t.Cleanup(func() { ended.Store(true) })

	t.Cleanup(func() {
		if err := any(tx).(interface{ Rollback() error }).Rollback(); err != nil {
			t.Errorf("anttest: rollback: %v", err)
		}
	})

	if config.diagnostics == nil {
		return tx
	}

	d := *config.diagnostics
	if d.Alert == nil {
		d.Alert = func(_ context.Context, a ant.Alert) {
			t.Helper()

			if ended.Load() {
				return
			}

			text := "anttest: " + a.Message

			if a.SQL != "" {
				text += "\n\tsql: " + a.SQL
			}

			t.Error(text + "\n\t(anttest.NoDiagnostics() turns this check off)")
		}
	}

	return ant.Diagnose(tx, d)
}

// Option changes what Isolate does.
type Option func(*isolation)

type isolation struct {
	diagnostics *ant.Diagnostics
}

// Diagnostics replaces the limits Isolate checks the test's statements
// against. An Alert in d receives the warnings in place of failing the test.
func Diagnostics(d ant.Diagnostics) Option {
	return func(i *isolation) { i.diagnostics = &d }
}

// NoDiagnostics turns off Isolate's check for N+1 reads and cartesian joins,
// for a test that reads one row at a time on purpose.
func NoDiagnostics() Option {
	return func(i *isolation) { i.diagnostics = nil }
}

// Load inserts rows from JSON files. Each file is named after a table and holds an
// array of objects keyed by column, such as users.json:
//
//	[{"id": 1, "name": "Ada", "created_at": "2026-01-01T00:00:00Z"}]
//
// Files load in the order given, so parents go first. Rows are written as they are,
// with no hooks, defaults from Go, or timestamps. A nested object or array is
// stored as JSON text, except that PostgreSQL reads an array as the column's type,
// such as text[]. An empty object, {}, is a row of the table's defaults.
// Names are quoted for the context's database, and a value must be in a form that
// database reads: MySQL and MariaDB take a time as "2026-01-01 00:00:00", which
// the others read too, and not with T and Z.
//
// A file may give the keys the database would generate. The next row a test
// inserts takes a key past them on every database: on PostgreSQL, Load moves a
// column's sequence or identity on to the largest value loaded, and on SQL
// Server it writes such rows with IDENTITY_INSERT on. Neither move is undone by
// Isolate's rollback, as sequences never go back.
func Load[DB any](t testing.TB, db *DB, fsys fs.FS, files ...string) {
	t.Helper()

	h, ok := any(db).(interface {
		ant.Handle
		Dialect() dialect.Dialect
	})
	if !ok {
		t.Fatalf("anttest: %T does not embed ant.Context", db)
	}

	tables := contextModels(db)

	for _, file := range files {
		if err := loadFile(t, h, h.Dialect(), tables, fsys, file); err != nil {
			t.Fatalf("anttest: load %s: %v", file, err)
		}
	}
}

// utf8BOM is the byte order mark some editors write at the start of a UTF-8 file.
var utf8BOM = []byte{0xef, 0xbb, 0xbf}

func loadFile(
	t testing.TB,
	h ant.Handle,
	d dialect.Dialect,
	tables []*meta.Model,
	fsys fs.FS,
	file string,
) error {
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return err
	}

	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, utf8BOM)))
	decoder.UseNumber()

	var rows []map[string]any
	if err := decoder.Decode(&rows); err != nil {
		return err
	}

	table := strings.TrimSuffix(file[strings.LastIndex(file, "/")+1:], ".json")
	ctx := t.Context()

	identity, err := identityColumn(ctx, h, d, table)
	if err != nil {
		return err
	}

	types, err := arrayTypes(ctx, h, d, table, rows)
	if err != nil {
		return err
	}

	times, err := timeColumns(ctx, h, d, tables, table)
	if err != nil {
		return err
	}

	written := 0

	for i, row := range rows {
		// A row that leaves out a column the rows before it gave takes that
		// column's next generated value, so the sequence moves past them first.
		if omits(row, rows[written:i]) {
			if err := advanceSequences(ctx, h, d, table, rows[written:i]); err != nil {
				return err
			}

			written = i
		}

		statement, args, err := insertRow(d, table, row, types, times)
		if err != nil {
			return fmt.Errorf("row %d: %w", i, err)
		}

		// SQL Server refuses a value for an IDENTITY column unless the session
		// allows it, one table at a time. One batch keeps the three statements
		// on one connection, outside a transaction too.
		if gives(row, identity) {
			statement = fmt.Sprintf(
				"SET IDENTITY_INSERT %[1]s ON; %[2]s; SET IDENTITY_INSERT %[1]s OFF",
				quoteTable(d, table),
				statement,
			)
		}

		if _, err := ant.Raw[any](h, statement, args...).Exec(ctx); err != nil {
			return fmt.Errorf("row %d: %w", i, err)
		}
	}

	return advanceSequences(ctx, h, d, table, rows[written:])
}

// quoteTable quotes a fixture's table, named by its file: table.json, or
// schema.table.json for a table in a schema of its own, quoted part by part.
func quoteTable(d dialect.Dialect, table string) string {
	schema, name, ok := strings.Cut(table, ".")
	if !ok {
		return d.Quote(table)
	}

	return d.Quote(schema) + "." + d.Quote(name)
}

// omits reports whether row leaves out a column that one of before sets.
func omits(row map[string]any, before []map[string]any) bool {
	for _, earlier := range before {
		for column := range earlier {
			if _, ok := row[column]; !ok {
				return true
			}
		}
	}

	return false
}

// identityColumn names the IDENTITY column of table on SQL Server, or "".
func identityColumn(
	ctx context.Context,
	h ant.Handle,
	d dialect.Dialect,
	table string,
) (string, error) {
	if d.Name() != "sqlserver" {
		return "", nil
	}

	names, err := ant.Raw[string](
		h,
		"SELECT name FROM sys.identity_columns WHERE object_id = OBJECT_ID(?)",
		quoteTable(d, table),
	).All(ctx)
	if err != nil || len(names) == 0 {
		return "", err
	}

	return names[0], nil
}

// arrayTypes returns the type of each column of table, by name, for the arrays that
// rows give on PostgreSQL. It is empty if they give none, and on other databases,
// where an array is JSON text.
func arrayTypes(
	ctx context.Context,
	h ant.Handle,
	d dialect.Dialect,
	table string,
	rows []map[string]any,
) (map[string]string, error) {
	types := map[string]string{}

	if d.Name() != "postgres" || !slices.ContainsFunc(rows, givesArray) {
		return types, nil
	}

	type column struct{ Name, Type string }

	columns, err := ant.Raw[column](
		h,
		`SELECT attname AS name, format_type(atttypid, atttypmod) AS type FROM pg_attribute
		WHERE attrelid = to_regclass(?) AND attnum > 0 AND NOT attisdropped`,
		quoteTable(d, table),
	).All(ctx)
	if err != nil {
		return nil, err
	}

	for _, c := range columns {
		types[c.Name] = c.Type
	}

	return types, nil
}

// givesArray reports whether row gives a column an array.
func givesArray(row map[string]any) bool {
	for _, value := range row {
		if _, ok := value.([]any); ok {
			return true
		}
	}

	return false
}

// gives reports whether row sets column, matched as SQL Server matches names:
// without regard to case.
func gives(row map[string]any, column string) bool {
	if column == "" {
		return false
	}

	for name := range row {
		if strings.EqualFold(name, column) {
			return true
		}
	}

	return false
}

// advanceSequences moves each PostgreSQL sequence behind a column the rows gave
// on to the largest value the table holds, so the next generated key is past
// them. A sequence already further on is left there.
func advanceSequences(
	ctx context.Context,
	h ant.Handle,
	d dialect.Dialect,
	table string,
	rows []map[string]any,
) error {
	if d.Name() != "postgres" {
		return nil
	}

	var columns []string

	for _, row := range rows {
		for column := range row {
			if !slices.Contains(columns, column) {
				columns = append(columns, column)
			}
		}
	}

	slices.Sort(columns)

	if len(columns) == 0 {
		return nil
	}

	// One read finds every column's sequence, rather than one per column.
	values := make([]string, len(columns))
	args := make([]any, 0, len(columns)+1)
	args = append(args, quoteTable(d, table))

	for i, column := range columns {
		values[i] = "(?)"

		args = append(args, column)
	}

	type serial struct {
		Name     string
		Sequence *string
	}

	serials, err := ant.Raw[serial](
		h,
		"SELECT c AS name, pg_get_serial_sequence(?, c) AS sequence FROM (VALUES "+
			strings.Join(values, ", ")+") AS v(c) ORDER BY c",
		args...,
	).All(ctx)
	if err != nil {
		return err
	}

	for _, s := range serials {
		if s.Sequence == nil {
			continue
		}

		column, sequence := s.Name, *s.Sequence

		// A sequence never called yet reports no last value: its start, less
		// one, is where it stands.
		_, err = ant.Raw[any](
			h,
			fmt.Sprintf(
				`SELECT setval(s, m) FROM (SELECT ?::regclass AS s, (SELECT MAX(%s) FROM %s) AS m) AS top
			WHERE m > COALESCE(
				pg_sequence_last_value(s),
				(SELECT seqstart - 1 FROM pg_sequence WHERE seqrelid = s)
			)`,
				d.Quote(column),
				quoteTable(d, table),
			),
			sequence,
		).Exec(ctx)
		if err != nil {
			return fmt.Errorf("move %s on: %w", sequence, err)
		}
	}

	return nil
}

// insertRow writes one row's INSERT, with names quoted as d quotes them: a
// double quote is a string to MySQL and MariaDB, which quote with backticks. A null
// is written as NULL, since SQL Server takes a bound nil for text, which a column
// of bytes refuses. An array is read as the type that types gives its column, if any.
// On SQLite, a value in a time column whose Go field holds a time is parsed into a
// time.Time, and one in a DATE column keeps only the day it shows, so it binds in
// the form ant writes and comparisons match (#640). A string field stays the text
// the fixture gave, so a date as text still matches a filter on that text.
func insertRow(
	d dialect.Dialect,
	table string,
	row map[string]any,
	types map[string]string,
	times map[string]string,
) (string, []any, error) {
	if len(row) == 0 {
		if dialect.SyntaxOf(d).EmptyValues {
			return "INSERT INTO " + quoteTable(d, table) + " () VALUES ()", nil, nil
		}

		return "INSERT INTO " + quoteTable(d, table) + " DEFAULT VALUES", nil, nil
	}

	columns := make([]string, 0, len(row))

	for column := range row {
		columns = append(columns, column)
	}

	slices.Sort(columns)
	args := make([]any, 0, len(columns))

	marks := make([]string, len(columns))

	for i, column := range columns {
		columns[i] = d.Quote(column)

		given := row[column]
		if given == nil {
			marks[i] = "NULL"

			continue
		}

		marks[i] = "?"

		if _, ok := given.([]any); ok && types[column] != "" {
			marks[i] = "(SELECT r.v FROM json_to_record(?::json) AS r(v " + types[column] + "))"
			given = map[string]any{"v": given}
		}

		value, err := plain(given)
		if err != nil {
			return "", nil, err
		}

		switch times[strings.ToLower(column)] {
		case "DATE":
			value = loadDate(value)
		case "TIME":
			value = loadTime(value)
		}

		args = append(args, value)
	}

	return fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		quoteTable(d, table),
		strings.Join(columns, ", "),
		strings.Join(marks, ", "),
	), args, nil
}

// timeColumns gives the kind of time each column of table that holds one, as
// SQLite reports it: "DATE" for a day and "TIME" for a time or timestamp. A
// column whose model field does not hold a time is left out, so a string field
// on a date column keeps the text the fixture gave. Other databases keep a time
// in a typed column and take the text as it is written.
func timeColumns(
	ctx context.Context,
	h ant.Handle,
	d dialect.Dialect,
	models []*meta.Model,
	table string,
) (map[string]string, error) {
	if d.Name() != "sqlite" {
		return nil, nil
	}

	fields := timeFields(models, table)
	if len(fields) == 0 {
		return nil, nil
	}

	type column struct{ Name, Type string }

	columns, err := ant.Raw[column](
		h,
		"SELECT name, type FROM pragma_table_info(?)",
		table,
	).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("find time columns: %w", err)
	}

	out := make(map[string]string, len(columns))

	for _, c := range columns {
		column := strings.ToLower(c.Name)

		if !fields[column] {
			continue
		}

		if kind := sqliteTimeKind(c.Type); kind != "" {
			out[column] = kind
		}
	}

	if len(out) == 0 {
		return nil, nil
	}

	return out, nil
}

// sqliteTimeKind returns "DATE" for a column declared a day, "TIME" for one
// declared a time or timestamp, or "" for a column that holds no time. The
// declaration is cut at its parameters and matched on its base name, so
// timestamptz, timestamp(6), timestamp with time zone and datetime2 are all
// times.
func sqliteTimeKind(declared string) string {
	t := strings.ToUpper(strings.TrimSpace(declared))
	if i := strings.IndexByte(t, '('); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}

	switch {
	case t == "DATE":
		return "DATE"
	case strings.HasPrefix(t, "DATE"), strings.HasPrefix(t, "TIME"):
		return "TIME"
	}

	return ""
}

// timeFields returns the columns of the models mapped to table whose Go field
// holds a time, keyed by lower-case column name.
func timeFields(models []*meta.Model, table string) map[string]bool {
	out := map[string]bool{}

	schema, name, qualified := strings.Cut(table, ".")
	if !qualified {
		name, schema = schema, ""
	}

	for _, m := range models {
		if m.Table == nil || !strings.EqualFold(m.Table.Name, name) ||
			qualified && !strings.EqualFold(m.Table.Schema, schema) {
			continue
		}

		for _, f := range m.Fields {
			if f.JSONPath == nil && holdsTime(f.Type) {
				out[strings.ToLower(f.Column)] = true
			}
		}
	}

	return out
}

// holdsTime reports whether t is a Go type that holds a time: time.Time and the
// pointer, slice and sql.Null forms ant reads as one, including ant.DeletedAt.
func holdsTime(t reflect.Type) bool {
	if meta.InUTC(t) != nil {
		return true
	}

	if t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[") {
		return holdsTime(t.Field(0).Type)
	}

	switch t.Kind() {
	case reflect.Pointer:
		return holdsTime(t.Elem())
	case reflect.Slice:
		return t.Elem().Kind() != reflect.Uint8 && holdsTime(t.Elem())
	}

	return t.Kind() == reflect.Struct && t.ConvertibleTo(reflect.TypeFor[time.Time]())
}

// contextModels returns the configured models of a context struct and those its
// relations reach. It follows the same path as ant's own model discovery, which
// Load needs to know whether a column's Go field holds a time.
func contextModels(db any) []*meta.Model {
	var tables []reflect.Type

	var walk func(t reflect.Type)

	walk = func(t reflect.Type) {
		for i := range t.NumField() {
			f := t.Field(i)

			if mt, ok := tableModelType(f.Type); ok {
				if !slices.Contains(tables, mt) {
					tables = append(tables, mt)
				}

				continue
			}

			if f.Type == reflect.TypeFor[ant.Context]() {
				continue
			}

			if f.Type.Kind() == reflect.Struct {
				walk(f.Type)
			}
		}
	}

	walk(reflect.TypeOf(db).Elem())

	var out []*meta.Model

	add := func(t reflect.Type) {
		if t == nil {
			return
		}

		m := meta.OfType(t)
		if slices.Contains(out, m) {
			return
		}

		out = append(out, m)
	}

	for _, t := range tables {
		add(t)
	}

	for i := 0; i < len(out); i++ {
		for _, r := range out[i].Relations {
			add(r.Target)
		}
	}

	return out
}

// tableModelType returns the model type of an ant.Table[T] field type.
func tableModelType(t reflect.Type) (reflect.Type, bool) {
	if t.PkgPath() != "github.com/skudra-go/ant" ||
		!strings.HasPrefix(t.Name(), "Table[") {
		return nil, false
	}

	query, ok := reflect.PointerTo(t).MethodByName("Query")
	if !ok || query.Type.NumOut() != 1 {
		return nil, false
	}

	all, ok := query.Type.Out(0).MethodByName("All")
	if !ok || all.Type.NumOut() != 2 || all.Type.Out(0).Kind() != reflect.Slice {
		return nil, false
	}

	elem := all.Type.Out(0).Elem()
	if elem.Kind() != reflect.Pointer {
		return nil, false
	}

	return elem.Elem(), true
}

// sqliteTimeLayouts are the forms a fixture may write a time in. SQLite keeps
// times as text and compares them lexically, so a value is parsed and bound in
// ant's own layout instead.
var sqliteTimeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02",
}

// parseTime parses a time written as one of sqliteTimeLayouts.
func parseTime(v any) (time.Time, any, bool) {
	text, ok := v.(string)
	if !ok {
		return time.Time{}, v, false
	}

	for _, layout := range sqliteTimeLayouts {
		if at, err := time.Parse(layout, text); err == nil {
			return at, v, true
		}
	}

	return time.Time{}, v, false
}

// loadTime parses a time written as text, and returns the value unchanged when
// it is not one of the accepted forms.
func loadTime(v any) any {
	at, unchanged, ok := parseTime(v)
	if !ok {
		return unchanged
	}

	return at
}

// loadDate parses a date written as text and keeps the day it shows, as midnight
// in UTC. A clock in the fixture is dropped, and an offset keeps the day it shows
// rather than its date in UTC.
func loadDate(v any) any {
	at, unchanged, ok := parseTime(v)
	if !ok {
		return unchanged
	}

	year, month, day := at.Date()

	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// digits counts the significant digits of a JSON number.
func digits(number string) int {
	mantissa, _, _ := strings.Cut(strings.ToLower(number), "e")
	whole := strings.NewReplacer("-", "", ".", "").Replace(mantissa)

	return len(strings.TrimLeft(whole, "0"))
}

func plain(v any) (any, error) {
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n, nil
		}

		// A float64 rounds a decimal past 15 digits, so a longer one goes as the
		// text the file wrote, every digit of it (#567). A shorter one stays a
		// number, which an integer column takes as 1.0 or 1e3 as well.
		if digits(v.String()) > 15 {
			return v.String(), nil
		}

		return v.Float64()
	case map[string]any, []any:
		text, err := json.Marshal(v)

		return string(text), err
	}

	return v, nil
}
