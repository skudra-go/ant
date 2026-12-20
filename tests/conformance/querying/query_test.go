package querying

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestWhereOrderByAll(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30, "Bob", 17)

		got, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 18)).
			OrderBy(&fixture.Users.Name).
			All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []string{"Alice"}, fixture.Names(got))
	})
}

func TestConditions(t *testing.T) {
	cases := []struct {
		name string
		cond ant.Cond
		want []string
	}{
		{"Eq", ant.Eq(&fixture.Users.Name, "Bob"), []string{"Bob"}},
		{"Gt", ant.Gt(&fixture.Users.Age, 18), []string{"Alice", "Carol"}},
		{"Lt", ant.Lt(&fixture.Users.Age, 18), []string{"Bob"}},
		{"In", ant.In(&fixture.Users.Name, "Alice", "Carol"), []string{"Alice", "Carol"}},
		{"Like", ant.Like(&fixture.Users.Name, "A%"), []string{"Alice"}},
		{"IsNull", ant.IsNull(&fixture.Users.Bio), []string{"Alice", "Bob", "Carol"}},
		{"nil pointer", ant.Eq(&fixture.Users.Bio, nil), []string{"Alice", "Bob", "Carol"}},
		{
			"And",
			ant.And(ant.Gt(&fixture.Users.Age, 18), ant.Like(&fixture.Users.Name, "C%")),
			[]string{"Carol"},
		},
		{
			"Or",
			ant.Or(ant.Lt(&fixture.Users.Age, 18), ant.Eq(&fixture.Users.Name, "Alice")),
			[]string{"Alice", "Bob"},
		},
		{"Not", ant.Not(ant.Eq(&fixture.Users.Name, "Bob")), []string{"Alice", "Carol"}},
		{"EqCol", ant.EqCol(&fixture.Users.Name, &fixture.Users.Email), []string{}},
	}

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30, "Bob", 17, "Carol", 40)

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				got, err := app.Users.Where(c.cond).OrderBy(&fixture.Users.Name).All(t.Context())
				require.NoError(t, err)
				require.Equal(t, c.want, fixture.Names(got))
			})
		}
	})
}

func TestOrderLimitOffset(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30, "Bob", 17, "Carol", 40)
		got, err := app.Users.OrderByDesc(&fixture.Users.Age).Limit(1).Offset(1).All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []string{"Alice"}, fixture.Names(got))
	})
}

func TestOrderByTimestamp(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30)
		got, err := app.Users.OrderBy(&fixture.Users.CreatedAt).All(t.Context())
		require.NoError(t, err)
		require.Len(t, got, 1)
	})
}

func TestFirst(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30)
		user, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "Alice")).First(t.Context())
		require.NoError(t, err)
		require.Equal(t, 30, user.Age)
		_, err = app.Users.Where(ant.Eq(&fixture.Users.Name, "Nobody")).First(t.Context())
		require.ErrorIs(t, err, ant.ErrNotFound)
	})
}

func TestEach(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		alice := fixture.SeedUsers(t, app, "Alice", 30)[0]

		for i := range 3 {
			require.NoError(t, app.Posts.Insert(t.Context(), &fixture.Post{
				UserID:    alice.ID,
				Title:     fmt.Sprintf("Post %d", i),
				Published: i > 0,
			}))
		}

		var seen []string

		published := app.Posts.Where(ant.Eq(&fixture.Posts.Published, true)).
			OrderBy(&fixture.Posts.Title)

		for post, err := range published.Each(t.Context()) {
			require.NoError(t, err)

			seen = append(seen, post.Title)
		}

		require.Equal(t, []string{"Post 1", "Post 2"}, seen)
	})
}
