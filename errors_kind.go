package ant

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/internal/exec"
)

// FailedSQL returns the statement behind a query error, or "". Values are not in
// it, only their placeholders, so it is safe for an internal log.
func FailedSQL(err error) string {
	if e, ok := errors.AsType[*exec.Error](err); ok {
		return e.SQL
	}

	return ""
}

// SQLState returns the database's error code for err, or "". Dialects translate
// their own codes to SQLSTATE, so one value means one thing on every database.
//
// ant reads the errors of the drivers its docs name, and of others that are like
// them. To teach it another driver, give dialect.RegisterErrors a function.
func SQLState(err error) string { return dialect.StateOf(err) }

// IsUniqueViolation reports whether err is a unique constraint failure.
func IsUniqueViolation(err error) bool { return SQLState(err) == "23505" }

// IsForeignKeyViolation reports whether err is a foreign key failure.
func IsForeignKeyViolation(err error) bool { return SQLState(err) == "23503" }

// IsNotNullViolation reports whether err is a NOT NULL failure.
func IsNotNullViolation(err error) bool { return SQLState(err) == "23502" }

// IsCheckViolation reports whether err is a check constraint failure.
func IsCheckViolation(err error) bool { return SQLState(err) == "23514" }

// IsRetryable reports whether a transaction failed from a deadlock or a
// serialization conflict, and would likely work if run again. On PostgreSQL so does
// one with a statement that a connection prepared before a migration changed a
// column's type.
func IsRetryable(err error) bool {
	state := SQLState(err)

	return state == "40001" || state == "40P01" || exec.Stale(err)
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
	// value the query cannot use, an update with nothing to set, as an empty PATCH
	// makes, a data exception (class 22), or a NOT NULL or CHECK failure.
	KindInvalid
	// KindConflict is a row changed under the caller, or a unique constraint.
	KindConflict
	// KindRetry is a deadlock, a serialization failure, a lock timeout, or a
	// statement prepared before a migration changed a column's type, which would
	// likely work if run again. Nothing was committed.
	KindRetry
	// KindUnavailable is the database and not the request: the server's own
	// deadline, SQLSTATE classes 08/53/57 (connection, resources, operator
	// intervention) and 53300/25006, or a connection failure that carries no
	// SQLSTATE (driver.ErrBadConn, sql.ErrConnDone, a dial that was refused, a
	// connection that was dropped). A handler answers 503 and may retry the
	// request, though a write may have been made before the connection went.
	KindUnavailable
	// KindCanceled is a request the client stopped waiting for.
	KindCanceled
)

// String returns the kind's name, so a log line reads "kind=Invalid" and not
// "kind=2". The name is the constant name without the Kind prefix, as a gRPC
// status code prints. A number KindOf never returns keeps the number, so a
// value that arrives from outside this file stays visible as ErrorKind(7).
func (k ErrorKind) String() string {
	switch k {
	case KindInternal:
		return "Internal"
	case KindNotFound:
		return "NotFound"
	case KindInvalid:
		return "Invalid"
	case KindConflict:
		return "Conflict"
	case KindRetry:
		return "Retry"
	case KindUnavailable:
		return "Unavailable"
	case KindCanceled:
		return "Canceled"
	}

	return "ErrorKind(" + strconv.Itoa(int(k)) + ")"
}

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
//
// An error ant can't read, such as one of a driver it doesn't know, is
// KindInternal. dialect.RegisterErrors teaches it that driver.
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

	if exec.Stale(err) {
		return KindRetry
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

	if errors.Is(err, ErrCursor) || errors.Is(err, ErrPaging) || errors.Is(err, ErrNoAssignment) ||
		errors.Is(err, errs.ErrPlaceholder) {
		return KindInvalid
	}

	if _, ok := errors.AsType[*ValidationError](err); ok {
		return KindInvalid
	}

	if connectionFailed(err) {
		return KindUnavailable
	}

	return KindInternal
}

