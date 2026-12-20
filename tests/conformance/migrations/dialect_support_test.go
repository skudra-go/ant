package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/schema"
	"github.com/skudra-go/ant/schema/schematest"
)

// lacking lists what each database's migrations leave out, which schematest
// then checks the DDL refuses, or, for Ignores, leaves out without a word.
var lacking = map[string][]schematest.Option{
	"sqlite":    {schematest.Lacks(schematest.Sequences), schematest.Ignores(schematest.Comments)},
	"mysql":     {schematest.Lacks(schematest.Sequences, schematest.PartialIndexes)},
	"sqlserver": {schematest.Lacks(schematest.ExpressionIndexes, schematest.IdentityChanges)},
	"mariadb": {
		schematest.Lacks(
			schematest.Sequences,
			schematest.PartialIndexes,
			schematest.ExpressionIndexes,
		),
	},
}

// Every database's migration support passes the same checks that a dialect of
// a project's own would run: each change a model goes through is written,
// applied to rows, and read back with nothing for drift to report.
func TestMigrationSupport(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		m, err := schema.Of(target.Dialect)
		require.NoError(t, err)

		schematest.Run(t, m, target.DB, lacking[target.Name]...)
	})
}
