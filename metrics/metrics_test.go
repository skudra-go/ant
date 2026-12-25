package metrics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/skudra-go/ant"
	_ "modernc.org/sqlite" // driver "sqlite"
)

func TestCounts(t *testing.T) {
	m := New()
	ctx := context.Background()
	m.After(
		ctx,
		&ant.Statement{SQL: "/* tag */ SELECT 1"},
		ant.Outcome{Duration: 2 * time.Millisecond},
	)

	m.After(ctx, &ant.Statement{SQL: "insert into x"}, ant.Outcome{Err: errors.New("no")})

	var b strings.Builder
	m.WritePrometheus(&b)

	for _, want := range []string{
		`ant_statements_total{kind="SELECT"} 1`,
		`ant_statement_errors_total{kind="INSERT"} 1`,
		`ant_statement_seconds_bucket{kind="SELECT",le="0.005"} 1`,
		`ant_statement_seconds_bucket{kind="SELECT",le="0.001"} 0`,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %s in\n%s", want, b.String())
		}
	}

	if len(m.Snapshot()) != 2 {
		t.Fatalf("snapshot: %+v", m.Snapshot())
	}
}

type blockingWriter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

// A slow client reading /metrics must not hold the lock statements need.
func TestSlowClientDoesNotBlockWrites(t *testing.T) {
	m := New()
	ctx := context.Background()
	m.After(ctx, &ant.Statement{SQL: "SELECT 1"}, ant.Outcome{})

	w := &blockingWriter{started: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(w.release) }) }
	defer release()

	written := make(chan struct{})
	go func() {
		m.WritePrometheus(w)
		close(written)
	}()

	select {
	case <-w.started:
	case <-time.After(time.Second):
		t.Fatal("WritePrometheus did not write")
	}

	done := make(chan struct{})
	go func() {
		m.After(ctx, &ant.Statement{SQL: "SELECT 1"}, ant.Outcome{})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("statement waited for the slow /metrics client")
	}

	release()

	select {
	case <-written:
	case <-time.After(time.Second):
		t.Fatal("WritePrometheus did not finish")
	}
}

// A kind is the statement's operation, whatever precedes the first word.
func TestKind(t *testing.T) {
	cases := map[string]string{
		"SELECT 1":                     "SELECT",
		"/* tag */ insert into x":      "INSERT",
		"(SELECT 1) UNION SELECT 2":    "SELECT",
		"delete from users":            "DELETE",
		"PRAGMA foreign_keys = ON":     "QUERY",
		"":                             "QUERY",
		"  ( ( SELECT 1) )":            "SELECT",
		"-- pick one\nSELECT 1":        "SELECT",
		"/* a */ /* b */  ( select 1":  "SELECT",
		"MERGE INTO t USING s ON 1=1":  "MERGE",
		"SAVEPOINT ant_sp_1":           "SAVEPOINT",
		"ROLLBACK TO SAVEPOINT ant_sp": "ROLLBACK",
		"RELEASE SAVEPOINT ant_sp_1":   "RELEASE",
		"SAVE TRANSACTION ant_sp_1":    "SAVE",

		// A CTE is named after the statement it feeds, not its own SELECT.
		"WITH a AS (SELECT 1) SELECT * FROM a":              "SELECT",
		"WITH RECURSIVE a AS (SELECT 1) UPDATE t SET x = 1": "UPDATE",
		`WITH "select" AS (SELECT 1) DELETE FROM t`:         "DELETE",
		"WITH a AS (SELECT 1)":                              "QUERY",
	}

	for sql, want := range cases {
		if got := kind(sql); got != want {
			t.Errorf("kind(%q) = %q, want %q", sql, got, want)
		}
	}
}

