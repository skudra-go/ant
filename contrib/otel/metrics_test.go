package otel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/sqlite"
)

// meter returns a meter and a function that collects what it measured, by the
// metric's name.
func meter(t *testing.T) (metric.Meter, func() map[string]metricdata.Metrics) {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	return provider.Meter("test"), func() map[string]metricdata.Metrics {
		t.Helper()

		var collected metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &collected); err != nil {
			t.Fatal(err)
		}

		found := map[string]metricdata.Metrics{}

		for _, scope := range collected.ScopeMetrics {
			for _, m := range scope.Metrics {
				found[m.Name] = m
			}
		}

		return found
	}
}

// labels writes a set as name=value pairs, in the set's own sorted order.
func labels(set attribute.Set) string {
	parts := make([]string, 0, set.Len())

	for _, a := range set.ToSlice() {
		parts = append(parts, string(a.Key)+"="+a.Value.String())
	}

	return strings.Join(parts, " ")
}

// durations returns the points of db.client.operation.duration.
func durations(
	t *testing.T,
	collected map[string]metricdata.Metrics,
) map[string]metricdata.HistogramDataPoint[float64] {
	t.Helper()

	histogram, ok := collected["db.client.operation.duration"].Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("no db.client.operation.duration histogram in %v", collected)
	}

	points := map[string]metricdata.HistogramDataPoint[float64]{}

	for _, p := range histogram.DataPoints {
		points[labels(p.Attributes)] = p
	}

	return points
}

// stateError is an error of a PostgreSQL driver, which carries its SQLSTATE.
type stateError struct{ state string }

func (e stateError) Error() string { return "duplicate key " + sentinel }

func (e stateError) SQLState() string { return e.state }

// numberError is an error of the SQL Server driver, which carries its number.
type numberError struct{}

func (numberError) Error() string { return "duplicate key " + sentinel }

func (numberError) SQLErrorNumber() int32 { return 2627 }

// A statement's duration is grouped by operation, table, database and error,
// under OpenTelemetry's names, and never by its SQL or a value (#526).
func TestDurationAttributes(t *testing.T) {
	users := &ant.Statement{
		SQL:   "SELECT * FROM users WHERE email = $1",
		Args:  []any{sentinel},
		Table: "users",
	}

	failed := func(err error) ant.Outcome { return ant.Outcome{Err: err} }

	cases := []struct {
		name      string
		statement *ant.Statement
		outcome   ant.Outcome
		options   []Option
		want      string
	}{
		{
			"a table",
			users,
			ant.Outcome{},
			nil,
			"db.collection.name=users db.operation.name=SELECT db.system.name=postgresql",
		},
		{
			"every option",
			users,
			ant.Outcome{},
			[]Option{WithDialect(named("sqlserver")), WithNamespace("shop"), WithErrorValues()},
			"db.collection.name=users db.namespace=shop db.operation.name=SELECT " +
				"db.system.name=microsoft.sql_server",
		},
		{
			"several tables",
			&ant.Statement{SQL: "SELECT 1 FROM a JOIN b ON true"},
			ant.Outcome{},
			nil,
			"db.operation.name=SELECT db.system.name=postgresql",
		},
		{
			"a statement ant cannot name",
			&ant.Statement{SQL: "VACUUM"},
			ant.Outcome{},
			nil,
			"db.system.name=postgresql",
		},
		{
			"a transaction control",
			&ant.Statement{SQL: "COMMIT"},
			ant.Outcome{},
			nil,
			"db.operation.name=COMMIT db.system.name=postgresql",
		},
		{
			"PostgreSQL's code",
			users,
			failed(fmt.Errorf("wrapped: %w", stateError{"23505"})),
			[]Option{WithErrorValues()},
			"db.collection.name=users db.operation.name=SELECT db.response.status_code=23505 " +
				"db.system.name=postgresql error.type=Conflict",
		},
		{
			"SQL Server's number",
			users,
			failed(numberError{}),
			[]Option{WithSystem("mssql")},
			"db.collection.name=users db.operation.name=SELECT db.response.status_code=2627 " +
				"db.system.name=microsoft.sql_server error.type=Internal",
		},
		{
			"a driver whose code is text",
			users,
			failed(stateError{sentinel}),
			nil,
			"db.collection.name=users db.operation.name=SELECT db.system.name=postgresql " +
				"error.type=Internal",
		},
		{
			"no code",
			users,
			failed(context.DeadlineExceeded),
			nil,
			"db.collection.name=users db.operation.name=SELECT db.system.name=postgresql " +
				"error.type=Unavailable",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			meter, collect := meter(t)

			m, err := NewMetrics(meter, c.options...)
			if err != nil {
				t.Fatal(err)
			}

			ctx, err := m.Before(t.Context(), c.statement)
			if err != nil {
				t.Fatal(err)
			}

			m.After(ctx, c.statement, c.outcome)

			points := durations(t, collect())
			if len(points) != 1 || points[c.want].Count != 1 {
				t.Fatalf("got %v, want one point with\n%s", points, c.want)
			}
		})
	}
}

