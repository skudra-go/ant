package compare

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/skudra-go/ant/internal/exec"
)

// work is one operation, as each library does it. ant can have two: "ant" loads,
// edits and calls SaveChanges on a session that tracks, and "ant-notrack" reads
// with NoTracking and says what to write, as the other libraries do.
type work map[string]func(b *testing.B, l *libraries)

// runOrder is the order the libraries are measured in. ant goes last. That gains it
// nothing: each library starts from tables, connections and a warm-up of its own.
// With COMPARE_ANT_FIRST set ant goes first, which checks that.
var runOrder = []string{"sql", "pgx", "gorm", "bun", "ent", "ant-notrack", "ant"}

// pgxSuffix is on the name of what ant does with pgxext imported.
const pgxSuffix = "-pgxext"

// contender is one library in one benchmark.
type contender struct {
	name string // of the sub-benchmark
	pgx  bool   // ant's reads run on pgx itself, as with pgxext imported
	do   func(b *testing.B, l *libraries)
}

func (w work) contenders(antFirst bool) []contender {
	var others, ours []contender

	for _, name := range runOrder {
		do, ok := w[name]

		switch {
		case !ok:
		case strings.HasPrefix(name, "ant"):
			ours = append(ours, contender{name, false, do}, contender{name + pgxSuffix, true, do})
		default:
			others = append(others, contender{name, false, do})
		}
	}

	if antFirst {
		return append(ours, others...)
	}

	return append(others, ours...)
}

const (
	warmTime = 300 * time.Millisecond
	warmRuns = 20
)

// warm runs the operation without measuring it, until the connections are open,
// the statements prepared and the tables in the database's memory.
func (c contender) warm(b *testing.B, l *libraries) {
	b.Helper()

	start := time.Now()

	for n := 0; n < warmRuns || time.Since(start) < warmTime; n++ {
		c.do(b, l)
	}
}

// fresh returns tables as they are at the start, and connections of their own.
// Until the test ends, ant runs with pgxext or without it, as c says: it looks for
// pgxext when it opens a database and again at the start of each transaction.
func (c contender) fresh(tb testing.TB) *libraries {
	tb.Helper()

	off := exec.ReadersOff

	tb.Cleanup(func() { exec.ReadersOff = off })

	exec.ReadersOff = !c.pgx

	return setup(tb)
}

// compare measures w in each library, one after the other.
func compare(b *testing.B, w work) {
	b.Helper()

	for _, c := range w.contenders(antFirst()) {
		b.Run(c.name, func(b *testing.B) {
			l := c.fresh(b)

			c.warm(b, l)
			b.ReportAllocs()

			for b.Loop() {
				c.do(b, l)
			}
		})
	}
}

// The pool of a busy server: more requests at once than connections.
const (
	busyRequests    = 16
	busyConnections = 8
)

// compareBusy is compare with many requests at once, which share a pool that is
// smaller than their number.
func compareBusy(b *testing.B, w work) {
	b.Helper()

	for _, c := range w.contenders(antFirst()) {
		// RunParallel calls the function again for each number of iterations it
		// tries, so what it needs is kept.
		var l *libraries

		b.Run(c.name, func(sub *testing.B) {
			if l == nil {
				l = c.fresh(b)
				l.plain.SetMaxOpenConns(busyConnections)
				l.plain.SetMaxIdleConns(busyConnections)
				c.warm(sub, l)
			}

			sub.ReportAllocs()
			sub.SetParallelism(max(1, busyRequests/maxProcs()))
			sub.ResetTimer()

			sub.RunParallel(func(p *testing.PB) {
				for p.Next() {
					c.do(sub, l)
				}
			})
		})

		if l != nil {
			l.plain.Close()
			l.pgx.Close()
		}
	}
}

// TestEveryRunStartsTheSame checks that what one library wrote is gone when the
// next one starts, and that ant is last.
func TestEveryRunStartsTheSame(t *testing.T) {
	names := work{
		"sql":         nil,
		"ent":         nil,
		"ant":         nil,
		"ant-notrack": nil,
	}.contenders(false)

	var got []string

	for _, c := range names {
		got = append(got, c.name)
	}

	if want := "sql ent ant-notrack ant-notrack-pgxext ant ant-pgxext"; strings.Join(
		got,
		" ",
	) != want {
		t.Errorf("measured in the order %v, want %s", got, want)
	}

	ctx := context.Background()

	for range 2 {
		l := names[0].fresh(t)

		var users, orders, stock int64

		if err := l.plain.QueryRowContext(
			ctx,
			"SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM orders), (SELECT min(stock) FROM products)",
		).
			Scan(&users, &orders, &stock); err != nil {
			t.Fatal(err)
		}

		if users != 1000 || orders != 2000 || stock != 1_000_000_000 {
			t.Fatalf(
				"a run starts with %d users, %d orders and a stock of %d",
				users,
				orders,
				stock,
			)
		}

		if err := l.ant.Users.Insert(ctx, &User{Name: "left behind"}); err != nil {
			t.Fatal(err)
		}

		if _, err := (&sqlShop{l.plain}).checkout(ctx, 1, []int64{1}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOnlyThePgxextRunsUsePgxext checks that a run without pgxext stays without it
// once the database is open, as ant looks for it again in each transaction.
func TestOnlyThePgxextRunsUsePgxext(t *testing.T) {
	for _, c := range (work{"ant": nil, "ant-notrack": nil}).contenders(false) {
		t.Run(c.name, func(t *testing.T) {
			l := c.fresh(t)

			if got := exec.ReaderOf(l.plain) != nil; got != c.pgx {
				t.Errorf("pgxext is used: %t, want %t", got, c.pgx)
			}
		})
	}
}

// TestEveryEditChangesTheRow checks that no edit finds an order as it wants to
// leave it. ant writes only what changed, so it would then do less than the others.
func TestEveryEditChangesTheRow(t *testing.T) {
	last := map[int64]int64{}

	for turn := range 50_000 {
		order, quantity := edited(turn)

		if order%10 == 0 || order < 1 || order > 2000 {
			t.Fatalf("turn %d edits order %d, which is soft-deleted or missing", turn, order)
		}

		if quantity == last[order] || quantity < 1 || quantity > 200 {
			t.Fatalf(
				"turn %d leaves order %d with quantity %d, as it was or not a product",
				turn,
				order,
				quantity,
			)
		}

		last[order] = quantity
	}
}
