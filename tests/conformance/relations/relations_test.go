package relations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceRelations(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		users, err := app.Users.OrderBy(&fixture.Users.Name).NoTracking().All(ctx)
		require.NoError(t, err)

		for i, title := range []string{"one", "two", "three"} {
			require.NoError(
				t,
				app.Posts.Insert(
					ctx,
					&fixture.Post{UserID: users[0].ID, Title: title, Published: i > 0},
				),
			)
		}

		writers, err := app.Users.Where(ant.Has(&fixture.Users.Posts, ant.Eq(&fixture.Posts.Published, true))).
			NoTracking().
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, fixture.Names(writers), "EXISTS with a boolean")

		top, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "alice")).NoTracking().
			Include(&fixture.Users.Posts, func(q *ant.Query[fixture.Post]) *ant.Query[fixture.Post] {
				return q.OrderByDesc(&fixture.Posts.Title).Limit(2)
			}).
			All(ctx)
		require.NoError(t, err)

		require.Equal(
			t,
			[]string{"two", "three"},
			fixture.Titles(top[0].Posts),
			"a limit per parent",
		)
	})
}
