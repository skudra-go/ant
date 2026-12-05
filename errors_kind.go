package ant

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
)

// FailedSQL returns the statement behind a query error, or "". Values are not in
// it, only their placeholders, so it is safe for an internal log.
func FailedSQL(err error) string {
	var e *exec.Error
	if errors.As(err, &e) {
		return e.SQL
	}

	return ""
}

// sqlStater is implemented by driver errors that carry a SQLSTATE code.
type sqlStater interface {
	SQLState() string
}

// SQLState returns the database's error code for err, or "". Dialects translate
// their own codes to SQLSTATE, so one value means one thing on every database.
func SQLState(err error) string {
	var e sqlStater
	if errors.As(err, &e) {
		return e.SQLState()
	}

	return dialect.StateOf(err)
}

// IsUniqueViolation reports whether err is a unique constraint failure.
func IsUniqueViolation(err error) bool { return SQLState(err) == "23505" }

// IsForeignKeyViolation reports whether err is a foreign key failure.
func IsForeignKeyViolation(err error) bool { return SQLState(err) == "23503" }

// IsNotNullViolation reports whether err is a NOT NULL failure.
func IsNotNullViolation(err error) bool { return SQLState(err) == "23502" }

// IsCheckViolation reports whether err is a check constraint failure.
func IsCheckViolation(err error) bool { return SQLState(err) == "23514" }

// IsRetryable reports whether a transaction failed from a deadlock or a
// serialization conflict, and would likely work if run again.
func IsRetryable(err error) bool {
	state := SQLState(err)

	return state == "40001" || state == "40P01"
}

// ErrorKind says what an app can do with an error, apart from a framework. A
// handler turns the kind into a status, and a log decides whether the error
// deserves a line.
type ErrorKind int

const (
	// KindInternal is a bug, or an error KindOf does not place yet: answer 500
	// and log it. Everything not listed in KindOf lands here, so a new error
	// is a loud 500 until it is placed, not a quiet 400.
	KindInternal ErrorKind = iota
	// KindNotFound is ErrNotFound: the row is no longer there.
	KindNotFound
	// KindInvalid is the request's fault: a ValidationError, a cursor or paging
	// value the query cannot use, a data exception (class 22), or a NOT NULL or
	// CHECK failure.
	KindInvalid
	// KindConflict is a row changed under the caller, or a unique constraint.
	KindConflict
	// KindRetry is a deadlock, a serialization failure, or a lock timeout, which
	// would likely work if run again. Nothing was committed.
	KindRetry
	// KindUnavailable is the database and not the request: the server's own
	// deadline, SQLSTATE classes 08/53/57 (connection, resources, operator
	// intervention) and 53300/25006, or a connection failure that carries no
	// SQLSTATE (driver.ErrBadConn, sql.ErrConnDone, a net.Error such as a
	// refused or dropped dial). A handler answers 503 and may retry.
	KindUnavailable
	// KindCanceled is a request the client stopped waiting for.
	KindCanceled
)

// KindOf returns the kind of err. It reads the driver's code where there is
// one, and the sentinels ant returns itself. nil is KindInternal: there is no
// error to act on.
//
// Every foreign key violation (23503) is a conflict: whether the statement is
// a delete that removes a row still referred to or a write that names a row
// that is not there, the caller resolves it by changing the request. A
// deadline is the server's own limit (a timeout or context deadline), so it is
// KindUnavailable; KindCanceled is only a client that stopped waiting.
//
// A connection failure without a SQLSTATE (a refused or dropped connection,
// the database/sql bad-conn sentinels) is matched by type before the final
// internal fallback, so an outage is a 503 rather than a logged 500.
func KindOf(err error) ErrorKind {
	if err == nil {
		return KindInternal
	}

	if errors.Is(err, context.Canceled) {
		return KindCanceled
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return KindUnavailable
	}

	if state := SQLState(err); state != "" {
		return kindOfState(state)
	}

	// errors.Is and errors.As, so a wrapped sentinel counts.
	if errors.Is(err, ErrNotFound) {
		return KindNotFound
	}

	if errors.Is(err, ErrConcurrency) {
		return KindConflict
	}

	if errors.Is(err, ErrCursor) || errors.Is(err, ErrPaging) {
		return KindInvalid
	}

	var invalid *ValidationError
	if errors.As(err, &invalid) {
		return KindInvalid
	}

	// Connection failures that reach here carry no SQLSTATE. Match the
	// concrete connection shapes by type (structure, not error text); wrapped
	// errors are unwrapped by errors.Is/As.
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) {
		return KindUnavailable
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return KindUnavailable
	}

	return KindInternal
}

// kindOfState maps a SQLSTATE code to its kind.
func kindOfState(state string) ErrorKind {
	switch {
	case state == "23505", state == "23503":
		return KindConflict
	case state == "23502", state == "23514":
		return KindInvalid
	case state == "40001", state == "40P01", state == "55P03":
		return KindRetry
	case state == "53300", state == "25006":
		return KindUnavailable
	}

	// A third-party dialect may fill StateOf with a short or non-standard
	// code; only a code of at least two characters has a class prefix.
	if len(state) < 2 {
		return KindInternal
	}

	switch state[:2] {
	case "22":
		return KindInvalid
	case "08", "53", "57":
		// Class 08 is a connection failure; 53 is insufficient resources
		// (memory or connections); 57 is operator intervention (statement
		// timeout, shutdown, cannot connect). These are the database's state
		// rather than the request's, and may clear on retry or with time.
		return KindUnavailable
	}

	return KindInternal
}
