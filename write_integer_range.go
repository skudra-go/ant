package ant

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
)

// checkIntegerRanges validates integer values against the width of the
// explicitly declared SQL integer columns they are written to (#473).
//
// A Go int is 64-bit on the platforms ant targets, so storing it in a narrower
// column (smallint/int2, integer/int4) is rejected by the database only while
// the driver encodes the argument. For PostgreSQL that failure happens inside
// pgx before the statement is sent, with no SQLSTATE and no typed error, so
// KindOf would answer KindInternal (a 500) for a value the caller can fix.
// Catching the overflow here returns the ordinary ValidationError, which
// KindOf places as KindInvalid, matching the 22003 the server reports for the
// same overflow once it does see the value (MySQL/MariaDB, or a numeric
// column).
//
// The check runs wherever model rules run (the entities of Insert, SaveChanges,
// Upsert, InsertMany and UpdateMany, and Query.Check audits), over the fields the
// write stores, plus ant.Set, which has no entity to run rules on. Only fields whose Storage.Type names a
// narrower integer family are checked. A field with no explicit type is
// migrated to a width that matches its Go type (int -> bigint on PostgreSQL),
// so it cannot overflow and is left alone; an externally created narrower
// table with no declared type is not visible to ant and still reaches the
// driver, whose server-side code 22003 classifies correctly when the server
// sees the value. This keeps the check additive and free of false positives.
func checkIntegerRanges(model *meta.Model, entity unsafe.Pointer, fields []*meta.Field) error {
	var failures []error

	for _, f := range fields {
		if verr := integerRangeError(model, f, f.Value(entity)); verr != nil {
			failures = append(failures, verr)
		}
	}

	return errors.Join(failures...)
}

// integerRangeError checks one bound value against f's declared integer width.
// rv is the field value as meta.Field.Value returns it, or reflect.ValueOf of
// an ant.Set argument. It returns nil when the column is not a declared
// integer family, the value is NULL, or it is within range.
func integerRangeError(model *meta.Model, f *meta.Field, rv reflect.Value) *ValidationError {
	width, unsigned, known := integerColumnWidth(f.Storage.Type)
	if !known || !rv.IsValid() {
		return nil
	}

	// Follow pointers and interfaces to the concrete value. A nil chain is
	// SQL NULL, which is in range.
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil
		}

		rv = rv.Elem()
		if !rv.IsValid() {
			return nil
		}
	}

	// A driver.Valuer may transform the value the driver actually binds, so
	// defer to it rather than risk rejecting a value Value would bring into
	// range. The standard sql.Null* wrappers are the exception: their Value
	// returns the raw field, so they are unwrapped and checked below.
	if implementsDriverValuer(rv.Type()) && !isStandardNullType(rv.Type()) {
		return nil
	}

	// sql.NullInt64 and the generic sql.Null[T] are { V, Valid bool } with
	// Valid the second field. An invalid wrapper is NULL; otherwise check V.
	if rv.Kind() == reflect.Struct {
		if valid, ok := nullableValid(rv); ok {
			if !valid {
				return nil
			}

			rv = rv.Field(0)
		} else {
			// A non-integer struct (time.Time, ...) is not a range candidate.
			return nil
		}
	}

	// A bare tinyint/int1 is signed (-128..127) on MySQL/MariaDB but unsigned
	// (0..255) on SQL Server, and this shared write path does not know the
	// dialect. Do not pre-enforce that ambiguous width: enforcing the signed
	// bound would reject valid SQL Server values 128..255. A real overflow is
	// still classified from the server/driver. Explicit "tinyint unsigned" is
	// unambiguous and is enforced above.
	if width == 8 && !unsigned {
		return nil
	}

	var overflow bool

	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		overflow = intOverflowsColumn(rv.Int(), width, unsigned)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		overflow = uintOverflowsColumn(rv.Uint(), width, unsigned)
	default:
		return nil
	}

	if !overflow {
		return nil
	}

	return &ValidationError{
		Model: model.Type.Name(),
		Field: f.JSON,
		Err:   errors.New(integerRangeMessage(f.Storage.Type, width, unsigned)),
	}
}

