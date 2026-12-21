package schema_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/schema"
)

// A MySQL migration commits each statement that changes a table as it runs, so
// it cannot run in a transaction. A file that fails partway has already applied
// the statements before it, and repair clears the failed run so up starts the
// file again. The header must therefore send the author to baseline after a
// hand fix, and to repair only after removing what already ran (#479).
func TestScriptNoTransactionHeaderSendsToBaseline(t *testing.T) {
	d, err := schema.Of(mysql.Dialect)
	require.NoError(t, err)

	table := users()
	table.Uniques = nil // MySQL has no unique key on a text column

	plan, err := schema.Diff(nil, &schema.Schema{Tables: []*schema.Table{table}})
	require.NoError(t, err)

	text, err := schema.Script(d, plan)
	require.NoError(t, err)
	require.Contains(t, text, schema.NoTransaction)
	require.Contains(t, text, "the statements before the failing one stay applied")
	require.Contains(t, text, "finish it by hand and run baseline for this version")
	require.Contains(t, text, "remove what ran and run repair")
	require.NotContains(t, text, "finish it by hand, then run repair")
}
