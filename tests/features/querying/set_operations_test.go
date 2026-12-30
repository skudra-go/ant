package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Union, Intersect, and Except combine queries of one model. Each side keeps its
// own paging, and conditions and ordering added afterward apply to the combined
// rows.
func TestSetOperations(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		fixture.Seed(t, db)
		ctx := t.Context()
		young := db.Users.Where(ant.Lt(&Users.Age, 35))
		old := db.Users.Where(ant.Gt(&Users.Age, 25))

		t.Run("Union removes duplicates", func(t *testing.T) {
			got, err := young.Union(old).OrderBy(&Users.Name).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Alice", "Bob", "Carol"}, fixture.Names(got))
		})

		t.Run("UnionAll keeps them", func(t *testing.T) {
			got, err := young.UnionAll(old).OrderBy(&Users.Name).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Alice", "Alice", "Bob", "Carol"}, fixture.Names(got))
		})

		t.Run("Intersect", func(t *testing.T) {
			got, err := young.Intersect(old).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Alice"}, fixture.Names(got))
		})

		t.Run("Except", func(t *testing.T) {
			got, err := young.Except(old).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Bob"}, fixture.Names(got))
		})

		t.Run("the result is a normal query", func(t *testing.T) {
			n, err := young.Union(old).Where(ant.Ne(&Users.Name, "Bob")).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)

			got, err := young.Union(old).OrderByDesc(&Users.Age).Limit(1).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Carol"}, fixture.Names(got))
		})

		// The name of a side's CTE is its own: here the left one is called what the
		// right side reads a table by.
		t.Run("each side keeps its own CTE", func(t *testing.T) {
			if !dialect.Supports(db.Dialect(), dialect.SubqueryWith) {
				t.Skip("no WITH inside a subquery")
			}

			alice, err := db.Users.Where(ant.Eq(&Users.Name, "Alice")).First(ctx)
			require.NoError(t, err)
			require.NoError(t, db.Posts.Insert(ctx, &fixture.Post{UserID: alice.ID, Title: "one"}))

			carol := db.Users.Query().FromCTE("posts", db.Users.Where(ant.Eq(&Users.Name, "Carol")))
			authors := db.Users.Where(ant.Has(&Users.Posts))

			got, err := carol.Union(authors).OrderBy(&Users.Name).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Alice", "Carol"}, fixture.Names(got))

			got, err = authors.Union(carol).Except(carol).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Alice"}, fixture.Names(got))
		})

		// A side's own ordering and paging pick its rows before they combine:
		// the youngest user, and the oldest.
		t.Run("each side keeps its own paging", func(t *testing.T) {
			youngest := db.Users.OrderBy(&Users.Age).Limit(1)
			oldest := db.Users.OrderByDesc(&Users.Age).Limit(1)

			got, err := youngest.Union(oldest).OrderBy(&Users.Name).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Bob", "Carol"}, fixture.Names(got))
		})

		t.Run("chained", func(t *testing.T) {
			got, err := young.Union(old).
				Except(db.Users.Where(ant.Eq(&Users.Name, "Bob"))).
				OrderBy(&Users.Name).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Alice", "Carol"}, fixture.Names(got))
		})

		t.Run("an error in either side is reported", func(t *testing.T) {
			x := 1
			//antvet:ignore not a probe, on purpose: the test checks the error
			_, err := young.Union(db.Users.Where(ant.Gt(&x, 0))).All(ctx)
			require.ErrorIs(t, err, ant.ErrNotProbe)
		})
	})
}
