package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/schema"
)

// record is one row of the history table. Key is the version, or the file of a
// repeatable migration.
type record struct {
	Kind      Kind
	Key       string
	Name      string
	Checksum  string
	AppliedAt time.Time
	Duration  time.Duration
	Success   bool
	Error     string
}

// clock gives the records of one run their AppliedAt. Whether a file in code/ is
// outdated is read from the order of those times, and a wall clock can be set
// back, as NTP or a resumed virtual machine does, which made a file rerun with
// nothing changed, or stay as it was after a migration dropped what it defines
// (#556). So each time is later than every one recorded before it.
type clock struct{ last time.Time }

// after makes every time that follows later than those of rows.
func (c *clock) after(rows []record) {
	for _, r := range rows {
		if r.AppliedAt.After(c.last) {
			c.last = r.AppliedAt
		}
	}
}

// next returns the time, or the first moment after the last one recorded if the
// clock says it is no later. A microsecond is the least that every database
// keeps.
func (c *clock) next() time.Time {
	now := time.Now().Truncate(time.Microsecond)

	if !now.After(c.last) {
		now = c.last.Truncate(time.Microsecond).Add(time.Microsecond)
	}

	c.last = now

	return now
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// session is a connection, which both reads and writes.
type session interface {
	execer
	schema.Querier
}

// history reads and writes the table of applied migrations.
type history struct {
	d      *schema.Dialect
	schema string
	table  string
}

func (h history) name() string {
	name := h.d.Quote(h.table)

	if h.schema != "" {
		name = h.d.Quote(h.schema) + "." + name
	}

	return name
}

// definition describes the table with the dialect's own types, so history needs
// no SQL per database.
func (h history) definition() (*schema.Table, error) {
	column := func(name string, t reflect.Type, nullable bool) (*schema.Column, error) {
		// A failure's message has no limit, and a database that cuts it
		// refuses the record that says the migration failed.
		columnType, ok := h.d.Types.ColumnType(h.d, t, schema.Facets{Long: name == "error"})
		if !ok {
			return nil, fmt.Errorf("ant: dialect has no type for %s", t)
		}

		return &schema.Column{Name: name, Type: columnType, Nullable: nullable}, nil
	}

	text := reflect.TypeFor[string]()
	whole := reflect.TypeFor[int64]()
	flag := reflect.TypeFor[bool]()
	when := reflect.TypeFor[time.Time]()

	t := &schema.Table{
		Schema: h.schema,
		Name:   h.table,
		PrimaryKey: &schema.Key{
			Name:    schema.PrimaryKeyName(h.d, h.table),
			Columns: []string{"kind", "version"},
		},
	}

	for _, c := range []struct {
		name     string
		kind     reflect.Type
		nullable bool
	}{
		{"kind", text, false},
		{"version", text, false},
		{"name", text, false},
		{"checksum", text, false},
		{"applied_at", when, false},
		{"duration_ms", whole, false},
		{"success", flag, false},
		{"error", text, true},
	} {
		out, err := column(c.name, c.kind, c.nullable)
		if err != nil {
			return nil, err
		}

		t.Columns = append(t.Columns, out)
	}

	return t, nil
}

// ensure makes the table, and its schema, where they are missing. It asks for
// nothing that is there: a database refuses CREATE SCHEMA IF NOT EXISTS from a user
// without the right to create one, although the schema exists.
func (h history) ensure(ctx context.Context, e session) error {
	hasSchema, err := h.hasSchema(ctx, e)
	if err != nil {
		return err
	}

	if hasSchema {
		exists, err := h.exists(ctx, e)
		if err != nil || exists {
			return err
		}
	}

	t, err := h.definition()
	if err != nil {
		return err
	}

	statements, err := ensureTable(h.d, t, hasSchema)
	if err != nil {
		return err
	}

	for _, statement := range statements {
		if _, err := e.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("ant: create history table: %w", err)
		}
	}

	return nil
}

// hasSchema reports whether the table's schema exists, as the default one does. It
// says no for a dialect that can't tell, so that ensure creates it if it is missing.
func (h history) hasSchema(ctx context.Context, q schema.Querier) (bool, error) {
	if h.schema == "" {
		return true, nil
	}

	finder, ok := h.d.Runner.(schema.SchemaFinder)
	if !ok {
		return false, nil
	}

	found, err := finder.HasSchema(ctx, h.d, q, h.schema)
	if err != nil {
		return false, fmt.Errorf("ant: look for schema %s: %w", h.schema, err)
	}

	return found, nil
}

// exists reports whether the table does.
func (h history) exists(ctx context.Context, q schema.Querier) (bool, error) {
	rows, err := q.QueryContext(ctx, "SELECT 1 FROM "+h.name()+" WHERE 1 = 0")
	if err == nil {
		err = errors.Join(rows.Close(), rows.Err())
	}

	switch {
	case err == nil:
		return true, nil
	case h.d.Runner.IsMissingTable(h.d, err):
		return false, nil
	}

	return false, fmt.Errorf("ant: read history: %w", err)
}

