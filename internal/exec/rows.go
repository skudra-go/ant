package exec

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/skudra-go/ant/internal/valuer"
)

func (c *Config) postgresArrays(rows Rows) Rows {
	if !c.Postgres {
		return rows
	}

	switch r := rows.(type) {
	case *sql.Rows:
		return (*postgresArrayRows)(r)
	case *settingRows:
		r.Rows = c.postgresArrays(r.Rows)
	}

	return rows
}

type postgresArrayRows sql.Rows

func (r *postgresArrayRows) Next() bool   { return (*sql.Rows)(r).Next() }
func (r *postgresArrayRows) Close() error { return (*sql.Rows)(r).Close() }
func (r *postgresArrayRows) Err() error   { return (*sql.Rows)(r).Err() }
func (r *postgresArrayRows) Columns() ([]string, error) {
	return (*sql.Rows)(r).Columns()
}

func (r *postgresArrayRows) ColumnTypes() ([]*sql.ColumnType, error) {
	return (*sql.Rows)(r).ColumnTypes()
}

func (r *postgresArrayRows) Scan(dest ...any) error {
	err := (*sql.Rows)(r).Scan(dest...)
	if err == nil {
		return nil
	}

	return (&arrayPlan{Rows: (*sql.Rows)(r)}).scanUnknown(dest, err)
}

// PlanArrays remembers which columns need an array decoder across a result set.
func PlanArrays(rows Rows, needed bool) Rows {
	switch r := rows.(type) {
	case *postgresArrayRows:
		if !needed {
			return (*sql.Rows)(r)
		}

		return &arrayPlan{Rows: (*sql.Rows)(r)}
	case *statementRows:
		r.Rows = PlanArrays(r.Rows, needed)
	case *observedRows:
		r.Rows = PlanArrays(r.Rows, needed)
	case *settingRows:
		r.Rows = PlanArrays(r.Rows, needed)
	}

	return rows
}

type arrayPlan struct {
	*sql.Rows
	columns []*arrayColumn
	args    []any
}

type arrayColumn struct {
	index   int
	decoder *valuer.ArrayDecoder
	dest    any
}

func (c *arrayColumn) Scan(src any) error {
	return c.decoder.Decode(c.dest, src)
}

func (r *arrayPlan) Scan(dest ...any) error {
	if len(r.columns) != 0 && len(dest) == len(r.args) {
		copy(r.args, dest)

		for _, c := range r.columns {
			if c.decoder.Matches(dest[c.index]) {
				c.dest = dest[c.index]
				r.args[c.index] = c
			}
		}

		dest = r.args
	}

	err := r.Rows.Scan(dest...)
	if err == nil {
		return nil
	}

	return r.scanUnknown(dest, err)
}

func (r *arrayPlan) scanUnknown(dest []any, err error) error {
	var discard any

	for start := 0; err != nil; {
		cause := errors.Unwrap(err)
		if cause == nil {
			return err
		}

		message, ok := strings.CutPrefix(cause.Error(), "cannot scan unknown type (OID ")
		if !ok {
			return err
		}

		oid, target, ok := strings.Cut(message, ") in text format into ")
		if _, parseErr := strconv.ParseUint(oid, 10, 32); !ok || parseErr != nil {
			return err
		}

		i := ScanErrorIndex(err)
		if i < start || i >= len(dest) || fmt.Sprintf("%T", dest[i]) != target {
			return err
		}

		decoder := valuer.NamedPostgresArray(dest[i])
		if decoder == nil {
			return err
		}

		if r.args == nil {
			r.args = append([]any(nil), dest...)
		}

		scanner := &arrayColumn{index: i, decoder: decoder, dest: dest[i]}
		r.columns = append(r.columns, scanner)

		for j := start; j < i; j++ {
			r.args[j] = &discard
		}

		r.args[i] = scanner
		err = r.Rows.Scan(r.args...)
		r.args[i] = &discard
		start = i + 1
	}

	return nil
}

// ScanErrorIndex returns the column index from a database/sql or pgxext scan
// error, or -1 if the index is absent.
func ScanErrorIndex(err error) int {
	column, ok := strings.CutPrefix(err.Error(), "sql: Scan error on column index ")
	index, _, found := strings.Cut(column, ",")

	i, parseErr := strconv.Atoi(index)
	if !ok || !found || parseErr != nil || i < 0 {
		return -1
	}

	return i
}

// statementRows are the rows of one statement. An error they end with names the
// statement, as one from QueryContext does: MariaDB's RETURNING and SQL Server's
// OUTPUT report a failed insert only once its rows are read, and PostgreSQL an
// error on a later row. On SQL Server every executor gives its rows out as these,
// so what Scan does here holds for each way of reading a row.
type statementRows struct {
	Rows
	sql      string
	detailed bool
	swaps    bool
	guids    []bool // the columns holding a uniqueidentifier, once known
}

func (c *Config) named(rows Rows, query string) Rows {
	return &statementRows{
		Rows:     rows,
		sql:      query,
		detailed: c.Detailed,
		swaps:    c.SwapsGUIDs,
	}
}

func (r *statementRows) Err() error {
	err := r.Rows.Err()
	if err == nil {
		return nil
	}

	if _, ok := errors.AsType[*Error](err); ok {
		return err
	}

	return &Error{r.sql, err, r.detailed}
}

