package value_handling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// A NULL read into a plain field fails, and ant wraps the database/sql scan
// error with the model and field and the fix, keeping the original error.
func TestConformanceScanErrorWrapsModelAndField(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		_, err := ant.Raw[fixture.User](app, "SELECT NULL AS name").All(ctx)
		require.Error(t, err)

		require.Contains(
			t,
			err.Error(),
			"User.Name",
			"the wrapped error must name the model and field",
		)

		require.Contains(
			t,
			err.Error(),
			"string",
			"the wrapped error must name the field's type",
		)

		require.Contains(
			t,
			err.Error(),
			"*string or sql.Null[string]",
			"the wrapped error must name the fix",
		)

		require.Contains(
			t,
			err.Error(),
			"converting NULL to string is unsupported",
			"the wrapped error must keep the original database/sql error",
		)
	})
}
