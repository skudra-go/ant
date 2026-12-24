package postgres

import (
	"errors"
	"reflect"
	"strings"

	"github.com/skudra-go/ant/dialect"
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
func stale(err error) bool {
	pg := pgError(err, 0)
	if !pg.IsValid() {
		return false
	}

	routine := pg.FieldByName("Routine").String()

	switch pg.FieldByName("Code").String() {
	case "0A000":
		return routine == "RevalidateCachedQuery"
	case "XX000":
		return routine == "getTypeInputInfo" || routine == "getTypeBinaryInputInfo"
	}

	return false
}

// violation reads the constraint a statement broke from pgx's *pgconn.PgError,
// whose ConstraintName and ColumnName fields hold it apart from the message.
// The fields are read by reflection, as in Explain, so the dialect imports no
// driver.
func violation(err error) (dialect.Violation, bool) {
	pg := pgError(err, 0)
	if !pg.IsValid() || !strings.HasPrefix(pg.FieldByName("Code").String(), "23") {
		return dialect.Violation{}, false
	}

	v := dialect.Violation{Name: pg.FieldByName("ConstraintName").String()}

	if column := pg.FieldByName("ColumnName").String(); column != "" {
		v.Columns = []string{column}
	}

	return v, true
}

// pgError finds a *pgconn.PgError in err's chain, through both forms of
// Unwrap, and returns the struct it points to.
func pgError(err error, depth int) reflect.Value {
	if err == nil || depth > 32 {
		return reflect.Value{}
	}

	v := reflect.ValueOf(err)
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		t := v.Type().Elem()
		if t.Kind() == reflect.Struct && t.Name() == "PgError" &&
			t.PkgPath() == "github.com/jackc/pgx/v5/pgconn" {
			return v.Elem()
		}
	}

	switch u := err.(type) {
	case interface{ Unwrap() []error }:
		for _, inner := range u.Unwrap() {
			if found := pgError(inner, depth+1); found.IsValid() {
				return found
			}
		}

		return reflect.Value{}
	}

	return pgError(errors.Unwrap(err), depth+1)
}
