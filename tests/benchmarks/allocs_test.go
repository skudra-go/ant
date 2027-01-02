package benchmarks

import (
	"database/sql"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
)

// The budgets below fail a test if building a query gets more expensive, which is
// how an accidental allocation in a hot path gets noticed. Raise one only on
// purpose. They need no database: nothing here connects.

func unconnected(t testing.TB) *AppDB {
	t.Helper()

	pool, err := sql.Open("pgx", "postgres://nobody@127.0.0.1:1/none")
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })

	db, err := ant.Wrap[AppDB](postgres.Dialect, pool, ant.WithTracking(false))
	require.NoError(t, err)

	return db
}

// skipWhenInstrumented skips an allocation budget under the race detector,
// which drops a random share of what goes back into a sync.Pool so that counts
// move from run to run, and under coverage, whose counters change what the
// compiler inlines and so what escapes. make budgets runs them with neither, and
// so does a job of CI's.
func skipWhenInstrumented(t *testing.T) {
	t.Helper()

	if raceEnabled {
		t.Skip("allocation counts are not stable under the race detector")
	}

	if testing.CoverMode() != "" {
		t.Skip("allocation counts are not the real ones under coverage")
	}
}

func TestAllocationBudgets(t *testing.T) {
	skipWhenInstrumented(t)

	db := unconnected(t)
	ids := membershipIDs(128, 1000)
	small := membershipIDs(128, 0)

	cases := []struct {
		name   string
		budget float64
		run    func()
	}{
		{"a condition", 1, func() { _ = ant.Eq(&Users.Age, 18) }},
		{"In with 128 IDs", 155, func() {
			if _, _, err := db.Users.Where(ant.In(&Users.ID, ids...)).
				ToSQL(t.Context()); err != nil {
				t.Fatal(err)
			}
		}},
		{"NotIn with 128 small IDs", 25, func() {
			if _, _, err := db.Users.Where(ant.NotIn(&Users.ID, small...)).
				ToSQL(t.Context()); err != nil {
				t.Fatal(err)
			}
		}},
		{"building a query", 16, func() {
			_ = db.Users.Where(ant.Eq(&Users.Age, 18), ant.Like(&Users.Name, "A%")).
				OrderBy(&Users.Name).
				Limit(10)
		}},
		{"building and rendering a query", 20, func() {
			q := db.Users.Where(ant.Eq(&Users.Age, 18), ant.Like(&Users.Name, "A%")).
				OrderBy(&Users.Name).
				Limit(10)

			if _, _, err := q.ToSQL(t.Context()); err != nil {
				t.Fatal(err)
			}
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := testing.AllocsPerRun(200, c.run)
			t.Logf("%.0f allocations, budget %.0f", got, c.budget)
			require.LessOrEqual(t, got, c.budget)
		})
	}
}

func membershipIDs(n int, first int64) []int64 {
	ids := make([]int64, n)

	for i := range ids {
		ids[i] = first + int64(i)
	}

	return ids
}

func BenchmarkMembership(b *testing.B) {
	db := unconnected(b)

	render := func(b *testing.B, condition ant.Cond, count int) {
		_, args, err := db.Users.Where(condition).ToSQL(b.Context())
		if err != nil || len(args) != count {
			b.Fatalf("want %d arguments, got %d: %v", count, len(args), err)
		}
	}

	for _, n := range []int{0, 1, 2, 16, 32, 33, 128, 1024} {
		ids := membershipIDs(n, 1000)

		b.Run("build/"+strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				_ = ant.In(&Users.ID, ids...)
			}
		})

		b.Run("render/"+strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				render(b, ant.In(&Users.ID, ids...), n)
			}
		})
	}

	small := membershipIDs(128, 0)
	names := make([]string, 128)
	sparse := make([]*string, 128)
	empty := make([]*string, 128)

	for i := range names {
		names[i] = "name " + strconv.Itoa(i)

		if i%10 == 0 {
			sparse[i] = &names[i]
		}
	}

	b.Run("small-IDs", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			render(b, ant.In(&Users.ID, small...), len(small))
		}
	})

	b.Run("strings", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			render(b, ant.In(&Users.Name, names...), len(names))
		}
	})

	b.Run("mostly-null", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			render(b, ant.NotIn(&Users.Bio, sparse...), 13)
		}
	})

	b.Run("all-null", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			render(b, ant.NotIn(&Users.Bio, empty...), 0)
		}
	})
}

// BenchmarkBuildQuery measures building and rendering with no database.
func BenchmarkBuildQuery(b *testing.B) {
	db := unconnected(b)
	b.ReportAllocs()

	for b.Loop() {
		q := db.Users.Where(ant.Eq(&Users.Age, 18), ant.Like(&Users.Name, "A%")).
			OrderBy(&Users.Name).
			Limit(10)

		if _, _, err := q.ToSQL(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkProbeResolution measures turning a field pointer into its column,
// which every condition does.
func BenchmarkProbeResolution(b *testing.B) {
	b.ReportAllocs()

	for b.Loop() {
		_ = ant.F(&Users.Age)
	}
}
