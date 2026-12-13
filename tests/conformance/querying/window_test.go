package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceWindows(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)

		type row struct {
			Name     string
			Position int64
		}

		R := ant.Fields[row]()
		got, err := ant.Project[row](
			app.Users.OrderBy(&fixture.Users.Name),
			ant.Into(&R.Name, &fixture.Users.Name),
			ant.IntoExpr(
				&R.Position,
				ant.RowNumber().Over(ant.OrderedBy(ant.Col(&fixture.Users.Age).Asc())),
			),
		).All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []row{{"alice", 2}, {"bob", 1}, {"carol", 3}}, got)
	})
}
