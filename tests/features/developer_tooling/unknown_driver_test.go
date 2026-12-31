package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/sqlite"
)

// otherDriver is a dialect whose driver the program does not import.
type otherDriver struct{ dialect.Dialect }

func (otherDriver) DriverName() string { return "sqlite_missing" }

// ant.Open uses one driver name per dialect. Without that driver, the error names it,
// what is registered, and how to use another.
func TestUnknownDriver(t *testing.T) {
	type emptyDB struct{ ant.Context }

	_, err := ant.Open[emptyDB](t.Context(), otherDriver{sqlite.Dialect}, "file::memory:")
	require.ErrorContains(t, err, `sql: unknown driver "sqlite_missing"`)
	require.ErrorContains(t, err, `ant.Open uses the driver named "sqlite_missing"`)
	require.ErrorContains(t, err, "registered are ")
	require.ErrorContains(t, err, "sqlite")
	require.ErrorContains(t, err, "ant.Wrap")
	require.ErrorContains(t, err, "migrate.Config.Connect")
}
