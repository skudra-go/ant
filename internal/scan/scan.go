// Package scan maps database rows onto Go values.
package scan

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"reflect"
	"slices"
	"unsafe"

	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
)

// Row is the subset of *sql.Rows the scanner reads. It also accepts an
// executor's rows wrapper that reports an error arriving while rows are read.
type Row interface {
	Scan(dest ...any) error
	Columns() ([]string, error)
}

// For returns a function that scans the current row into a t at an address. It
// takes t as a value, not as a type parameter, so that the code to read a row is
// compiled once and not again for each model (#668). A value type
// such as int takes the single result column. A struct takes columns by name:
// columns with no field are ignored, and fields with no column are left alone.
// Two columns for one field are an error: SELECT * over a join returns an id
// from each table, and taking the last would give the row the other's id.
// A time is held in UTC, whatever zone the driver decoded it in, and a type
// database/sql cannot fill by itself is read as meta.ReaderFor says.
// Models are those registered in the context, used for scan diagnostics.
func For(rows Row, t reflect.Type, models []*meta.Model) (func(unsafe.Pointer) error, error) {
	return reader(rows, t, models, nil)
}

// Projected is For for a projection's result: a NULL into a field that zero
// says to read as its zero value leaves that field zero, where database/sql
// would refuse it. An aggregate over no rows, or a column of an outer join's
// side with no row, gives one in ordinary use.
func Projected(
	rows Row,
	t reflect.Type,
	zero func(*meta.Field) bool,
) (func(unsafe.Pointer) error, error) {
	return reader(rows, t, nil, zero)
}

// valueError is the error of scanning a row into t, which takes one column. For a
// row with more, database/sql counts the destinations of a Scan the caller never
// wrote. Columns is only asked for once a scan has failed, since it allocates.
func valueError(rows Row, t reflect.Type, err error) error {
	columns, columnsErr := rows.Columns()
	if columnsErr != nil || len(columns) == 1 {
		return err
	}

	use := "a struct with a field for each column"

	if k := t.Kind(); (k == reflect.Pointer || k == reflect.Slice) && !meta.IsValue(t.Elem()) {
		use = t.Elem().String()
	}

	return fmt.Errorf(
		"ant: %s takes one column, and the result has %d: to read a row, use %s",
		t,
		len(columns),
		use,
	)
}

func arrayReader(rows Row, needed bool) Row {
	if r, ok := rows.(exec.Rows); ok {
		return exec.PlanArrays(r, needed)
	}

	return rows
}

func reader(
	source Row,
	t reflect.Type,
	models []*meta.Model,
	zero func(*meta.Field) bool,
) (func(unsafe.Pointer) error, error) {
	if meta.IsValue(t) {
		rows := arrayReader(source, t.Kind() == reflect.Slice || t.Kind() == reflect.Pointer)
		utc := meta.InUTC(t)
		read := meta.ReaderFor(t)

		// Reuse one one-element argument slice across rows: passing a single
		// value to the variadic Scan through an interface builds a fresh []any
		// per row, which the allocation budget counts. Scan reads the values
		// synchronously, so the slice is safe to reuse (as the struct path does).
		arg := make([]any, 1)

		switch {
		case utc == nil && read == nil:
			return func(dst unsafe.Pointer) error {
				arg[0] = reflect.NewAt(t, dst).Interface()

				if err := rows.Scan(arg...); err != nil {
					return valueError(rows, t, err)
				}

				return nil
			}, nil
		case read != nil:
			return func(dst unsafe.Pointer) error {
				arg[0] = read(dst)

				if err := rows.Scan(arg...); err != nil {
					return valueError(rows, t, err)
				}

				if utc != nil {
					utc(dst)
				}

				return nil
			}, nil
		}

		return func(dst unsafe.Pointer) error {
			arg[0] = reflect.NewAt(t, dst).Interface()

			if err := rows.Scan(arg...); err != nil {
				return valueError(rows, t, err)
			}

			utc(dst)

			return nil
		}, nil
	}

	columns, err := source.Columns()
	if err != nil {
		return nil, err
	}

	model := meta.OfType(t)

	// The fields holding a time are found once, so a row moves only those to
	// UTC, and every other column costs what it did before. They share one
	// block with fields, so finding them allocates nothing more.
	block := make([]*meta.Field, 2*len(columns))
	fields, times := block[:len(columns)], block[len(columns):len(columns)]

	var driverOnly bool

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

		driverOnly = driverOnly || fields[i].DriverOnly()
	}

	rows := arrayReader(source, driverOnly)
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

	return func(dst unsafe.Pointer) error {
		for i, f := range fields {
			switch {
			case f == nil:
				dest[i] = new(any)
			case zeroed != nil && zeroed[i] != nil:
				z := zeroed[i]
				z.entity = dst
				z.dst = f.Dest(z.entity)
				dest[i] = z
			default:
				dest[i] = f.Dest(dst)
			}
		}

		// Scanned first and moved after, so a NULL or a value no time comes
		// from is refused by database/sql, as it is for any other field.
		if err := rows.Scan(dest...); err != nil {
			return scanError(rows, model, models, fields, err)
		}

		for _, f := range times {
			f.InUTC(dst)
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

// ScanTarget implements exec.Targeted.
func (z *zeroNull) ScanTarget() any { return z.dst }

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

// scanError names the model and field a failed scan met NULL in, when the
// field's type cannot hold one, and the fix: database/sql's message names only a
// column, and words the failure by the field's type. The row is read again into
// plain values to check for NULL in that column.
// Any other failure, such as text into an int, is returned as it is. The
// original error stays wrapped, so errors.Is and errors.As still reach it.
func scanError(
	rows Row,
	model *meta.Model,
	models []*meta.Model,
	fields []*meta.Field,
	err error,
) error {
	i := exec.ScanErrorIndex(err)
	if i < 0 || i >= len(fields) {
		return err
	}

	f := fields[i]
	if f == nil || holdsNull(f.Type) {
		return err
	}

	dest := make([]any, len(fields))

	var value, discard any

	for j := range dest {
		dest[j] = &discard
	}

	dest[i] = &value

	if rows.Scan(dest...) != nil || value != nil {
		return err
	}

	fix := fmt.Sprintf("make it *%s or sql.Null[%s]", f.Type, f.Type)

	if slices.Contains(models, model) && !model.ReadOnly && !f.ReadOnly && !f.Computed &&
		(f == model.Created || f == model.Updated) {
		table := model.Table.Name

		if model.Table.Schema != "" {
			table = model.Table.Schema + "." + table
		}

		fix = fmt.Sprintf(
			"ant maintains this timestamp; if %s.%s contains NULLs, backfill them and make the column NOT NULL; "+
				"otherwise, check the query or use a nullable result field",
			table,
			f.Column,
		)
	}

	return &scanColumnError{
		model: model.Type.Name(),
		field: f.Name,
		typ:   f.Type,
		fix:   fix,
		err:   err,
	}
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

// scanColumnError wraps a scan failure with the model and field the NULL could
// not be read into, and the fix.
type scanColumnError struct {
	model string
	field string
	typ   reflect.Type
	fix   string
	err   error
}

func (e *scanColumnError) Error() string {
	return fmt.Sprintf(
		"ant: %s.%s is NULL in the database but the field is a %s: %s: %v",
		e.model,
		e.field,
		e.typ,
		e.fix,
		e.err,
	)
}

// Unwrap returns the original scan error.
func (e *scanColumnError) Unwrap() error { return e.err }
