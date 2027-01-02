package querying

import (
	"sync"
	"time"

	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestMembershipReuse(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[fixture.AppDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		fixture.SeedUsers(t, db, "alice", 30, "bob", 25, "carol", 35)

		ages := make([]int, 65)
		want := make([]any, len(ages))

		for i := range ages {
			ages[i] = 100 + i
		}

		ages[31], ages[32], ages[64] = 25, 35, 25

		for i, age := range ages {
			want[i] = age
		}

		in := ant.In(&fixture.Users.Age, ages...)
		out := ant.NotIn(&fixture.Users.Age, ages...)
		clear(ages)

		for _, c := range []ant.Cond{in, out, ant.Not(in)} {
			_, args, err := db.Users.Where(c).ToSQL(t.Context())
			require.NoError(t, err)
			require.Equal(t, want, args)
		}

		query := db.Users.Where(out)

		var readers sync.WaitGroup

		for range 4 {
			readers.Go(func() {
				got, err := query.All(t.Context())
				assert.NoError(t, err)
				assert.Equal(t, []string{"alice"}, fixture.Names(got))
			})
		}

		readers.Wait()
	})
}

func TestWideMembership(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		db := fixture.OpenAndSeed(t, target)
		ids := make([]int64, 65536)

		for i := range ids {
			ids[i] = int64(i + 1)
		}

		q := db.Users.Where(ant.In(&fixture.Users.ID, ids...))
		_, args, err := q.ToSQL(t.Context())
		require.NoError(t, err)
		require.Equal(t, []any{ids}, args)

		count, err := q.Count(t.Context())
		require.NoError(t, err)
		require.Equal(t, int64(3), count)
	})
}

func TestConformanceConditions(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		found, err := app.Users.Where(ant.ILike(&fixture.Users.Name, "ALI%")).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, fixture.Names(found), "ILIKE")

		found, err = app.Users.Where(ant.Between(&fixture.Users.Age, 26, 34)).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, fixture.Names(found))

		found, err = app.Users.Where(ant.InTuples(
			[]ant.FieldRef{ant.F(&fixture.Users.Name), ant.F(&fixture.Users.Age)},
			[]any{"alice", 30},
			[]any{"bob", 99},
		)).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, fixture.Names(found), "multi-column IN")

		exists, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).Exists(ctx)
		require.NoError(t, err)
		require.True(t, exists)

		exists, err = app.Users.Where(ant.Eq(&fixture.Users.Name, "nobody")).Exists(ctx)
		require.NoError(t, err)
		require.False(t, exists)
	})
}

// ant.Gt takes a time.Time, as the database orders one.
func TestGtAcceptsTime(t *testing.T) {
	_ = ant.Gt(&fixture.Users.CreatedAt, time.Now())
}