// connectionFailed reports a connection that could not be made or was lost, of
// those that carry no SQLSTATE. It goes by the concrete types of package net, which
// every driver's failure to connect wraps. The interface net.Error would not do:
// anything with Timeout and Temporary methods is one, which some drivers' errors
// have for a duplicate key too, as a file that isn't there and an address that
// doesn't parse do.
func connectionFailed(err error) bool {
	for _, lost := range []error{
		driver.ErrBadConn,
		sql.ErrConnDone,
		net.ErrClosed,
		os.ErrDeadlineExceeded,
	} {
		if errors.Is(err, lost) {
			return true
		}
	}

	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}

	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return true
	}

	// A server that goes away while a statement runs ends the stream. Only a
	// statement's error says that: elsewhere the same error is a request with half
	// a body.
	failed, ok := errors.AsType[*exec.Error](err)

	return ok && (errors.Is(failed.Err, io.EOF) || errors.Is(failed.Err, io.ErrUnexpectedEOF))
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

// SafeErrorText describes err for logs and traces without data the database
// may quote in its own message. Driver errors for a duplicate key, a value too
// long or a conversion failure embed the offending bound value, so copying
// err.Error() into a log line or a span can leak a .Sensitive() column even
// when the statement arguments are hidden (#424). The classified SQLSTATE and
// error kind carry what an operator needs to act on; the statement itself is
// logged separately with placeholders. Callers that explicitly opt into values
// (LogValues, or the otel equivalent) may use err.Error() instead.
func SafeErrorText(err error) string {
	if err == nil {
		return ""
	}

	if state := safeSQLState(SQLState(err)); state != "" {
		return fmt.Sprintf("database error: SQLSTATE %s (%s)", state, kindLabel(KindOf(err)))
	}

	return "database error (" + kindLabel(KindOf(err)) + ")"
}

// safeSQLState accepts only the shape of a SQLSTATE code (2-5 uppercase
// letters and digits). SQLSTATE is a fixed code, never free text; validating
// it keeps a third-party driver's SQLState() method from injecting a message or
// line breaks into a log record through the one dynamic fragment SafeErrorText
// prints. An invalid value is dropped rather than rendered.
func safeSQLState(state string) string {
	if len(state) < 2 || len(state) > 5 {
		return ""
	}

	for _, r := range state {
		isDigit := r >= '0' && r <= '9'

		isUpper := r >= 'A' && r <= 'Z'
		if !isDigit && !isUpper {
			return ""
		}
	}

	return state
}

// kindLabel is the stable, value-free name SafeErrorText uses for a kind. It
// stays separate from any String method so the rendered text is not tied to a
// formatter change.
func kindLabel(k ErrorKind) string {
	switch k {
	case KindNotFound:
		return "not found"
	case KindInvalid:
		return "invalid"
	case KindConflict:
		return "conflict"
	case KindRetry:
		return "retryable"
	case KindUnavailable:
		return "unavailable"
	case KindCanceled:
		return "canceled"
	default:
		return "internal"
	}
}

// ConstraintName returns the name of the constraint or unique index a write
// broke: a unique, foreign key or check violation. A handler answers "email
// already taken" by comparing it with the name the model gave the constraint,
// such as users_email_key, instead of reading the driver's error. It is "" if
// err is no violation, or the database does not name it: SQLite names no
// unique or foreign key constraint, and ConstraintColumns gives a unique one's
// columns there; a unique index on an expression is named. MySQL, MariaDB and
// SQL Server give the name only in the message's English text, so on a server
// whose messages are in another language it is "".
//
// The name is a schema detail, not a message for the client. Unlike the
// driver's message, it never holds the row's values.
func ConstraintName(err error) string {
	v, _ := dialect.ViolationOf(err)

	return v.Name
}

// ConstraintColumns returns the columns of a violated constraint where the
// database lists them: the column a NOT NULL failure names on every database,
// and the columns of a unique or primary key on SQLite, which gives no name.
// It is nil otherwise.
func ConstraintColumns(err error) []string {
	v, _ := dialect.ViolationOf(err)

	return v.Columns
}
