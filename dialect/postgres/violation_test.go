package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// The constraint comes from pgx's fields, found through both forms of Unwrap,
// and only for a violation, class 23 (#302).
func TestViolation(t *testing.T) {
	unique := &pgconn.PgError{Code: "23505", ConstraintName: "users_email_key"}
	notNull := &pgconn.PgError{Code: "23502", ColumnName: "nick"}

	got, ok := violation(fmt.Errorf("insert: %w", unique))
	if !ok || got.Name != "users_email_key" || got.Columns != nil {
		t.Errorf("unique: got %+v, %v", got, ok)
	}

	got, ok = violation(errors.Join(errors.New("rollback"), notNull))
	if !ok || got.Name != "" || len(got.Columns) != 1 || got.Columns[0] != "nick" {
		t.Errorf("not null: got %+v, %v", got, ok)
	}

	if _, ok := violation(&pgconn.PgError{Code: "40P01", ConstraintName: "x"}); ok {
		t.Error("a deadlock is no violation")
	}

	if _, ok := violation(errors.New("plain")); ok {
		t.Error("a plain error is no violation")
	}
}
