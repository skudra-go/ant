package postgres

import (
	"errors"
	"reflect"
	"strings"

	"github.com/skudra-go/ant/dialect"
)

func init() { dialect.RegisterViolations(violation) }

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
