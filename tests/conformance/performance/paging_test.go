package performance

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformancePaging(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		page, err := app.Users.OrderBy(&fixture.Users.Name).Limit(2).Offset(1).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"bob", "carol"}, fixture.Names(page))

		rest, err := app.Users.OrderBy(&fixture.Users.Name).Offset(2).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"carol"}, fixture.Names(rest), "OFFSET alone")

		_, err = app.Users.OrderBy(&fixture.Users.Name).Limit(-1).All(ctx)
		require.ErrorIs(t, err, ant.ErrPaging, "SQLite reads LIMIT -1 as no limit")
		_, err = app.Users.OrderBy(&fixture.Users.Name).Offset(-1).All(ctx)
		require.ErrorIs(t, err, ant.ErrPaging)

		some, err := app.Users.Limit(2).All(ctx)
		require.NoError(t, err)
		require.Len(t, some, 2, "LIMIT with no ORDER BY")

		first, err := app.Users.OrderByDesc(&fixture.Users.Age).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "carol", first.Name)
	})
}

// Chunk, ChunkByKey and Page read within the query's own Limit and Offset.
func TestConformancePagingWithinALimit(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		var got []string

		collect := func(users []*fixture.User) error {
			got = append(got, fixture.Names(users)...)

			return nil
		}

		require.NoError(t, app.Users.OrderBy(&fixture.Users.Name).Limit(2).Chunk(ctx, 1, collect))
		require.Equal(t, []string{"alice", "bob"}, got)

		got = nil

		require.NoError(
			t,
			app.Users.OrderBy(&fixture.Users.Name).Limit(5).Offset(1).Chunk(ctx, 5, collect),
		)

		require.Equal(t, []string{"bob", "carol"}, got)

		got = nil

		require.NoError(t, app.Users.Limit(1).Offset(1).ChunkByKey(ctx, 2, collect))
		require.Equal(t, []string{"bob"}, got)

		got = nil

		require.NoError(t, app.Users.Limit(2).ChunkByKey(ctx, 1, collect))
		require.Equal(t, []string{"alice", "bob"}, got)

		page, err := app.Users.OrderBy(&fixture.Users.Name).Limit(2).Offset(1).Page(ctx, 2, 1)
		require.NoError(t, err)
		require.EqualValues(t, 2, page.Total)
		require.Equal(t, []string{"carol"}, fixture.Names(page.Items))

		page, err = app.Users.OrderBy(&fixture.Users.Name).Limit(2).Page(ctx, 2, 2)
		require.NoError(t, err)
		require.Empty(t, page.Items)

		_, err = app.Users.OrderBy(&fixture.Users.Name).Limit(2).After(ctx, "", 1)
		require.ErrorIs(t, err, ant.ErrCursor)
	})
}

func TestConformanceCursorPaging(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		first, err := app.Users.OrderBy(&fixture.Users.ID).After(ctx, "", 2)
		require.NoError(t, err)
		require.Equal(t, []string{"alice", "bob"}, fixture.Names(first.Items))
		next, err := app.Users.OrderBy(&fixture.Users.ID).After(ctx, first.Next, 2)
		require.NoError(t, err)
		require.Equal(t, []string{"carol"}, fixture.Names(next.Items))
	})
}
