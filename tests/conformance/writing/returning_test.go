package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceReturning(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		updated, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).
			UpdateReturning(ctx, ant.Set(&fixture.Users.Age, 26))

		if fixture.Has(target, dialect.ReturningUpdate) {
			require.NoError(t, err)
			require.Equal(t, 26, updated[0].Age)
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
		}

		removed, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).DeleteReturning(ctx)

		if fixture.Has(target, dialect.ReturningDelete) {
			require.NoError(t, err)
			require.Equal(t, "bob", removed[0].Name)
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
		}
	})
}