// The histogram has the unit and the bounds OpenTelemetry's conventions ask for,
// and holds seconds.
func TestDurationHistogram(t *testing.T) {
	meter, collect := meter(t)

	m, err := NewMetrics(meter)
	if err != nil {
		t.Fatal(err)
	}

	statement := &ant.Statement{SQL: "DELETE FROM users", Table: "users"}

	for _, d := range []time.Duration{2 * time.Millisecond, 30 * time.Second} {
		m.After(t.Context(), statement, ant.Outcome{Duration: d})
	}

	collected := collect()
	if unit := collected["db.client.operation.duration"].Unit; unit != "s" {
		t.Errorf("unit = %q, want s", unit)
	}

	for _, p := range durations(t, collected) {
		want := []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5, 10}
		if !slices.Equal(p.Bounds, want) {
			t.Errorf("bounds = %v, want %v", p.Bounds, want)
		}

		if p.Count != 2 || p.Sum != 30.002 || p.BucketCounts[1] != 1 || p.BucketCounts[9] != 1 {
			t.Errorf("count %d, sum %v, buckets %v", p.Count, p.Sum, p.BucketCounts)
		}
	}
}

type thing struct {
	ID int64
}

type thingsDB struct {
	ant.Context

	Things ant.Table[thing]
}

// Metrics count what a context runs, a canceled statement included, and each
// sample can link to its span whichever interceptor comes first.
func TestMetricsOfAContext(t *testing.T) {
	for _, first := range []string{"tracer", "metrics"} {
		t.Run(first+" first", func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			tracer := New(provider.Tracer("test"), WithDialect(sqlite.Dialect))
			meter, collect := meter(t)

			m, err := NewMetrics(meter, WithDialect(sqlite.Dialect))
			if err != nil {
				t.Fatal(err)
			}

			pool, err := sql.Open("otel-three-rows", "")
			if err != nil {
				t.Fatal(err)
			}

			options := []ant.Option{ant.WithInterceptor(tracer), ant.WithInterceptor(m)}

			if first == "metrics" {
				slices.Reverse(options)
			}

			db, err := ant.Wrap[thingsDB](sqlite.Dialect, pool, options...)
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = db.Close() })

			if _, err := db.Things.All(t.Context()); err != nil {
				t.Fatal(err)
			}

			canceled, cancel := context.WithCancel(t.Context())
			cancel()

			if _, err := db.Things.All(canceled); !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}

			points := durations(t, collect())
			answered := "db.collection.name=things db.operation.name=SELECT db.system.name=sqlite"

			if len(points) != 2 || points[answered].Count != 1 ||
				points[answered+" error.type=Canceled"].Count != 1 {
				t.Fatalf("points: %v", points)
			}

			span := recorder.Ended()[0].SpanContext().SpanID()
			exemplars := points[answered].Exemplars

			if len(exemplars) != 1 || string(exemplars[0].SpanID) != string(span[:]) {
				t.Fatalf("exemplars %v, want one of span %s", exemplars, span)
			}
		})
	}
}