// ByTable splits each kind of statement by the table ant built it for, and
// leaves the label off statements with no table (#433).
func TestByTable(t *testing.T) {
	m := NewWith(ByTable())
	ctx := context.Background()

	m.After(ctx, &ant.Statement{SQL: "SELECT 1", Table: "users"}, ant.Outcome{})
	m.After(ctx, &ant.Statement{SQL: "SELECT 1", Table: "posts"}, ant.Outcome{})
	m.After(ctx, &ant.Statement{SQL: "SELECT 1"}, ant.Outcome{})

	var b strings.Builder
	m.WritePrometheus(&b)

	for _, want := range []string{
		`ant_statements_total{kind="SELECT",table="users"} 1`,
		`ant_statements_total{kind="SELECT",table="posts"} 1`,
		`ant_statements_total{kind="SELECT"} 1`,
		`ant_statement_seconds_count{kind="SELECT",table="users"} 1`,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %s in\n%s", want, b.String())
		}
	}

	tables := map[string]bool{}

	for _, sample := range m.Snapshot() {
		tables[sample.Table] = true
	}

	if len(tables) != 3 || !tables["users"] || !tables["posts"] || !tables[""] {
		t.Errorf("snapshot tables: %v", tables)
	}
}

// Without ByTable the series stay one for each kind, as they were.
func TestTableLabelIsOptIn(t *testing.T) {
	m := New()
	m.After(context.Background(), &ant.Statement{SQL: "SELECT 1", Table: "users"}, ant.Outcome{})

	var b strings.Builder
	m.WritePrometheus(&b)

	if strings.Contains(b.String(), "table=") {
		t.Errorf("table label without ByTable:\n%s", b.String())
	}
}

// A table name is escaped as Prometheus reads label values: a backslash, a
// double quote and a newline, and nothing else.
func TestTableLabelEscaping(t *testing.T) {
	m := NewWith(ByTable())
	m.After(
		context.Background(),
		&ant.Statement{SQL: "SELECT 1", Table: "odd\t\"name\"\n\\ab"},
		ant.Outcome{},
	)

	var b strings.Builder
	m.WritePrometheus(&b)

	want := `ant_statements_total{kind="SELECT",table="odd` + "\t" + `\"name\"\n\\ab"} 1`
	if !strings.Contains(b.String(), want) {
		t.Errorf("missing %s in\n%s", want, b.String())
	}
}

// WithPool writes the connection pool's gauges and counters next to the
// statements, with the values sql.DB.Stats gives.
func TestWithPool(t *testing.T) {
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = pool.Close() })

	pool.SetMaxOpenConns(1)

	held, err := pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	waited := make(chan error, 1)

	go func() {
		conn, err := pool.Conn(context.Background())
		if err == nil {
			err = conn.Close()
		}

		waited <- err
	}()

	for pool.Stats().WaitCount == 0 {
		time.Sleep(time.Millisecond)
	}

	time.Sleep(10 * time.Millisecond)

	if err := held.Close(); err != nil {
		t.Fatal(err)
	}

	if err := <-waited; err != nil {
		t.Fatal(err)
	}

	var b strings.Builder
	NewWith(WithPool(pool)).WritePrometheus(&b)

	for _, want := range []string{
		"# TYPE ant_pool_open_connections gauge\nant_pool_open_connections 1\n",
		"# TYPE ant_pool_in_use_connections gauge\nant_pool_in_use_connections 0\n",
		"# TYPE ant_pool_idle_connections gauge\nant_pool_idle_connections 1\n",
		"# TYPE ant_pool_max_open_connections gauge\nant_pool_max_open_connections 1\n",
		"# TYPE ant_pool_wait_total counter\nant_pool_wait_total 1\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}

	seconds := pool.Stats().WaitDuration.Seconds()
	if seconds <= 0 {
		t.Fatalf("the pool reports no wait: %v", seconds)
	}

	want := fmt.Sprintf("ant_pool_wait_seconds_total %g\n", seconds)
	if !strings.Contains(b.String(), want) {
		t.Errorf("missing %q in\n%s", want, b.String())
	}
}
