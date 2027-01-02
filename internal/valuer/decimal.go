package valuer

import (
	"fmt"
	"math/big"
	"reflect"
	"strconv"
	"strings"
)

// SignificantDigits returns how many significant digits the decimal text has, or 0
// for a whole number that int64 holds, which is stored exactly.
func SignificantDigits(text string) int {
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

// Held is the value a field of type t holds: a pointer's element, or the
// value of an sql.Null and the other nullable structs with a Valid flag.
func Held(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t.Kind() == reflect.Struct && t.NumField() == 2 {
		if valid, ok := t.FieldByName("Valid"); ok && valid.Type.Kind() == reflect.Bool &&
			valid.Index[0] == 1 {
			return t.Field(0).Type
		}
	}

	return t
}

// IsDecimal reports whether t holds a shopspring decimal: the Decimal itself,
// a pointer to one, a NullDecimal or sql.Null[Decimal], a type that embeds one,
// or a named type defined over one. The driver binds such a value as its string, so
// the type decides, not the value. Named by package path, as the DDL writers name
// it, so the dependency stays optional.
func IsDecimal(t reflect.Type) bool {
	t = Held(t)

	if t.PkgPath() == "github.com/shopspring/decimal" && t.Name() == "Decimal" {
		return true
	}

	if t.Kind() != reflect.Struct {
		return false
	}

	// A named type defined over Decimal (type Money decimal.Decimal) has the
	// same two fields, whatever its package: a value and an exponent.
	if t.NumField() == 2 {
		value := t.Field(0)
		exp := t.Field(1)

		if value.Name == "value" && value.Type == reflect.TypeFor[*big.Int]() &&
			exp.Name == "exp" &&
			exp.Type.Kind() == reflect.Int32 {
			return true
		}
	}

	for f := range t.Fields() {
		if f.Anonymous && IsDecimal(f.Type) {
			return true
		}
	}

	return false
}

// DecimalType returns the decimal type of a database for values with up to
// whole digits before the point and fraction after it, "" for a database it
// does not know, or an error if none holds them.
//
// It is the type a decimal column gets with no precision declared, with the point
// moved only as far as the values need. It keeps every digit the database allows,
// as a value compared with the column can be longer than the rows' own.
func DecimalType(database string, whole, fraction int) (string, error) {
	var digits, scale, maxScale int

	switch database {
	case "sqlite":
		return "numeric", nil
	case "mysql":
		digits, scale, maxScale = 65, 30, 30
	case "mariadb":
		digits, scale, maxScale = 65, 30, 38
	case "sqlserver":
		digits, scale, maxScale = 38, 18, 38
	default:
		return "", nil
	}

	if whole+fraction > digits || fraction > maxScale {
		return "", fmt.Errorf(
			"it needs %d digits before the point and %d after it, "+
				"and a decimal on %s has at most %d digits, %d of them after the point",
			whole,
			fraction,
			database,
			digits,
			maxScale,
		)
	}

	scale = min(max(scale, fraction), digits-whole)

	return fmt.Sprintf("decimal(%d,%d)", digits, scale), nil
}

// DecimalDigits returns how many digits the decimal text has before the point
// and after it, without the zeros that change nothing. It reports false for
// text that is no plain decimal.
func DecimalDigits(text string) (whole, fraction int, ok bool) {
	text = strings.TrimPrefix(text, "-")
	before, after, _ := strings.Cut(text, ".")

	if before+after == "" || strings.Trim(before+after, "0123456789") != "" {
		return 0, 0, false
	}

	return len(strings.TrimLeft(before, "0")), len(strings.TrimRight(after, "0")), true
}
