package transactions

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Close on a context made from another closed the pool that the whole program
// uses, so a deferred Close of a request's session broke the next request
// (#562).
func TestConformanceCloseLeavesASharedPoolOpen(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		root := fixture.OpenAndSeed(t, target)

		pool, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		require.NoError(t, err)

		replica, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		require.NoError(t, err)

		db, err := ant.Wrap[fixture.AppDB](target.Dialect, pool, ant.WithReplicas(replica))
		require.NoError(t, err)

		alive := func(t *testing.T) {
			t.Helper()

			n, err := db.Users.Count(ant.OnPrimary(ctx))
			require.NoError(t, err)
			require.EqualValues(t, 3, n)
			require.NoError(t, replica.PingContext(ctx))
		}

		t.Run("a session, and one made from it", func(t *testing.T) {
			s := ant.Session(db)
			nested := ant.Session(s)
			require.NoError(t, nested.Close())
			require.NoError(t, s.Close())
			alive(t)

			_, err := s.Users.Count(ctx)
			require.NoError(t, err, "the session still works")
		})

		t.Run("a transaction from Begin", func(t *testing.T) {
			tx, err := ant.Begin(ctx, db)
			require.NoError(t, err)

			defer tx.Rollback()

			inner, err := ant.Begin(ctx, tx)
			require.NoError(t, err)
			require.NoError(t, inner.Close())
			require.NoError(t, inner.Commit())

			require.NoError(t, tx.Close())

			n, err := tx.Users.Where(ant.Eq(&fixture.Users.Name, "alice")).
				Update(ctx, ant.Set(&fixture.Users.Age, 77))
			require.NoError(t, err, "Close does not end the transaction")
			require.EqualValues(t, 1, n)
			require.NoError(t, tx.Commit())
			require.NoError(t, tx.Close())
			alive(t)
		})

		t.Run("inside Tx", func(t *testing.T) {
			require.NoError(
				t,
				db.Tx(ctx, func(tx *fixture.AppDB) error { return tx.Close() }),
			)

			alive(t)
		})

		t.Run("UseTx, UseConn and Diagnose", func(t *testing.T) {
			raw, err := pool.BeginTx(ctx, nil)
			require.NoError(t, err)

			joined, err := ant.UseTx(db, raw)
			require.NoError(t, err)
			require.NoError(t, joined.Close())
			require.NoError(t, raw.Rollback())

			conn, err := pool.Conn(ctx)
			require.NoError(t, err)

			on, err := ant.UseConn(db, conn)
			require.NoError(t, err)
			require.NoError(t, on.Close())
			require.NoError(t, conn.Close())

			require.NoError(t, ant.Diagnose(db, ant.Diagnostics{}).Close())
			alive(t)
		})

		t.Run("the context from Wrap closes its pools", func(t *testing.T) {
			require.NoError(t, db.Close())
			require.Error(t, pool.PingContext(ctx))
			require.Error(t, replica.PingContext(ctx))

			_, err := root.Users.Count(ctx)
			require.NoError(t, err, "another pool is another's")
		})

		t.Run("a context never opened", func(t *testing.T) {
			require.NoError(t, new(fixture.AppDB).Close())
		})
	})
}
