package exec

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"sync"
)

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
		if i >= len(r.guids) || !r.guids[i] || !copiesGUID(reflect.TypeOf(target(d))) {
			continue
		}

		// The caller may scan every row into the same dest, so it stays as it is.
		if swapped == nil {
			swapped = append(swapped, dest...)
		}

		swapped[i] = guidDest{d}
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
