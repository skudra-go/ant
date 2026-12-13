package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceMissingFeatures(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		_, err := app.Users.FullJoinOn[fixture.Post](
			ant.EqCol(&fixture.Users.ID, &fixture.Posts.UserID),
		).
			Select(func(u *fixture.User, p *fixture.Post) string { return u.Name }).
			All(ctx)

		if fixture.Has(target, dialect.FullJoin) {
			require.NoError(t, err)

			return
		}

		require.ErrorIs(t, err, ant.ErrUnsupported)
		require.Contains(t, err.Error(), target.Dialect.Name(), "the error names the database")
	})
}

func TestConformanceErrors(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		err := app.Users.Insert(ctx, &fixture.User{Name: "copy", Email: "alice@example.com"})
		require.Error(t, err)
		require.True(t, ant.IsUniqueViolation(err), "%v", err)

		err = app.Posts.Insert(ctx, &fixture.Post{UserID: 999999, Title: "orphan"})
		require.Error(t, err)
		require.True(t, ant.IsForeignKeyViolation(err), "%v", err)
	})
}
