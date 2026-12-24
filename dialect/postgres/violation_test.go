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

// A stale statement is told apart by the routine that raised the error, since both
// codes stand for other errors too (#693).
func TestStale(t *testing.T) {
	for _, c := range []struct {
		code, routine string
		want          bool
	}{
		{"0A000", "RevalidateCachedQuery", true},
		{"XX000", "getTypeInputInfo", true},
		{"XX000", "getTypeBinaryInputInfo", true},
		{"0A000", "transformWithClause", false},
		{"XX000", "relation_open", false},
		{"42P01", "RevalidateCachedQuery", false},
		{"0A000", "", false},
	} {
		err := fmt.Errorf("select: %w", &pgconn.PgError{Code: c.code, Routine: c.routine})

		if got := stale(err); got != c.want {
			t.Errorf("%s from %q: got %v", c.code, c.routine, got)
		}
	}

	if stale(nil) || stale(errors.New("cached plan must not change result type")) {
		t.Error("an error that is not PostgreSQL's is not stale")
	}
}
