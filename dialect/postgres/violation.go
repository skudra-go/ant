package postgres

import (
	"reflect"
	"strings"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/internal/exec"
)

func init() {
	dialect.RegisterViolations(violation)
	exec.RegisterStale(stale)
}

// stale recognizes what PostgreSQL answers to a statement that pgx prepared before a
// migration changed a column's type. It refuses one whose result would have other
// types, and one with a parameter of a type that is gone, such as an enum that was
// made again. Both codes also stand for other errors, so the routine that raised the
// error, which PostgreSQL sends as a field of its own, tells them apart. pgjdbc and
// Rails recognize the first in the same way.
//
// Only pgx v5 forgets such a statement by itself, so only its errors count.
func stale(err error) bool {
	e, ok := serverError(err)
	if !ok || e.value.Type().PkgPath() != "github.com/jackc/pgx/v5/pgconn" {
		return false
	}

	routine := e.text("Routine")

	switch e.text("Code") {
	case "0A000":
		return routine == "RevalidateCachedQuery"
	case "XX000":
		return routine == "getTypeInputInfo" || routine == "getTypeBinaryInputInfo"
	}

	return false
}

// violation reads the constraint a statement broke from the driver's error, which
// has it apart from the message.
func violation(err error) (dialect.Violation, bool) {
	e, ok := serverError(err)
	if !ok || !strings.HasPrefix(e.text("Code"), "23") {
		return dialect.Violation{}, false
	}

	v := dialect.Violation{Name: e.text(e.constraint)}

	if column := e.text(e.column); column != "" {
		v.Columns = []string{column}
	}

	return v, true
}

// answer is what the server said, as a driver's error holds it: a struct with a
// field for each part of the message. The fields are read by reflection, as in
// Explain, so the dialect imports no driver.
type answer struct {
	value reflect.Value

	// constraint and column name the fields that drivers call differently.
	constraint, column string
}

func (a answer) text(field string) string {
	f := a.value.FieldByName(field)
	if f.Kind() != reflect.String {
		return ""
	}

	return f.String()
}

// serverError finds the error of a driver that ant knows in err's chain: pgx, or
// lib/pq.
func serverError(err error) (found answer, ok bool) {
	ok = errs.Find(err, func(e error) bool {
		v := reflect.ValueOf(e)
		if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
			return false
		}

		v = v.Elem()

		switch t := v.Type(); t.PkgPath() + "." + t.Name() {
		case "github.com/jackc/pgx/v5/pgconn.PgError", "github.com/jackc/pgconn.PgError":
			found = answer{v, "ConstraintName", "ColumnName"}
		case "github.com/lib/pq.Error":
			found = answer{v, "Constraint", "Column"}
		default:
			return false
		}

		return true
	})

	return found, ok
}
