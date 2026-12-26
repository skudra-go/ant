package otel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/skudra-go/ant"
)

const sentinel = "patient-secret@example.com"

// span runs statement through a Tracer made with options and returns the span
// it ended.
func span(
	t *testing.T,
	statement *ant.Statement,
	outcome ant.Outcome,
	options ...Option,
) sdktrace.ReadOnlySpan {
	t.Helper()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	tracer := New(provider.Tracer("test"), options...)

	ctx, err := tracer.Before(context.Background(), statement)
	if err != nil {
		t.Fatal(err)
	}

	tracer.After(ctx, statement, outcome)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans: %d", len(spans))
	}

	return spans[0]
}

func attributes(s sdktrace.ReadOnlySpan) map[string]string {
	got := map[string]string{}

	for _, a := range s.Attributes() {
		got[string(a.Key)] = a.Value.String()
	}

	return got
}

// A span groups by table, operation and database, in OpenTelemetry's names
// (#433).
func TestAttributes(t *testing.T) {
	statement := &ant.Statement{SQL: "SELECT * FROM users WHERE id = @p1", Table: "users"}
	got := attributes(span(
		t,
		statement,
		ant.Outcome{},
		WithDialect(named("sqlserver")),
		WithNamespace("shop"),
	))

	want := map[string]string{
		"db.system":          "mssql",
		"db.system.name":     "microsoft.sql_server",
		"db.namespace":       "shop",
		"db.collection.name": "users",
		"db.operation.name":  "SELECT",
		"db.query.text":      "SELECT * FROM users WHERE id = @p1",
	}

	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q", key, got[key], value)
		}
	}
}

// A statement with no table, such as raw SQL, and a tracer with no namespace,
// leave those attributes out rather than send them empty.
func TestAttributesLeaveOutWhatIsUnknown(t *testing.T) {
	got := attributes(span(t, &ant.Statement{SQL: "SELECT 1"}, ant.Outcome{}))

	for _, key := range []string{"db.collection.name", "db.namespace"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s is set: %q", key, got[key])
		}
	}

	if got["db.system.name"] != "postgresql" {
		t.Errorf("db.system.name = %q, want postgresql", got["db.system.name"])
	}
}

// No bound value, and no value a driver quotes in its error, reaches the span.
func TestSpanKeepsValuesOut(t *testing.T) {
	statement := &ant.Statement{
		SQL:   "INSERT INTO users (email) VALUES ($1)",
		Args:  []any{sentinel},
		Table: "users",
	}

	failure := &statefulDriverError{
		message: `duplicate key value violates unique constraint "users_email_key": Key (email)=(` + sentinel + `) already exists`,
		state:   "23505",
	}
	got := span(t, statement, ant.Outcome{Err: failure}, WithNamespace("shop"))

	if strings.Contains(got.Name(), sentinel) ||
		strings.Contains(got.Status().Description, sentinel) {
		t.Errorf("name or status leaks a value: %q %q", got.Name(), got.Status().Description)
	}

	for key, value := range attributes(got) {
		if strings.Contains(value, sentinel) {
			t.Errorf("attribute %s leaks a value: %q", key, value)
		}
	}

	for _, event := range got.Events() {
		for _, a := range event.Attributes {
			if strings.Contains(a.Value.String(), sentinel) {
				t.Errorf(
					"event %s attribute %s leaks a value: %q",
					event.Name,
					a.Key,
					a.Value.String(),
				)
			}
		}
	}
}

// A failed span has the error.type and db.response.status_code its metrics
// have, the kind's name and the database's own code, with or without
// WithErrorValues, and a span that succeeded has neither (#749).
func TestFailedSpanNamesTheErrorKindAndCode(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}

	cases := []struct {
		name     string
		err      error
		options  []Option
		wantType string
		wantCode string
	}{
		{"succeeded", nil, nil, "", ""},
		{
			"conflict",
			&statefulDriverError{message: "duplicate key " + sentinel, state: "23505"},
			nil,
			"Conflict",
			"23505",
		},
		{
			"conflict with error values",
			&statefulDriverError{message: "duplicate key " + sentinel, state: "23505"},
			[]Option{WithErrorValues()},
			"Conflict",
			"23505",
		},
		{"not reached", stateError{"08006"}, nil, "Unavailable", "08006"},
		{"not reached without a code", refused, nil, "Unavailable", ""},
		{
			"canceled",
			fmt.Errorf("%w: %w", context.Canceled, stateError{"57014"}),
			nil,
			"Canceled",
			"57014",
		},
		{"canceled without a code", context.Canceled, nil, "Canceled", ""},
		{"SQL Server's number", numberError{}, []Option{WithSystem("mssql")}, "Internal", "2627"},
		{"a driver whose code is text", stateError{sentinel}, nil, "Internal", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := attributes(span(
				t,
				&ant.Statement{SQL: "INSERT INTO users (email) VALUES ($1)", Table: "users"},
				ant.Outcome{Err: c.err},
				c.options...,
			))

			for key, want := range map[string]string{
				"error.type":              c.wantType,
				"db.response.status_code": c.wantCode,
			} {
				value, ok := got[key]
				if want == "" && ok {
					t.Errorf("%s is set: %q", key, value)
				}

				if want != "" && value != want {
					t.Errorf("%s = %q, want %q", key, value, want)
				}
			}
		})
	}
}

// WithSystem("mssql"), the legacy name, still gives the stable
// microsoft.sql_server in db.system.name.
func TestWithSystemMapsTheLegacySQLServerName(t *testing.T) {
	got := attributes(span(t, &ant.Statement{SQL: "SELECT 1"}, ant.Outcome{}, WithSystem("mssql")))

	if got["db.system"] != "mssql" || got["db.system.name"] != "microsoft.sql_server" {
		t.Errorf("db.system = %q, db.system.name = %q", got["db.system"], got["db.system.name"])
	}
}

// EXPLAIN and TRUNCATE, which ant writes, name their operation.
func TestExplainAndTruncateNameTheirOperation(t *testing.T) {
	for sql, want := range map[string]string{
		"EXPLAIN SELECT * FROM users":            "EXPLAIN",
		"EXPLAIN QUERY PLAN SELECT * FROM users": "EXPLAIN",
		`TRUNCATE TABLE "users"`:                 "TRUNCATE",
	} {
		got := attributes(span(t, &ant.Statement{SQL: sql, Table: "users"}, ant.Outcome{}))

		if got["db.operation.name"] != want {
			t.Errorf("%s: db.operation.name = %q, want %q", sql, got["db.operation.name"], want)
		}
	}
}