var driverValuerType = reflect.TypeFor[driver.Valuer]()

func implementsDriverValuer(t reflect.Type) bool {
	return t.Implements(driverValuerType) || reflect.PointerTo(t).Implements(driverValuerType)
}

// isStandardNullType reports whether t is one of database/sql's Null* wrappers
// or the generic sql.Null[T]. Their Value returns the raw inner value, so the
// range check can safely unwrap them.
func isStandardNullType(t reflect.Type) bool {
	return t.PkgPath() == "database/sql" && strings.HasPrefix(t.Name(), "Null")
}

// nullableValid reports whether rv is a sql.Null-like { value, Valid bool }
// struct and returns its Valid flag.
func nullableValid(rv reflect.Value) (bool, bool) {
	if rv.NumField() != 2 {
		return false, false
	}

	valid := rv.Field(1)
	if valid.Kind() != reflect.Bool || rv.Type().Field(1).Name != "Valid" {
		return false, false
	}

	return valid.Bool(), true
}

func integerRangeMessage(columnType string, bits int, unsigned bool) string {
	if unsigned {
		return fmt.Sprintf(
			"value must fit in a %s column (0 to %d)",
			columnType,
			unsignedIntMax(bits),
		)
	}

	min, max := signedIntBounds(bits)

	return fmt.Sprintf(
		"value must fit in a %s column (%d to %d)",
		columnType,
		min,
		max,
	)
}

// integerColumnWidth maps a declared SQL integer type name to its bit width.
// The match is deliberately limited to the standard integer families so an
// unknown or non-integer type is skipped rather than guessed.
func integerColumnWidth(columnType string) (bits int, unsigned bool, ok bool) {
	s := strings.ToLower(strings.TrimSpace(columnType))
	if s == "" {
		return 0, false, false
	}

	unsigned = strings.Contains(s, "unsigned")

	// Drop a display width / precision parenthesis, e.g. "int(11)" or
	// "bigint(20)"; it does not change the storage width.
	if i := strings.IndexByte(s, '('); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}

	// The unsigned qualifier is a suffix (or prefix) on the base type.
	s = strings.ReplaceAll(s, " unsigned", "")
	s = strings.TrimPrefix(s, "unsigned ")
	s = strings.TrimSpace(s)

	switch s {
	case "tinyint", "int1":
		return 8, unsigned, true
	case "smallint", "int2":
		return 16, unsigned, true
	case "mediumint":
		return 24, unsigned, true
	case "integer", "int", "int4":
		return 32, unsigned, true
	case "bigint", "int8":
		return 64, unsigned, true
	default:
		return 0, false, false
	}
}

func signedIntBounds(bits int) (min, max int64) {
	switch bits {
	case 8:
		return math.MinInt8, math.MaxInt8
	case 16:
		return math.MinInt16, math.MaxInt16
	case 24:
		return -1 << 23, 1<<23 - 1
	case 32:
		return math.MinInt32, math.MaxInt32
	default:
		return math.MinInt64, math.MaxInt64
	}
}

func signedMax(bits int) int64 {
	_, max := signedIntBounds(bits)

	return max
}

func unsignedIntMax(bits int) uint64 {
	if bits >= 64 {
		return math.MaxUint64
	}

	return 1<<bits - 1
}

func intOverflowsColumn(n int64, bits int, columnUnsigned bool) bool {
	if columnUnsigned {
		return n < 0 || uint64(n) > unsignedIntMax(bits)
	}

	min, max := signedIntBounds(bits)

	return n < min || n > max
}

func uintOverflowsColumn(n uint64, bits int, columnUnsigned bool) bool {
	if columnUnsigned {
		return n > unsignedIntMax(bits)
	}

	return n > uint64(signedMax(bits))
}
