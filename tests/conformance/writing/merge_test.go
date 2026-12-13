package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceMerge(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		source := ant.Values(app, fixture.Wanted{Name: "alice", Rank: 41})
		merge := ant.Merge(&app.Users, source, ant.EqCol(&fixture.Users.Name, &fixture.Wanteds.Name)).
			WhenMatched(ant.SetExpr(&fixture.Users.Age, ant.Col(&fixture.Wanteds.Rank)))
		changed, err := merge.Exec(ctx)

		if !fixture.Has(target, dialect.Merge) {
			require.ErrorIs(t, err, ant.ErrUnsupported)

			return
		}

		if target.Name == "postgres" {
			version, err := ant.Raw[int](
				app,
				"SELECT current_setting('server_version_num')::int",
			).First(ctx)
			require.NoError(t, err)

			if *version < 150000 {
				t.Skip("MERGE needs PostgreSQL 15")
			}
		}

		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		alice, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, "alice")).First(ctx)
		require.NoError(t, err)
		require.Equal(t, 41, alice.Age)

		// An inserted row gets its timestamps, as from Insert.
		_, err = ant.Merge(&app.Users, ant.Values(app, fixture.Wanted{Name: "dora", Rank: 22}), ant.EqCol(&fixture.Users.Name, &fixture.Wanteds.Name)).
			WhenNotMatched(
				ant.Into(&fixture.Users.Name, &fixture.Wanteds.Name),
				ant.Into(&fixture.Users.Email, &fixture.Wanteds.Name),
				ant.Into(&fixture.Users.Age, &fixture.Wanteds.Rank),
			).
			Exec(ctx)
		require.NoError(t, err)

		dora, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, "dora")).First(ctx)
		require.NoError(t, err)
		require.False(t, dora.CreatedAt.IsZero())
		require.True(t, dora.UpdatedAt.Equal(dora.CreatedAt))
	})
}
