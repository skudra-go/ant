// Package metrics counts statements, with no dependencies, and writes them in
// Prometheus text format, which most monitoring systems read:
//
//	m := metrics.New()
//	db, err := ant.Open[AppDB](ctx, postgres.Dialect, dsn, ant.WithInterceptor(m))
//	http.Handle("/metrics", m)
//
// NewWith takes options: ByTable adds a table label, and WithPool the
// connection pool's statistics.
//
// For OpenTelemetry, read Snapshot from a callback gauge, or see the tracing
// interceptor in the guide.
package metrics

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/exec"
)

// buckets are the histogram's upper bounds, in seconds.
var buckets = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5}

// Metrics is an ant.Interceptor that counts statements by kind, and by table
// with ByTable.
type Metrics struct {
	mu      sync.Mutex
	counts  map[seriesKey]*series
	byTable bool
	pool    *sql.DB
}

// seriesKey names a series: a kind of statement, and its table with ByTable.
type seriesKey struct {
	kind  string
	table string
}

type series struct {
	total   uint64
	errors  uint64
	seconds float64
	bucket  []uint64
}

// Option configures Metrics.
type Option func(*Metrics)

// ByTable splits each kind of statement by the table ant built it for
// (ant.Statement.Table), in a table label. The number of series grows with the
// number of models; raw SQL and transaction controls have no table and keep
// only the kind.
func ByTable() Option { return func(m *Metrics) { m.byTable = true } }

// WithPool also writes pool's statistics from sql.DB.Stats: open, in use, idle
// and maximum connections, and how often and how long callers waited for one.
//
//	m := metrics.NewWith(metrics.WithPool(db.DB()))
func WithPool(pool *sql.DB) Option { return func(m *Metrics) { m.pool = pool } }

// New returns empty metrics.
func New() *Metrics { return NewWith() }

// NewWith returns empty metrics configured by options.
//
//	m := metrics.NewWith(metrics.ByTable(), metrics.WithPool(db.DB()))
func NewWith(options ...Option) *Metrics {
	m := &Metrics{counts: map[seriesKey]*series{}}

	for _, o := range options {
		o(m)
	}

	return m
}

// Before implements ant.Interceptor.
func (m *Metrics) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, nil
}

// kind returns the statement's operation in upper case, which keeps the
// number of series small.
func kind(text string) string { return strings.ToUpper(Operation(text)) }

// Operation returns the lowercase operation a statement performs: select,
// insert, update, delete, merge, begin, commit, explain, truncate, savepoint,
// rollback, release or save. It reads the statement's first word, after any
// whitespace, comments and opening parentheses. A WITH statement is named
// after the statement its common table expressions feed.
//
// Any other statement, and any statement Operation cannot read with certainty,
// is reported as query. The result therefore has a small, fixed set of values,
// which suits metric labels and span names.
func Operation(text string) string { return exec.Operation(text) }

// After implements ant.Interceptor.
func (m *Metrics) After(_ context.Context, s *ant.Statement, o ant.Outcome) {
	key := seriesKey{kind: kind(s.SQL)}

	if m.byTable {
		key.table = s.Table
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	c := m.counts[key]
	if c == nil {
		c = &series{bucket: make([]uint64, len(buckets))}
		m.counts[key] = c
	}

	c.total++

	if o.Err != nil {
		c.errors++
	}

	seconds := o.Duration.Seconds()
	c.seconds += seconds

	for i, bound := range buckets {
		if seconds <= bound {
			c.bucket[i]++
		}
	}
}

// Sample is one kind of statement's totals, on one table with ByTable.
type Sample struct {
	Kind     string        `json:"kind"`
	Table    string        `json:"table,omitempty"`
	Count    uint64        `json:"count"`
	Errors   uint64        `json:"errors"`
	Duration time.Duration `json:"duration"`
}

// Snapshot returns the current totals.
func (m *Metrics) Snapshot() []Sample {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]Sample, 0, len(m.counts))

	for key, c := range m.counts {
		out = append(
			out,
			Sample{
				key.kind,
				key.table,
				c.total,
				c.errors,
				time.Duration(c.seconds * float64(time.Second)),
			},
		)
	}

	return out
}

// WritePrometheus writes the metrics in Prometheus text format.
func (m *Metrics) WritePrometheus(w io.Writer) {
	m.mu.Lock()
	defer m.mu.Unlock()

	fmt.Fprintln(w, "# TYPE ant_statements_total counter")

	for key, c := range m.counts {
		fmt.Fprintf(w, "ant_statements_total{%s} %d\n", key.labels(), c.total)
	}

	fmt.Fprintln(w, "# TYPE ant_statement_errors_total counter")

	for key, c := range m.counts {
		fmt.Fprintf(w, "ant_statement_errors_total{%s} %d\n", key.labels(), c.errors)
	}

	fmt.Fprintln(w, "# TYPE ant_statement_seconds histogram")

	for key, c := range m.counts {
		labels := key.labels()

		for i, bound := range buckets {
			fmt.Fprintf(
				w,
				"ant_statement_seconds_bucket{%s,le=\"%g\"} %d\n",
				labels,
				bound,
				c.bucket[i],
			)
		}

		fmt.Fprintf(w, "ant_statement_seconds_bucket{%s,le=\"+Inf\"} %d\n", labels, c.total)
		fmt.Fprintf(w, "ant_statement_seconds_sum{%s} %g\n", labels, c.seconds)
		fmt.Fprintf(w, "ant_statement_seconds_count{%s} %d\n", labels, c.total)
	}

	if m.pool != nil {
		writePool(w, m.pool.Stats())
	}
}

// labels returns the series' Prometheus labels, without the braces.
func (k seriesKey) labels() string {
	if k.table == "" {
		return `kind="` + labelEscaper.Replace(k.kind) + `"`
	}

	return `kind="` + labelEscaper.Replace(
		k.kind,
	) + `",table="` + labelEscaper.Replace(
		k.table,
	) + `"`
}

// labelEscaper escapes a label value as Prometheus' text format reads it: a
// backslash, a double quote and a newline, and nothing else.
var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// writePool writes a pool's statistics.
func writePool(w io.Writer, stats sql.DBStats) {
	gauges := []struct {
		name  string
		value int
	}{
		{"ant_pool_open_connections", stats.OpenConnections},
		{"ant_pool_in_use_connections", stats.InUse},
		{"ant_pool_idle_connections", stats.Idle},
		{"ant_pool_max_open_connections", stats.MaxOpenConnections},
	}

	for _, g := range gauges {
		fmt.Fprintf(w, "# TYPE %s gauge\n%s %d\n", g.name, g.name, g.value)
	}

	fmt.Fprintf(w, "# TYPE ant_pool_wait_total counter\nant_pool_wait_total %d\n", stats.WaitCount)

	fmt.Fprintf(
		w,
		"# TYPE ant_pool_wait_seconds_total counter\nant_pool_wait_seconds_total %g\n",
		stats.WaitDuration.Seconds(),
	)
}

// ServeHTTP makes Metrics an http.Handler for /metrics.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	m.WritePrometheus(w)
}
