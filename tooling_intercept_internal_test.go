package ant

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
)

// Driver messages quote the bound value, so the raw error text is a leak path
// even when the statement args themselves are hidden (#424).
func leakyDriverErrors() map[string]string {
	return map[string]string{
		"mysql duplicate key":   "Error 1062 (23000): Duplicate entry 'ana@example.com' for key 'customers.email'",
		"mariadb duplicate key": "Error 1062 (23000): Duplicate entry 'ana@example.com' for key `customers`.`email`",
		"sqlserver duplicate key": "mssql: Error 2627: Violation of UNIQUE KEY constraint 'UQ_customers_email'. " +
			"Cannot insert duplicate key in object 'dbo.customers'. The duplicate key value is (ana@example.com).",
	}
}

func newTestLogging(t *testing.T, options ...LogOption) (*logging, *bytes.Buffer) {
	t.Helper()

	var out bytes.Buffer

	l := &logging{logger: slog.New(slog.NewTextHandler(&out, nil))}

	for _, option := range options {
		option(l)
	}

	return l, &out
}

func TestLoggingHidesDriverErrorValuesByDefault(t *testing.T) {
	for name, message := range leakyDriverErrors() {
		t.Run(name, func(t *testing.T) {
			l, out := newTestLogging(t)

			l.After(
				t.Context(),
				&Statement{
					SQL:  "INSERT INTO customers (email) VALUES (?)",
					Args: []any{"ana@example.com"},
				},
				Outcome{
					Err: &driverError{message: message, state: "23505"},
				},
			)

			text := out.String()
			require.Contains(t, text, "level=ERROR")

			require.NotContains(
				t,
				text,
				"ana@example.com",
				"the bound value must not travel through the driver error text",
			)

			require.Contains(t, text, "23505", "the value-free SQLSTATE stays available")
		})
	}
}

func TestLoggingLogValuesKeepsFullDriverError(t *testing.T) {
	l, out := newTestLogging(t, LogValues())

	// The bound arg is deliberately a different value from the one quoted by the
	// driver message, so the assertion can only be satisfied by the error
	// channel: deleting the raw-error branch must turn this test red even though
	// LogValues still logs the argument values.
	l.After(
		t.Context(),
		&Statement{
			SQL:  "INSERT INTO customers (email) VALUES (?)",
			Args: []any{"bound-placeholder"},
		},
		Outcome{
			Err: &driverError{message: leakyDriverErrors()["mysql duplicate key"], state: "23505"},
		},
	)

	require.Contains(
		t,
		out.String(),
		"Duplicate entry 'ana@example.com'",
		"LogValues explicitly opts into the full driver error text",
	)
}

// driverError is a minimal driver-style error carrying a normalized SQLSTATE.
type driverError struct {
	message string
	state   string
}

func (e *driverError) Error() string { return e.message }
func (e *driverError) SQLState() string {
	if e.state == "" {
		return ""
	}

	return e.state
}

var _ sqlStater = (*driverError)(nil)

func TestSafeErrorTextNeverContainsDriverValues(t *testing.T) {
	for name, message := range leakyDriverErrors() {
		t.Run(name, func(t *testing.T) {
			safe := SafeErrorText(&driverError{message: message, state: "23505"})
			require.NotContains(t, safe, "ana@example.com")
			require.Contains(t, safe, "23505")
		})
	}

	// An error with no SQLSTATE still must not copy the raw message.
	raw := "dial tcp 10.0.0.1:3306: connect: connection refused"
	require.Equal(t, "database error (internal)", SafeErrorText(&driverError{message: raw}))
	require.Equal(t, "", SafeErrorText(nil))
}

func TestSafeErrorTextValidatesSQLStateShape(t *testing.T) {
	// A third-party driver's SQLState() must not be able to inject free text or
	// line breaks through the one dynamic fragment SafeErrorText prints.
	injected := &driverError{
		message: "whatever",
		state:   "23505\nlevel=INFO msg=\"injected\"",
	}
	safe := SafeErrorText(injected)
	require.NotContains(t, safe, "injected")
	require.NotContains(t, safe, "\n")
	require.Equal(t, "database error (internal)", safe)

	// SQLSTATE is uppercase; a lowercase-letter code is not rendered.
	require.Equal(
		t,
		"database error (internal)",
		SafeErrorText(&driverError{message: "x", state: "42p01"}),
	)

	// Well-formed codes still render.
	require.Contains(t, SafeErrorText(&driverError{message: "x", state: "42P01"}), "42P01")
}
