// Package scan maps database rows onto Go values.
package scan

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"reflect"
	"slices"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
)

// For returns a function that scans the current row into a *T. A value type
// such as int takes the single result column. A struct takes columns by name:
// columns with no field are ignored, and fields with no column are left alone.
// Two columns for one field are an error: SELECT * over a join returns an id
// from each table, and taking the last would give the row the other's id.
// A time is held in UTC, whatever zone the driver decoded it in, and a type
// database/sql cannot fill by itself is read as meta.ReaderFor says.
func For[T any](rows *sql.Rows) (func(*T) error, error) { return reader[T](rows, nil) }

// Projected is For for a projection's result: a NULL into a field that zero
// says to read as its zero value leaves that field zero, where database/sql
// would refuse it. An aggregate over no rows, or a column of an outer join's
// side with no row, gives one in ordinary use.
func Projected[T any](
	rows *sql.Rows,
	zero func(*meta.Field) bool,
) (func(*T) error, error) {
	return reader[T](rows, zero)
}

func reader[T any](rows *sql.Rows, zero func(*meta.Field) bool) (func(*T) error, error) {
	if meta.IsValue(reflect.TypeFor[T]()) {
		utc := meta.InUTC(reflect.TypeFor[T]())
		read := meta.ReaderFor(reflect.TypeFor[T]())

		switch {
		case utc == nil && read == nil:
			return func(dst *T) error { return rows.Scan(dst) }, nil
		case read != nil:
			return func(dst *T) error {
				if err := rows.Scan(read(unsafe.Pointer(dst))); err != nil {
					return err
				}

				if utc != nil {
					utc(unsafe.Pointer(dst))
				}

				return nil
			}, nil
		}

		return func(dst *T) error {
			if err := rows.Scan(dst); err != nil {
				return err
			}

			utc(unsafe.Pointer(dst))

			return nil
		}, nil
	}

	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}

	model := meta.Of[T]()

	// The fields holding a time are found once, so a row moves only those to
	// UTC, and every other column costs what it did before. They share one
	// block with fields, so finding them allocates nothing more.
	block := make([]*meta.Field, 2*len(columns))
	fields, times := block[:len(columns)], block[len(columns):len(columns)]

	for i, c := range columns {
		fields[i] = model.Column(c)

		if fields[i] == nil {
			continue
		}

		for j := range i {
			if fields[j] == fields[i] {
				return nil, fmt.Errorf(
					"ant: result columns %d and %d are both %q, for %s.%s; alias one of them",
					j+1,
					i+1,
					c,
					model.Type.Name(),
					fields[i].Name,
				)
			}
		}

		if fields[i].HoldsTime() {
			times = append(times, fields[i])
		}
	}

	mixed, err := mixedEndian(rows, fields)
	if err != nil {
		return nil, err
	}

	dest := make([]any, len(columns))

	var zeroed []*zeroNull

	if zero != nil {
		for i, f := range fields {
			if f == nil || !zero(f) {
				continue
			}

			if zeroed == nil {
				zeroed = make([]*zeroNull, len(fields))
			}

			zeroed[i] = &zeroNull{field: f}
		}
	}

	return func(dst *T) error {
		for i, f := range fields {
			switch {
			case f == nil:
				dest[i] = new(any)
			case zeroed != nil && zeroed[i] != nil:
				z := zeroed[i]
				z.entity = unsafe.Pointer(dst)
				z.dst = f.Dest(z.entity)
				dest[i] = z
			default:
				dest[i] = f.Dest(unsafe.Pointer(dst))
			}

			if mixed != nil && mixed[i] {
				dest[i] = &guidDest{dst: dest[i]}
			}
		}

		// Scanned first and moved after, so a NULL or a value no time comes
		// from is refused by database/sql, as it is for any other field.
		if err := rows.Scan(dest...); err != nil {
			return nullInPlainField(rows, model, fields, err)
		}

		for _, f := range times {
			f.InUTC(unsafe.Pointer(dst))
		}

		return nil
	}, nil
}

