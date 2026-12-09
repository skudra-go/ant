package dialect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/qb"
)

// A cast to an enum type quotes the type's name, which a model may give in any
// case or with spaces, and is left off where an enum is no type of its own.
func TestRenderEnumCast(t *testing.T) {
	stmt := &qb.Select{
		Columns: []qb.Selected{{
			Value: qb.Cast{Value: qb.Param{Value: "loud"}, Type: "Shout Status", Enum: true},
		}},
	}

	for d, want := range map[dialect.Dialect]string{
		postgres.Dialect:  `SELECT CAST($1 AS "Shout Status")`,
		mysql.Dialect:     "SELECT ?",
		mysql.MariaDB:     "SELECT ?",
		sqlite.Dialect:    "SELECT ?",
		sqlserver.Dialect: "SELECT @p1",
	} {
		sql, args, err := d.Render(stmt)
		require.NoError(t, err, d.Name())
		require.Equal(t, want, sql, d.Name())
		require.Equal(t, []any{"loud"}, args, d.Name())
	}

	// Any other cast is written as it is.
	sql, _, err := postgres.Dialect.Render(&qb.Select{
		Columns: []qb.Selected{{
			Value: qb.Cast{Value: qb.Param{Value: 1}, Type: "numeric(10,2)"},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, "SELECT CAST($1 AS numeric(10,2))", sql)
}