// ensureTable returns the statements that create t, and its schema unless
// hasSchema says it is there, only if they are missing.
func ensureTable(d *schema.Dialect, t *schema.Table, hasSchema bool) ([]string, error) {
	var out []string

	if t.Schema != "" && !hasSchema {
		create, err := d.Statements(schema.CreateSchema{Name: t.Schema})
		if err != nil {
			return nil, err
		}

		out = append(out, create...)
	}

	create, err := d.Statements(schema.CreateTable{Table: t, IfMissing: true})
	if err != nil {
		return nil, err
	}

	return append(out, create...), nil
}

var readTime = meta.ReaderFor(reflect.TypeFor[time.Time]())

// read returns every row, or nothing if the table does not exist yet.
func (h history) read(ctx context.Context, q schema.Querier) ([]record, error) {
	rows, err := q.QueryContext(
		ctx,
		"SELECT kind, version, name, checksum, applied_at, duration_ms, success, error FROM "+h.name(),
	)
	if err != nil {
		if h.d.Runner.IsMissingTable(h.d, err) {
			return nil, nil
		}

		// MySQL has an error of its own for a schema that isn't there, which it
		// also gives for the database of the connection.
		if _, ok := h.d.Runner.(schema.SchemaFinder); ok && h.schema != "" {
			if found, missing := h.hasSchema(ctx, q); missing == nil && !found {
				return nil, nil
			}
		}

		return nil, fmt.Errorf("ant: read history: %w", err)
	}
	defer rows.Close()

	var out []record

	for rows.Next() {
		var (
			r       record
			ms      int64
			failure sql.NullString
		)

		if err := rows.Scan(
			&r.Kind,
			&r.Key,
			&r.Name,
			&r.Checksum,
			// As a model's time field reads it: SQLite's driver gives text for
			// a column that is not declared as a time, as in a STRICT table.
			readTime(unsafe.Pointer(&r.AppliedAt)),
			&ms,
			&r.Success,
			&failure,
		); err != nil {
			return nil, fmt.Errorf("ant: read history: %w", err)
		}

		r.Duration, r.Error = time.Duration(ms)*time.Millisecond, failure.String
		out = append(out, r)
	}

	return out, rows.Err()
}

func (h history) remove(ctx context.Context, e execer, kind Kind, key string) error {
	_, err := e.ExecContext(
		ctx,
		fmt.Sprintf(
			"DELETE FROM %s WHERE kind = %s AND version = %s",
			h.name(),
			h.d.Names.Placeholder(1),
			h.d.Names.Placeholder(2),
		),
		string(kind),
		key,
	)

	return err
}

func (h history) write(ctx context.Context, e execer, r record) error {
	if err := h.remove(ctx, e, r.Kind, r.Key); err != nil {
		return err
	}

	var failure any

	if r.Error != "" {
		failure = r.Error
	}

	marks := make([]string, 8)
	for i := range marks {
		marks[i] = h.d.Names.Placeholder(i + 1)
	}

	_, err := e.ExecContext(
		ctx,
		fmt.Sprintf(
			"INSERT INTO %s (kind, version, name, checksum, applied_at, duration_ms, success, error) VALUES (%s)",
			h.name(),
			strings.Join(marks, ", "),
		),
		string(r.Kind),
		r.Key,
		r.Name,
		r.Checksum,
		r.AppliedAt.UTC(),
		r.Duration.Milliseconds(),
		r.Success,
		failure,
	)

	return err
}

// writeAlone is write in a transaction of its own, for a connection outside
// one, so a crash between taking out the old row and putting in the new one
// cannot leave neither.
func (h history) writeAlone(ctx context.Context, conn *sql.Conn, r record) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := h.write(ctx, tx, r); err != nil {
		return err
	}

	return tx.Commit()
}

// insertScript returns the statement that records m as applied, as plain SQL. Its time
// is the server's, or a microsecond after the newest in the history when the server's
// clock is not past that, as clock has it for up: another machine ran up, and its clock
// can be ahead (decision 247).
func (h history) insertScript(m Migration) string {
	now, next := "CURRENT_TIMESTAMP", "applied_at + INTERVAL '1 microsecond'"

	// up records UTC, and the two are compared. On SQL Server this is the clock of the
	// server's zone, and the column has no zone (#898).
	if h.d.Name == "sqlserver" {
		now, next = "SYSUTCDATETIME()", "DATEADD(microsecond, 1, applied_at)"
	}

	return fmt.Sprintf(
		"INSERT INTO %[1]s (kind, version, name, checksum, applied_at, duration_ms, success) "+
			"SELECT %[2]s, %[3]s, %[4]s, %[5]s, MAX(moments.moment), 0, %[6]s "+
			"FROM (SELECT %[7]s AS moment UNION ALL SELECT %[8]s FROM %[1]s) AS moments",
		h.name(),
		h.d.Literal(string(m.Kind)),
		h.d.Literal(m.key()),
		h.d.Literal(m.Name),
		h.d.Literal(m.Checksum()),
		h.d.Literal(true),
		now,
		next,
	)
}
