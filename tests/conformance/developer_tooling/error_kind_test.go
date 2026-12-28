package developer_tooling

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/exec"
)

// KindOf places every sentinel ant returns, and leaves the rest internal.
func TestKindOfSentinels(t *testing.T) {
	require.Equal(t, ant.KindNotFound, ant.KindOf(ant.ErrNotFound))
	require.Equal(t, ant.KindInvalid, ant.KindOf(ant.ErrPaging))
	require.Equal(t, ant.KindInvalid, ant.KindOf(ant.ErrNoAssignment))
	require.Equal(t, ant.KindInvalid, ant.KindOf(ant.ErrCursor))
	require.Equal(t, ant.KindConflict, ant.KindOf(ant.ErrConcurrency))
	require.Equal(t, ant.KindConflict, ant.KindOf(&ant.ConcurrencyError{Model: "User", Key: 1}))

	require.Equal(t, ant.KindInvalid, ant.KindOf(
		&ant.ValidationError{Model: "User", Field: "Name", Err: errors.New("too short")},
	))

	// A sentinel wrapped in a message is still that sentinel.
	require.Equal(t, ant.KindNotFound, ant.KindOf(fmt.Errorf("load user: %w", ant.ErrNotFound)))

	// Two failed fields are one invalid request.
	require.Equal(t, ant.KindInvalid, ant.KindOf(errors.Join(
		&ant.ValidationError{Model: "User", Field: "Name", Err: errors.New("too short")},
		&ant.ValidationError{Model: "User", Field: "Email", Err: errors.New("not an address")},
	)))
}

// KindOf places the errors a caller can cause.
func TestKindOfTheRestInternal(t *testing.T) {
	require.Equal(t, ant.KindInternal, ant.KindOf(nil))
	require.Equal(t, ant.KindInternal, ant.KindOf(ant.ErrZeroKey))
	require.Equal(t, ant.KindInternal, ant.KindOf(ant.ErrNoKey))
	require.Equal(t, ant.KindInternal, ant.KindOf(ant.ErrNotOpen))
	require.Equal(t, ant.KindInternal, ant.KindOf(errors.New("boom")))
}

// KindOf sends a canceled request to KindCanceled. A deadline is the
// server's own limit (a timeout or a context deadline), not a client that
// stopped waiting, so it is KindUnavailable.
func TestKindOfCanceledAndDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	require.Equal(t, ant.KindCanceled, ant.KindOf(ctx.Err()))

	deadline, stop := context.WithTimeout(t.Context(), 0)
	defer stop()

	require.Equal(t, ant.KindUnavailable, ant.KindOf(deadline.Err()))
}

// fakeState is a driver error carrying a SQLSTATE code.
type fakeState struct {
	state string
}

func (e fakeState) Error() string    { return "fake: " + e.state }
func (e fakeState) SQLState() string { return e.state }

// KindOf places a SQLSTATE code, class first and then the code itself.
func TestKindOfSQLState(t *testing.T) {
	for _, test := range []struct {
		state string
		want  ant.ErrorKind
	}{
		{"23505", ant.KindConflict},
		{"23502", ant.KindInvalid},
		{"23514", ant.KindInvalid},
		{"22P02", ant.KindInvalid},
		{"40001", ant.KindRetry},
		{"40P01", ant.KindRetry},
		{"53300", ant.KindUnavailable},
		{"25006", ant.KindUnavailable},
		{"53100", ant.KindUnavailable},
		{"53200", ant.KindUnavailable},
		{"57000", ant.KindUnavailable},
		{"57014", ant.KindUnavailable},
		{"57P01", ant.KindUnavailable},
		{"57P03", ant.KindUnavailable},
		{"55P03", ant.KindRetry},
		{"08006", ant.KindUnavailable},
		{"42P01", ant.KindInternal},
		{"X", ant.KindInternal},
		{"2", ant.KindInternal},
	} {
		wrapped := fmt.Errorf("run: %w", fakeState{test.state})

		require.Equal(t, test.want, ant.KindOf(fakeState{test.state}), test.state)
		require.Equal(t, test.want, ant.KindOf(wrapped), test.state)
	}
}

// Connection failures that carry no SQLSTATE (a refused dial or a dropped
// connection, plus the database/sql bad-conn sentinels) are the database being
// unavailable, so a handler answers 503 instead of logging a 500 bug. Matching
// is by error type so wrapped driver and net errors count.
func TestKindOfConnectionErrors(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}

	for _, err := range []error{
		driver.ErrBadConn,
		sql.ErrConnDone,
		refused,
		fmt.Errorf("query: %w", driver.ErrBadConn),
		fmt.Errorf("conn done: %w", sql.ErrConnDone),
		fmt.Errorf("dial: %w", refused),
	} {
		require.Equal(t, ant.KindUnavailable, ant.KindOf(err), err.Error())
	}
}

// Every 23503 is a conflict, including a bare driver code with no statement.
func TestKindOfForeignKeyWithoutStatement(t *testing.T) {
	require.Equal(t, ant.KindConflict, ant.KindOf(fakeState{"23503"}))
}

// Every 23503 is a conflict, whatever the statement text says. The old
// HasPrefix("DELETE") guess missed a CTE delete, a leading comment and an
// UPDATE that changes a referenced key, classifying them as KindInvalid.
func TestKindOfForeignKeyAnyStatementIsConflict(t *testing.T) {
	statements := []string{
		`WITH gone AS (DELETE FROM users WHERE id = 1) SELECT * FROM gone`,
		`/* hint */ DELETE FROM users WHERE id = 1`,
		`UPDATE orders SET user_id = 2 WHERE id = 3`,
	}

	for _, statement := range statements {
		err := &exec.Error{SQL: statement, Err: fakeState{"23503"}}

		require.Equal(t, ant.KindConflict, ant.KindOf(err), statement)
	}
}

// String names the kind, so a log line says "kind=Invalid" rather than
// "kind=2", and a dashboard can group on a name that does not move when a
// kind is added.
func TestErrorKindString(t *testing.T) {
	for _, test := range []struct {
		kind ant.ErrorKind
		want string
	}{
		{ant.KindInternal, "Internal"},
		{ant.KindNotFound, "NotFound"},
		{ant.KindInvalid, "Invalid"},
		{ant.KindConflict, "Conflict"},
		{ant.KindRetry, "Retry"},
		{ant.KindUnavailable, "Unavailable"},
		{ant.KindCanceled, "Canceled"},
		// A number KindOf never returns keeps the number.
		{ant.ErrorKind(7), "ErrorKind(7)"},
	} {
		require.Equal(t, test.want, test.kind.String())
		require.Equal(t, test.want, fmt.Sprintf("%v", test.kind))
	}

	// %d still writes the number, for a caller that wants it.
	require.Equal(t, "2", fmt.Sprintf("%d", ant.KindInvalid))
}

// A slog line shows the kind's name, which is the case issue 482 reports.
func TestErrorKindInLogLine(t *testing.T) {
	var line bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&line, nil))

	logger.Error("request failed", "kind", ant.KindOf(ant.ErrPaging), "err", ant.ErrPaging)

	require.Contains(t, line.String(), "kind=Invalid")
	require.Contains(t, line.String(), "err=")
}
