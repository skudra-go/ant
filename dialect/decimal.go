package dialect

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// RangeError is a value the database would not store as it is, refused before
// the statement is sent. Its SQLSTATE is 22003, numeric value out of range, so
// ant.KindOf calls it the request's fault.
type RangeError struct {
	msg string
}

func (e *RangeError) Error() string { return e.msg }

// SQLState returns 22003.
func (e *RangeError) SQLState() string { return "22003" }

// shopspring is the package of the decimal type most Go code uses, matched by
// name so that ant does not import it.
const shopspring = "github.com/shopspring/decimal"

// exactDecimal refuses a decimal that a column would keep fewer digits of than
// it has: one that is not a whole number in int64's range, with more than
// digits significant digits. SQLite stores such a value in a NUMERIC column
// as an 8-byte float, and gave it back rounded, with no error (#460).
func exactDecimal(v any, digits int) any {
	rv := pointedAt(reflect.ValueOf(v))
	if !rv.IsValid() {
		return v
	}

	// An sql.Null passes its value on as it is, and a NULL one has none.
	if t := rv.Type(); t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null[") {
		if !rv.FieldByName("Valid").Bool() {
			return v
		}

		rv = pointedAt(rv.FieldByName("V"))
		if !rv.IsValid() {
			return v
		}
	}

	t := rv.Type()
	if t.PkgPath() != shopspring || t.Name() != "Decimal" && t.Name() != "NullDecimal" {
		return v
	}

	valuer, ok := rv.Interface().(driver.Valuer)
	if !ok {
		return v
	}

	value, err := valuer.Value()
	if err != nil {
		return failed{err}
	}

	text, ok := value.(string)
	if !ok {
		return v
	}

	if n := significant(text); n > digits {
		return failed{&RangeError{
			fmt.Sprintf(
				"ant: a decimal with %d significant digits is more than this database keeps exactly (%d): "+
					"it would be stored rounded. Store it in smaller units, such as whole cents in an int64",
				n,
				digits,
			),
		}}
	}

	return v
}

// pointedAt follows an interface and then pointers to the value at their end. It
// returns the zero Value at a nil one, and for a pointer type with no end.
func pointedAt(rv reflect.Value) reflect.Value {
	if rv.Kind() == reflect.Interface {
		rv = rv.Elem()
	}

	if !rv.IsValid() || pointee(rv.Type()).Kind() == reflect.Pointer {
		return reflect.Value{}
	}

	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return reflect.Value{}
		}

		rv = rv.Elem()
	}

	return rv
}

// significant returns how many significant digits the decimal text has, or 0
// for a whole number that int64 holds, which is stored exactly.
func significant(text string) int {
	whole, fraction, _ := strings.Cut(text, ".")
	fraction = strings.TrimRight(fraction, "0")

	if fraction == "" {
		if _, err := strconv.ParseInt(whole, 10, 64); err == nil {
			return 0
		}
	}

	whole = strings.TrimLeft(strings.TrimLeft(whole, "+-"), "0")
	digits := whole + fraction

	if whole == "" {
		digits = strings.TrimLeft(fraction, "0")
	}

	return len(digits)
}