// Scan puts the bytes of a SQL Server uniqueidentifier in a UUID's order before
// a type that takes them as they come reads them. The driver gives the first
// three groups byte-reversed, so every key read as a uuid.UUID was another UUID
// (#373).
func (r *statementRows) Scan(dest ...any) error {
	if !r.swaps {
		return r.Rows.Scan(dest...)
	}

	if r.guids == nil {
		types, err := r.Rows.ColumnTypes()
		if err != nil {
			return err
		}

		r.guids = make([]bool, len(types))

		for i, t := range types {
			r.guids[i] = t.DatabaseTypeName() == "UNIQUEIDENTIFIER"
		}
	}

	var swapped []any

	for i, d := range dest {
		if i >= len(r.guids) || !r.guids[i] {
			continue
		}

		var wrapped any

		switch t := reflect.TypeOf(target(d)); {
		case copiesGUID(t):
			wrapped = guidDest{d}
		case takesText(t):
			wrapped = guidText{d}
		default:
			continue
		}

		// The caller may scan every row into the same dest, so it stays as it is.
		if swapped == nil {
			swapped = append(swapped, dest...)
		}

		swapped[i] = wrapped
	}

	if swapped == nil {
		return r.Rows.Scan(dest...)
	}

	return r.Rows.Scan(swapped...)
}

// Targeted is a Scan destination that passes what it is given on to another.
type Targeted interface{ ScanTarget() any }

func target(dest any) any {
	if t, ok := dest.(Targeted); ok {
		return t.ScanTarget()
	}

	return dest
}

// guidDest puts the bytes of a uniqueidentifier in the order a UUID is written,
// then scans them into dst.
type guidDest struct{ dst any }

// Scan implements sql.Scanner.
func (g guidDest) Scan(src any) error {
	if b, ok := src.([]byte); ok && len(b) == 16 {
		src = []byte{
			b[3],
			b[2],
			b[1],
			b[0],
			b[5],
			b[4],
			b[7],
			b[6],
			b[8],
			b[9],
			b[10],
			b[11],
			b[12],
			b[13],
			b[14],
			b[15],
		}
	}

	if s, ok := g.dst.(sql.Scanner); ok {
		return s.Scan(src)
	}

	return sql.ConvertAssign(driver.ScanContext{}, g.dst, src)
}

// guidText writes the bytes of a uniqueidentifier as a UUID's text, as
// 6b4a92ea-848c-4268-9ee4-931a8592a9dc, then scans that into dst, a string or
// what holds one. Without it a string got the 16 bytes as they came (#626).
type guidText struct{ dst any }

// Scan implements sql.Scanner.
func (g guidText) Scan(src any) error {
	if b, ok := src.([]byte); ok && len(b) == 16 {
		u := [16]byte{b[3], b[2], b[1], b[0], b[5], b[4], b[7], b[6]}
		copy(u[8:], b[8:])
		src = fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
	}

	if s, ok := g.dst.(sql.Scanner); ok {
		return s.Scan(src)
	}

	return sql.ConvertAssign(driver.ScanContext{}, g.dst, src)
}

// takesText reports whether a destination of type t, a pointer, holds a string:
// a string type, a pointer to one, sql.NullString or an sql.Null of one.
func takesText(t reflect.Type) bool {
	if t == nil || t.Kind() != reflect.Pointer {
		return false
	}

	held := t.Elem()
	for held.Kind() == reflect.Pointer {
		held = held.Elem()
	}

	switch {
	case held.Kind() == reflect.String:
		return true
	case held == reflect.TypeFor[sql.NullString]():
		return true
	case held.Kind() == reflect.Struct && held.PkgPath() == "database/sql" &&
		strings.HasPrefix(held.Name(), "Null["):
		v, ok := held.FieldByName("V")

		return ok && v.Type.Kind() == reflect.String
	}

	return false
}

var guidCopiers sync.Map // reflect.Type -> bool

// copiesGUID reports whether a destination of type t, a pointer, keeps 16 bytes
// in the order it is given, as uuid.UUID does, and what holds one: a pointer to
// it, an sql.Null of it, or uuid.NullUUID. The driver's own UniqueIdentifier
// puts them in order itself, and swapping them first would undo that. Which of
// the two a type does is found by scanning a known value into it.
func copiesGUID(t reflect.Type) bool {
	if t == nil || t.Kind() != reflect.Pointer {
		return false
	}

	if known, ok := guidCopiers.Load(t); ok {
		return known.(bool)
	}

	copies := false

	if held := t.Elem(); holdsGUID(held) {
		given := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
		v := reflect.New(held)

		if sql.ConvertAssign(driver.ScanContext{}, v.Interface(), given) == nil {
			kept, ok := guidOf(v.Elem())
			copies = ok && kept == [16]byte(given)
		}
	}

	guidCopiers.Store(t, copies)

	return copies
}

// holdsGUID reports whether t is a 16-byte array, a pointer to what holds one, or
// a struct with one, as sql.Null and uuid.NullUUID are.
func holdsGUID(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Array:
		return t.Len() == 16 && t.Elem().Kind() == reflect.Uint8
	case reflect.Pointer:
		return holdsGUID(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); f.Type.Kind() == reflect.Array && holdsGUID(f.Type) {
				return true
			}
		}
	}

	return false
}

// guidOf returns the 16 bytes v, of a type holdsGUID accepts, has.
func guidOf(v reflect.Value) (out [16]byte, ok bool) {
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return out, false
		}

		v = v.Elem()
	}

	if v.Kind() == reflect.Struct {
		for i := range v.NumField() {
			if f := v.Field(i); f.Kind() == reflect.Array && holdsGUID(f.Type()) {
				return guidOf(f)
			}
		}

		return out, false
	}

	for i := range out {
		out[i] = byte(v.Index(i).Uint())
	}

	return out, true
}
