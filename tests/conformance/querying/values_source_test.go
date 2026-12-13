package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceValuesSource(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		wanted := ant.Values(
			app,
			fixture.Wanted{Name: "alice", Rank: 1},
			fixture.Wanted{Name: "carol", Rank: 2},
		)

		listed, err := wanted.OrderBy(&fixture.Wanteds.Rank).All(ctx)
		require.NoError(t, err)
		require.Equal(t, "carol", listed[1].Name)

		found, err := ant.JoinSub(app.Users.OrderBy(&fixture.Users.Name), wanted, ant.EqCol(&fixture.Users.Name, &fixture.Wanteds.Name)).
			Select(func(u *fixture.User, w *fixture.Wanted) string { return u.Name }).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice", "carol"}, found)
	})
}
