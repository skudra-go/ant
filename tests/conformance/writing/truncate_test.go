package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Truncate empties a table on every dialect, using DELETE FROM on SQLite
// because SQLite has no TRUNCATE TABLE statement (#378).
func TestTruncateEmptiesTheTable(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ann := fixture.SeedUsers(t, app, "ann", 30)[0]
		ctx := t.Context()

		require.NoError(t, app.Posts.Insert(ctx, &fixture.Post{UserID: ann.ID, Title: "Hello"}))
		require.NoError(t, app.Posts.Truncate(ctx))

		n, err := app.Posts.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, n)

		// Inserting after Truncate still succeeds cleanly.
		require.NoError(t, app.Posts.Insert(ctx, &fixture.Post{UserID: ann.ID, Title: "Again"}))

		n, err = app.Posts.Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(1), n)
	})
}

// Truncate on SQLite runs DELETE FROM rather than TRUNCATE TABLE, so a
// referencing table with ON DELETE CASCADE loses its child rows instead of
// refusing like PostgreSQL, MySQL, MariaDB, and SQL Server.
func TestTruncateWithReferencingTable(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ann := fixture.SeedUsers(t, app, "ann", 30)[0]
		ctx := t.Context()

		require.NoError(t, app.Posts.Insert(ctx, &fixture.Post{UserID: ann.ID, Title: "Hello"}))

		err := app.Users.Truncate(ctx)
		users, countErr := app.Users.Count(ctx)
		require.NoError(t, countErr)

		posts, postCountErr := app.Posts.Count(ctx)
		require.NoError(t, postCountErr)

		if target.Name == "sqlite" {
			require.NoError(t, err)
			require.Zero(t, users)
			require.Zero(t, posts)

			return
		}

		require.Error(t, err)
		require.Equal(t, int64(1), users)
		require.Equal(t, int64(1), posts)
	})
}