// zeroNull scans a column into a field, leaving the field's zero value for a
// NULL, and passing any other value on as database/sql would: to the field's
// Scanner, or converted into it.
type zeroNull struct {
	field  *meta.Field
	entity unsafe.Pointer
	dst    any
}

// Scan implements sql.Scanner.
func (z *zeroNull) Scan(src any) error {
	if src == nil {
		z.field.Value(z.entity).SetZero()

		return nil
	}

	if s, ok := z.dst.(sql.Scanner); ok {
		return s.Scan(src)
	}

	return sql.ConvertAssign(driver.ScanContext{}, z.dst, src)
}

// mixedEndian reports, by column, which fields of a 16-byte array type, the
// shape of uuid.UUID, read a SQL Server uniqueidentifier. Its driver gives one
// as 16 bytes with the first three groups byte-reversed, and the UUID's Scan
// copied them as they were, so every read key was another UUID (#373). It is
// nil when no field has that shape, which skips asking for the column types.
func mixedEndian(rows *sql.Rows, fields []*meta.Field) ([]bool, error) {
	shaped := func(f *meta.Field) bool { return f != nil && guidShaped(f.Type) }

	if !slices.ContainsFunc(fields, shaped) {
		return nil, nil
	}

	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}

	out := make([]bool, len(fields))

	for i, c := range types {
		out[i] = i < len(fields) && shaped(fields[i]) && c.DatabaseTypeName() == guidType
	}

	return out, nil
}

// guidType is the name SQL Server's driver gives a uniqueidentifier column.
const guidType = "UNIQUEIDENTIFIER"

// guidShaped reports whether t, under any pointers, is a 16-byte array, as
// uuid.UUID is.
func guidShaped(t reflect.Type) bool {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t != nil && t.Kind() == reflect.Array && t.Len() == 16 &&
		t.Elem().Kind() == reflect.Uint8
}

// Scan is rows.Scan for a statement that scans into fields itself, such as an
// insert's read back of what the database generated: a SQL Server
// uniqueidentifier scanned into a 16-byte array is put in a UUID's byte order
// first, as For does (#373).
func Scan(rows *sql.Rows, dest ...any) error {
	var types []*sql.ColumnType

	for i, d := range dest {
		if !guidShaped(reflect.TypeOf(d)) {
			continue
		}

		if types == nil {
			var err error

			if types, err = rows.ColumnTypes(); err != nil {
				return err
			}
		}

		if i < len(types) && types[i].DatabaseTypeName() == guidType {
			dest[i] = &guidDest{dst: d}
		}
	}

	return rows.Scan(dest...)
}

// guidDest puts the bytes of a SQL Server uniqueidentifier in the order a UUID
// is written, then scans them into dst.
type guidDest struct {
	dst any
}

// Scan implements sql.Scanner.
func (g *guidDest) Scan(src any) error {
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

// nullInPlainField says which field a failed scan met NULL in, when the field's
// type cannot hold one, and how to change it: database/sql's message names a
// column index and a column, not the model or the field, or the fix (#405).
// The row is read again into plain values to find the column, which database/sql
// allows on the current row. Any other failure is returned as it is.
func nullInPlainField(rows *sql.Rows, model *meta.Model, fields []*meta.Field, err error) error {
	values := make([]any, len(fields))
	dest := make([]any, len(fields))

	for i := range values {
		dest[i] = &values[i]
	}

	if rows.Scan(dest...) != nil {
		return err
	}

	for i, f := range fields {
		if f == nil || values[i] != nil || holdsNull(f.Type) {
			continue
		}

		return fmt.Errorf(
			"ant: %s.%s is NULL in the database, but its type %s cannot hold NULL: "+
				"make it *%s, or sql.Null[%s]: %w",
			model.Type.Name(),
			f.Name,
			f.Type,
			f.Type,
			f.Type,
			err,
		)
	}

	return err
}

// holdsNull reports whether a value of t can be given NULL: a pointer, a map, a
// slice or an interface, or a type whose pointer scans itself.
func holdsNull(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
		return true
	}

	return reflect.PointerTo(t).Implements(reflect.TypeFor[sql.Scanner]())
}
