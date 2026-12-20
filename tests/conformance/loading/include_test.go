package loading

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func seedGraph(t *testing.T, app *fixture.AppDB) {
	t.Helper()

	alice := &fixture.User{Name: "Alice", Email: "alice@example.com", Age: 30}
	require.NoError(t, app.Users.Insert(t.Context(), alice))

	require.NoError(t, app.Posts.Insert(t.Context(),
		&fixture.Post{UserID: alice.ID, Title: "Hello", Published: true},
		&fixture.Post{UserID: alice.ID, Title: "Draft ideas"}))
}

func TestInclude(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)

		adults, err := app.Users.
			Where(ant.Gt(&fixture.Users.Age, 18)).
			OrderBy(&fixture.Users.Name).
			Include(&fixture.Users.Posts).
			All(t.Context())
		require.NoError(t, err)
		require.Len(t, adults, 1)
		require.ElementsMatch(t, []string{"Hello", "Draft ideas"}, fixture.Titles(adults[0].Posts))
	})
}

func TestIncludeOne(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)
		posts, err := app.Posts.IncludeOne(&fixture.Posts.User).All(t.Context())
		require.NoError(t, err)
		require.Len(t, posts, 2)
		require.Equal(t, "Alice", posts[0].User.Name)
	})
}

func TestNotIncludedRelationStaysEmpty(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)
		users, err := app.Users.All(t.Context())
		require.NoError(t, err)
		require.Len(t, users, 1)
		require.Empty(t, users[0].Posts)
	})
}

func TestJoinSelect(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		seedGraph(t, app)

		type Summary struct{ Author, Title string }

		summaries, err := app.Posts.
			Join(&fixture.Posts.User).
			Where(ant.Eq(&fixture.Posts.Published, true)).
			Select(func(p *fixture.Post, u *fixture.User) Summary {
				return Summary{u.Name, p.Title}
			}).
			All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []Summary{{"Alice", "Hello"}}, summaries)
	})
}
