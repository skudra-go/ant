package querying

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type caseValue[V any] struct{ V V }

// caseValues selects a CASE whose results are all bound values, for a user of
// age 1 and one of age 2.
func caseValues[V any](t *testing.T, app *fixture.AppDB, young, old V) []V {
	t.Helper()

	fields := ant.Fields[caseValue[V]]()
	rows, err := ant.Project[caseValue[V]](
		app.Users.OrderBy(&fixture.Users.Age),
		ant.IntoExpr(
			&fields.V,
			ant.Case[V]().When(ant.Lt(&fixture.Users.Age, 2), young).Else(old),
		),
	).All(t.Context())
	require.NoError(t, err)

	out := make([]V, len(rows))

	for i, row := range rows {
		out[i] = row.V
	}

	return out
}

// PostgreSQL takes a parameter with nothing beside it to give it a type as
// text, which no number or bool can be written as (#768).
func TestConformanceCaseOfBoundValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "a", 1, "b", 2)

		one := int64(1)

		require.Equal(t, []int64{1, 0}, caseValues[int64](t, app, 1, 0))
		require.Equal(t, []bool{true, false}, caseValues(t, app, true, false))
		require.Equal(t, []float64{1.5, 0.25}, caseValues(t, app, 1.5, 0.25))
		require.Equal(t, []string{"x", "y"}, caseValues(t, app, "x", "y"))
		require.Equal(t, []*int64{&one, nil}, caseValues(t, app, &one, nil))

		next := ant.Case[int]().When(ant.Lt(&fixture.Users.Age, 2), 10).Else(20)

		_, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 0)).
			Update(ctx, ant.SetExpr(&fixture.Users.Age, next))
		require.NoError(t, err)

		// The database's values, not the tracked users'.
		type age struct{ Age int }

		ages, err := ant.Project[age](
			app.Users.OrderBy(&fixture.Users.Age),
			ant.Into(&ant.Fields[age]().Age, &fixture.Users.Age),
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []age{{10}, {20}}, ages)
	})
}
