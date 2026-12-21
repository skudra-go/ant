package otel

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/sqlite"
)

// threeRows is a database/sql driver where every statement affects or returns
// three rows.
type threeRows struct{}

func (threeRows) Open(string) (driver.Conn, error) { return threeRowsConn{}, nil }

type threeRowsConn struct{}

func (threeRowsConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }

func (threeRowsConn) Close() error { return nil }

func (threeRowsConn) Begin() (driver.Tx, error) { return nil, driver.ErrSkip }

func (threeRowsConn) ExecContext(
	context.Context,
	string,
	[]driver.NamedValue,
) (driver.Result, error) {
	return driver.RowsAffected(3), nil
}

func (threeRowsConn) QueryContext(
	context.Context,
	string,
	[]driver.NamedValue,
) (driver.Rows, error) {
	return &threeRowsRows{}, nil
}

type threeRowsRows struct{ read int }

func (*threeRowsRows) Columns() []string { return []string{"x"} }

func (*threeRowsRows) Close() error { return nil }

func (r *threeRowsRows) Next(dest []driver.Value) error {
	if r.read == 3 {
		return io.EOF
	}

	r.read++
	dest[0] = int64(r.read)

	return nil
}

func init() { sql.Register("otel-three-rows", threeRows{}) }

// Only a SELECT's span carries db.response.returned_rows.
func TestReturnedRows(t *testing.T) {
	ctx := t.Context()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	pool, err := sql.Open("otel-three-rows", "")
	if err != nil {
		t.Fatal(err)
	}

	db, err := ant.Wrap[rowsDB](
		sqlite.Dialect,
		pool,
		ant.WithInterceptor(New(provider.Tracer("test"), WithDialect(sqlite.Dialect))),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	if _, err := ant.Raw[any](db, "UPDATE t SET x = 1").Exec(ctx); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"UPDATE t SET x = 1":                          "",
		"SELECT x FROM t":                             "3",
		"INSERT INTO t VALUES (1) RETURNING x":        "",
		"/* a /* b */ SELECT x */ UPDATE t SET x = 1": "",
	}

	for _, query := range []string{
		"SELECT x FROM t",
		"INSERT INTO t VALUES (1) RETURNING x",
		"/* a /* b */ SELECT x */ UPDATE t SET x = 1",
	} {
		if _, err := ant.Raw[int](db, query).All(ctx); err != nil {
			t.Fatal(err)
		}
	}

	seen := map[string]int{}

	for _, s := range recorder.Ended() {
		text := attributes(s)["db.query.text"]
		seen[text]++

		if got := returnedRows(s); got != want[text] {
			t.Errorf("%s: db.response.returned_rows = %q, want %q", text, got, want[text])
		}
	}

	for text := range want {
		if seen[text] != 1 {
			t.Errorf("%s: %d spans, want 1", text, seen[text])
		}
	}
}

type rowsDB struct {
	ant.Context
}

func returnedRows(s sdktrace.ReadOnlySpan) string {
	for _, a := range s.Attributes() {
		if a.Key == "db.response.returned_rows" {
			return a.Value.Emit()
		}
	}

	return ""
}
