package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// SQL Server reported these data exceptions with numbers ant's number table
// did not map, so KindOf called them KindInternal and a handler answered 500
// for the caller's own bad value (#450). The class-22 codes are the ones
// PostgreSQL gives, so they classify KindInvalid.
func TestSQLServerDataExceptionKind(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, `
CREATE TABLE sqlserver_kind_codes (
	id INT PRIMARY KEY,
	code VARCHAR(3) NOT NULL,
	n INT NOT NULL,
	d DATETIME NOT NULL
)`)
		require.NoError(t, err)

		db, err := ant.Open[sqlserverKindDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		cases := []struct {
			name  string
			sql   string
			state string
		}{
			{
				name:  "divide by zero",
				sql:   `SELECT 1 / 0`,
				state: "22012",
			},
			{
				name:  "varchar to int",
				sql:   `INSERT INTO sqlserver_kind_codes (id, code, n, d) VALUES (1, 'ab', 'abc', '2020-01-01')`,
				state: "22018",
			},
			{
				name:  "date out of range",
				sql:   `INSERT INTO sqlserver_kind_codes (id, code, n, d) VALUES (2, 'ab', 1, '0001-01-01')`,
				state: "22008",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, execErr := ant.Raw[any](db, tc.sql).Exec(ctx)
				require.Error(t, execErr)
				require.Equal(t, tc.state, ant.SQLState(execErr))
				require.Equal(t, ant.KindInvalid, ant.KindOf(execErr))
			})
		}
	})
}

type sqlserverKindDB struct {
	ant.Context
}
