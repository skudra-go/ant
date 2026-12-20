package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// ant.Like matches a pattern: % is any text, and _ is one character.
func TestLike(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.Open[fixture.AppDB](t, target)

		fixture.Seed(t, db)
		ctx := t.Context()

		// Like follows the column's collation, which is case sensitive only on
		// PostgreSQL by default (docs/databases.md, "Text comparison").
		lowerAlice := []string{"Alice"}

		if target.Name == "postgres" {
			lowerAlice = []string{}
		}

		cases := []struct {
			name, pattern string
			want          []string
		}{
			{"prefix", "A%", []string{"Alice"}},
			{"suffix", "%l", []string{"Carol"}},
			{"contains", "%o%", []string{"Bob", "Carol"}},
			{"one character", "B_b", []string{"Bob"}},
			{"no wildcard is an exact match", "Bob", []string{"Bob"}},
			{"case follows the collation", "alice", lowerAlice},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				got, err := db.Users.Where(ant.Like(&Users.Name, c.pattern)).
					OrderBy(&Users.Name).
					All(ctx)
				require.NoError(t, err)
				require.Equal(t, c.want, fixture.Names(got))
			})
		}
	})
}

// ant.Contains, StartsWith and EndsWith match a search term as written: a % or _
// in it matches itself, so the term can come straight from a search box.
func TestContains(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()

		for _, name := range []string{"100% Cotton", "100 Percent"} {
			require.NoError(
				t,
				db.Users.Insert(ctx, &fixture.User{Name: name, Email: name + "@example.com"}),
			)
		}

		term := "100%" // from a request

		got, err := db.Users.Where(ant.Contains(&Users.Name, term)).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"100% Cotton"}, fixture.Names(got))

		got, err = db.Users.Where(ant.Like(&Users.Name, "%"+term+"%")).All(ctx)
		require.NoError(t, err)

		require.ElementsMatch(
			t,
			[]string{"100 Percent", "100% Cotton"},
			fixture.Names(got),
			"Like reads % as any text",
		)

		got, err = db.Users.Where(ant.IStartsWith(&Users.Name, "100% c")).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"100% Cotton"}, fixture.Names(got))
	})
}
