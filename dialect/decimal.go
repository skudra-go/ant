package dialect

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"strings"

	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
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

	held, ok := rv.Interface().(driver.Valuer)
	if !ok {
		return v
	}

	value, err := held.Value()
	if err != nil {
		return failed{err}
	}

	text, ok := value.(string)
	if !ok {
		return v
	}

	if n := valuer.SignificantDigits(text); n > digits {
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

// decimalType returns the type to cast e to if it is a bound decimal, and "" for any
// other. The driver binds a decimal as text, and a database reads that text as a number
// only beside a column, which is not where a CASE or a COALESCE gives it: there "9" was
// more than "10". PostgreSQL types such a value itself, as Syntax.ValueType says.
func (r *renderer) decimalType(e qb.Expr) string {
	whole, fraction, ok := r.boundDecimal(e)
	if !ok || r.s.ValueType != nil {
		return ""
	}

	name, err := valuer.DecimalType(r.d.Name(), whole, fraction)
	if err != nil && r.err == nil {
		r.err = &RangeError{fmt.Sprintf("ant: a decimal in an expression: %v", err)}
	}

	return name
}

// boundDecimal returns how many digits e has before the point and after it, if it is a
// bound value that reaches the driver as the text of a decimal.
func (r *renderer) boundDecimal(e qb.Expr) (whole, fraction int, ok bool) {
	p, ok := qb.ParamOf(e)
	if !ok {
		return 0, 0, false
	}

	v := p.Value
	if secret, ok := v.(qb.Secret); ok {
		v = secret.V
	}

	if v == nil || plain(v) || !valuer.IsDecimal(reflect.TypeOf(v)) {
		return 0, 0, false
	}

	// Binding reports an error, and a NULL has no digits.
	bound, err := driver.DefaultParameterConverter.ConvertValue(boundValue(r.s, v))
	if err != nil {
		return 0, 0, false
	}

	text, ok := bound.(string)
	if !ok {
		return 0, 0, false // a type with a Value of its own, such as cents
	}

	return valuer.DecimalDigits(text)
}

// decimalValue writes e, a result of a CASE or an argument of a COALESCE, with a bound
// decimal cast to one.
func (r *renderer) decimalValue(e qb.Expr) {
	if name := r.decimalType(e); name != "" {
		e = qb.Cast{Value: e, Type: name}
	}

	r.expr(e)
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
