package otel

import (
	"path/filepath"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	_ "modernc.org/sqlite"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/sqlite"
)

type rowsDB struct {
	ant.Context
}

// A SELECT's span carries the rows it returned; a write's span carries no count,
// because OpenTelemetry has no attribute for affected rows.
func TestReturnedRows(t *testing.T) {
	ctx := t.Context()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	db, err := ant.Open[rowsDB](
		ctx,
		sqlite.Dialect,
		"file:"+filepath.ToSlash(
			filepath.Join(t.TempDir(), "ant.db"),
		)+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
		ant.WithInterceptor(New(provider.Tracer("test"), WithDialect(sqlite.Dialect))),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	if _, err := ant.Raw[any](db, "CREATE TABLE t (x INTEGER)").Exec(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := ant.Raw[any](db, "INSERT INTO t VALUES (1), (2), (3)").Exec(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := ant.Raw[int](db, "SELECT x FROM t").All(ctx); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"CREATE TABLE t (x INTEGER)":         "",
		"INSERT INTO t VALUES (1), (2), (3)": "",
		"SELECT x FROM t":                    "3",
	}

	spans := recorder.Ended()
	if len(spans) != len(want) {
		t.Fatalf("ended spans: %d", len(spans))
	}

	for _, s := range spans {
		got := returnedRows(s)
		text := attributes(s)["db.query.text"]

		if got != want[text] {
			t.Errorf("%s: db.response.returned_rows = %q, want %q", text, got, want[text])
		}
	}
}

func returnedRows(s sdktrace.ReadOnlySpan) string {
	for _, a := range s.Attributes() {
		if a.Key == "db.response.returned_rows" {
			return a.Value.Emit()
		}
	}

	return ""
}
