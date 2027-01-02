package ant_test

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
)

type Team struct {
	ant.Base
	Name string
}

type Author struct {
	ant.Base
	TeamID int64
	Team   *Team
}

type Article struct {
	ant.Base
	AuthorID int64
	Author   *Author
}

type NestedRelationDB struct {
	ant.Context
	Teams    ant.Table[Team]
	Authors  ant.Table[Author]
	Articles ant.Table[Article]
}

var (
	Teams    = ant.Fields[Team]()
	Authors  = ant.Fields[Author]()
	Articles = ant.Fields[Article]()
)

func nestedDB(t *testing.T) *NestedRelationDB {
	t.Helper()

	pool, err := sql.Open("pgx", "postgres://nobody@127.0.0.1:1/none")
	require.NoError(t, err)

	t.Cleanup(func() { _ = pool.Close() })

	out, err := ant.Wrap[NestedRelationDB](postgres.Dialect, pool)
	require.NoError(t, err)

	return out
}

// Nested relation conditions alias each level by depth so inner correlations
// resolve to the enclosing subquery's alias (#536).
func TestNestedHasOneAliasesByDepth(t *testing.T) {
	db := nestedDB(t)

	t.Run("nested", func(t *testing.T) {
		query := db.Articles.Where(
			ant.HasOne(
				&Articles.Author,
				ant.HasOne(&Authors.Team, ant.Eq(&Teams.Name, "red")),
			),
		)

		text, _, err := query.ToSQL(t.Context())
		require.NoError(t, err)
		require.True(t, strings.Contains(text, `FROM "authors" AS "ant_related_1"`), text)

		require.True(
			t,
			strings.Contains(text, `"ant_related"."id" = "ant_related_1"."team_id"`),
			text,
		)

		require.False(t, strings.Contains(text, `"authors"."team_id"`), text)
	})

	t.Run("single level", func(t *testing.T) {
		query := db.Articles.Where(
			ant.HasOne(&Articles.Author, ant.Eq(&Authors.TeamID, int64(1))),
		)

		text, _, err := query.ToSQL(t.Context())
		require.NoError(t, err)
		require.True(t, strings.Contains(text, `FROM "authors" AS "ant_related"`), text)
		require.False(t, strings.Contains(text, `ant_related_1`), text)
	})
}
