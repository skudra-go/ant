package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// MySQL and MariaDB report data exceptions with driver numbers whose SQLSTATE
// ant's number table did not map, so KindOf called them KindInternal and a
// handler answered 500 for the caller's own bad value (#449, #472).
func TestMySQLDataExceptionKind(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, `
CREATE TABLE mysql_kind_codes (
	id INT PRIMARY KEY,
	code VARCHAR(3) NOT NULL,
	n TINYINT NOT NULL,
	d DATE NOT NULL,
	status ENUM('active', 'paused') NOT NULL DEFAULT 'active'
)`)
		require.NoError(t, err)

		db, err := ant.Wrap[mysqlKindDB](target.Dialect, target.DB)
		require.NoError(t, err)

		// Keep the inserts on the session where strict mode makes bad values errors.
		tx, err := ant.Begin(ctx, db)
		require.NoError(t, err)

		defer tx.Rollback()

		_, err = ant.Raw[any](tx,
			`SET SESSION sql_mode = 'STRICT_TRANS_TABLES,NO_ENGINE_SUBSTITUTION'`).Exec(ctx)
		require.NoError(t, err)

		cases := []struct {
			name  string
			sql   string
			state string
		}{
			{
				name:  "data too long",
				sql:   `INSERT INTO mysql_kind_codes (id, code, n, d) VALUES (1, 'abcdef', 1, '2020-01-01')`,
				state: "22001",
			},
			{
				name:  "out of range",
				sql:   `INSERT INTO mysql_kind_codes (id, code, n, d) VALUES (2, 'ab', 999, '2020-01-01')`,
				state: "22003",
			},
			{
				name:  "invalid date",
				sql:   `INSERT INTO mysql_kind_codes (id, code, n, d) VALUES (3, 'ab', 1, 'not-a-date')`,
				state: "22007",
			},
			{
				name: "invalid enum",
				sql: `INSERT INTO mysql_kind_codes (id, code, n, d, status)
					VALUES (4, 'ab', 1, '2020-01-01', 'trial')`,
				state: "22001",
			},
			{
				name:  "text for integer",
				sql:   `INSERT INTO mysql_kind_codes (id, code, n, d) VALUES (5, 'ab', 'three', '2020-01-01')`,
				state: "22P02",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, execErr := ant.Raw[any](tx, tc.sql).Exec(ctx)
				require.Error(t, execErr)
				require.Equal(t, ant.KindInvalid, ant.KindOf(execErr))
				require.Equal(t, tc.state, ant.SQLState(execErr))
			})
		}
	})
}

// A lock wait timeout tells the handler to retry, but does not trigger
// automatic transaction retries (#472).
func TestMySQLLockWaitTimeoutKind(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(
			ctx,
			`CREATE TABLE locked_rows (id INT PRIMARY KEY) ENGINE=InnoDB`,
		)
		require.NoError(t, err)

		holder, err := target.DB.BeginTx(ctx, nil)
		require.NoError(t, err)

		defer holder.Rollback()

		const insert = `INSERT INTO locked_rows (id) VALUES (1)`

		_, err = holder.ExecContext(ctx, insert)
		require.NoError(t, err)

		db, err := ant.Wrap[mysqlKindDB](target.Dialect, target.DB)
		require.NoError(t, err)

		waiter, err := ant.Begin(ctx, db)
		require.NoError(t, err)

		defer waiter.Rollback()

		_, err = ant.Raw[any](waiter, `SET SESSION innodb_lock_wait_timeout = 1`).Exec(ctx)
		require.NoError(t, err)

		_, err = ant.Raw[any](waiter, insert).Exec(ctx)
		require.Error(t, err)
		require.Equal(t, ant.KindRetry, ant.KindOf(err))
		require.Equal(t, "55P03", ant.SQLState(err))
		require.False(t, ant.IsRetryable(err))
	})
}

type mysqlKindDB struct {
	ant.Context
}
