package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Contains, StartsWith and EndsWith match text as written, on every database:
// a %, _, backslash, bracket or ! in a search term matches itself. With Like,
// "%"+term+"%" matched more than the term on every database, and a backslash
// matched nothing on PostgreSQL and MySQL, where it is LIKE's default escape
// (#165).
func TestConformanceLiteralMatches(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		fixture.SeedUsers(
			t,
			app,
			"100% cotton",
			1,
			"100 percent",
			2,
			"x_y",
			3,
			"xzy",
			4,
			`a\b`,
			5,
			"[ab]c",
			6,
			"bc",
			7,
			"wow!",
			8,
			"wow",
			9,
			"Mixed Case",
			10,
		)

		names := func(c ant.Cond) []string {
			t.Helper()

			found, err := app.Users.Where(c).OrderBy(&fixture.Users.Age).All(ctx)
			require.NoError(t, err)

			return fixture.Names(found)
		}

		cases := []struct {
			name string
			cond ant.Cond
			want []string
		}{
			{"percent", ant.Contains(&fixture.Users.Name, "100%"), []string{"100% cotton"}},
			{"underscore", ant.Contains(&fixture.Users.Name, "x_y"), []string{"x_y"}},
			{"backslash", ant.Contains(&fixture.Users.Name, `a\b`), []string{`a\b`}},
			{"bracket", ant.Contains(&fixture.Users.Name, "[ab]"), []string{"[ab]c"}},
			{"escape character", ant.EndsWith(&fixture.Users.Name, "w!"), []string{"wow!"}},
			{
				"starts with",
				ant.StartsWith(&fixture.Users.Name, "100"),
				[]string{"100% cotton", "100 percent"},
			},
			{"ends with", ant.EndsWith(&fixture.Users.Name, "c"), []string{"[ab]c", "bc"}},
			{"shared prefix", ant.StartsWith(&fixture.Users.Name, "wo"), []string{"wow!", "wow"}},
			{"case folded", ant.IContains(&fixture.Users.Name, "ED c"), []string{"Mixed Case"}},
			{
				"case folded prefix",
				ant.IStartsWith(&fixture.Users.Name, "mIx"),
				[]string{"Mixed Case"},
			},
			{
				"case folded suffix",
				ant.IEndsWith(&fixture.Users.Name, "% COTTON"),
				[]string{"100% cotton"},
			},
			{
				"negated",
				ant.Not(ant.Contains(&fixture.Users.Name, "o")),
				[]string{"100 percent", "x_y", "xzy", `a\b`, "[ab]c", "bc", "Mixed Case"},
			},
		}

		for _, c := range cases {
			require.Equal(t, c.want, names(c.cond), c.name)
		}

		all, err := app.Users.Where(ant.Contains(&fixture.Users.Name, "")).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 10, all, "an empty term matches every row")
	})
}

// A literal match keeps its escape where ant rewrites the condition: on a
// related model inside Has, whose columns are qualified by an alias.
func TestConformanceLiteralMatchInHas(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		users := fixture.SeedUsers(t, app, "ann", 1, "bob", 2)

		for i, title := range []string{"50% off", "50 percent"} {
			require.NoError(
				t,
				app.Posts.Insert(ctx, &fixture.Post{UserID: users[i].ID, Title: title}),
			)
		}

		found, err := app.Users.
			Where(ant.Has(&fixture.Users.Posts, ant.Contains(&fixture.Posts.Title, "50%"))).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"ann"}, fixture.Names(found))
	})
}

// Like and Contains on the same column are different statements: the one that
// runs first must not decide whether the other is written with ESCAPE.
func TestConformanceLikeAndContainsOnOneColumn(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		fixture.SeedUsers(t, app, "100% cotton", 1, "100 percent", 2, "wow!", 3)

		names := func(c ant.Cond) []string {
			t.Helper()

			found, err := app.Users.Where(c).OrderBy(&fixture.Users.Age).All(ctx)
			require.NoError(t, err)

			return fixture.Names(found)
		}

		for range 2 {
			require.Equal(
				t,
				[]string{"100% cotton", "100 percent"},
				names(ant.Like(&fixture.Users.Name, "100%")),
			)

			require.Equal(
				t,
				[]string{"100% cotton"},
				names(ant.Contains(&fixture.Users.Name, "100%")),
			)

			require.Equal(t, []string{"wow!"}, names(ant.Like(&fixture.Users.Name, "wow!")))
		}
	})
}