// sums returns the points of a counter or an up-down counter as text.
func sums(t *testing.T, m metricdata.Metrics) map[string]string {
	t.Helper()

	points := map[string]string{}

	switch data := m.Data.(type) {
	case metricdata.Sum[int64]:
		for _, p := range data.DataPoints {
			points[labels(p.Attributes)] = fmt.Sprint(p.Value)
		}
	case metricdata.Sum[float64]:
		for _, p := range data.DataPoints {
			points[labels(p.Attributes)] = fmt.Sprint(p.Value > 0)
		}
	case nil:
	default:
		t.Fatalf("%s is a %T", m.Name, data)
	}

	return points
}

// ObservePool reports the pool's connections and waits, each pool under its own
// name, until it is unregistered (#526).
func TestObservePool(t *testing.T) {
	open := func() *sql.DB {
		pool, err := sql.Open("otel-three-rows", "")
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = pool.Close() })

		return pool
	}

	meter, collect := meter(t)

	// The primary has one connection, which is taken, so the next caller waits.
	primary, replica := open(), open()
	primary.SetMaxOpenConns(1)

	held, err := primary.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()

	if _, err := primary.Conn(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want a caller that waited", err)
	}

	// The replica has no maximum, and one idle connection.
	if err := replica.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}

	registration, err := ObservePool(meter, primary, "primary")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := ObservePool(meter, replica, "replica"); err != nil {
		t.Fatal(err)
	}

	const name = "db.client.connection.pool.name="

	want := map[string]map[string]string{
		"db.client.connection.count": {
			name + "primary db.client.connection.state=used": "1",
			name + "primary db.client.connection.state=idle": "0",
			name + "replica db.client.connection.state=used": "0",
			name + "replica db.client.connection.state=idle": "1",
		},
		"db.client.connection.limit": {name + "primary": "1"},
		"ant.pool.waits":             {name + "primary": "1", name + "replica": "0"},
		"ant.pool.wait_time":         {name + "primary": "true", name + "replica": "false"},
	}

	units := map[string]string{
		"db.client.connection.count": "{connection}",
		"db.client.connection.limit": "{connection}",
		"ant.pool.waits":             "{wait}",
		"ant.pool.wait_time":         "s",
	}

	collected := collect()

	for metric, points := range want {
		if got := sums(t, collected[metric]); fmt.Sprint(got) != fmt.Sprint(points) {
			t.Errorf("%s = %v, want %v", metric, got, points)
		}

		if got := collected[metric].Unit; got != units[metric] {
			t.Errorf("%s has the unit %q, want %q", metric, got, units[metric])
		}
	}

	if len(collected) != len(want) {
		t.Errorf("metrics: %v", collected)
	}

	if err := held.Close(); err != nil {
		t.Fatal(err)
	}

	used := sums(t, collect()["db.client.connection.count"])
	if used[name+"primary db.client.connection.state=used"] != "0" {
		t.Errorf("after the connection came back: %v", used)
	}

	if err := registration.Unregister(); err != nil {
		t.Fatal(err)
	}

	if left := sums(t, collect()["ant.pool.waits"]); len(left) != 1 || left[name+"replica"] != "0" {
		t.Errorf("after Unregister: %v", left)
	}
}

// A context that is not open has no pool, and pools without names would be
// added up as one.
func TestObservePoolNeedsAPoolAndAName(t *testing.T) {
	meter, _ := meter(t)

	if _, err := ObservePool(meter, (&ant.Context{}).DB(), "primary"); err == nil {
		t.Error("a nil pool was accepted")
	}

	pool, err := sql.Open("otel-three-rows", "")
	if err != nil {
		t.Fatal(err)
	}

	defer pool.Close()

	if _, err := ObservePool(meter, pool, ""); err == nil {
		t.Error("a pool without a name was accepted")
	}
}
