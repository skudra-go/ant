package transactions

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// frameworkTx is a transaction handle as a framework hands one to other
// libraries: it runs statements in its transaction, but is not a *sql.Tx and
// has no Commit or Rollback (#370).
type frameworkTx struct {
	tx *sql.Tx
}

func (f frameworkTx) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	return f.tx.ExecContext(ctx, query, args...)
}

func (f frameworkTx) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (*sql.Rows, error) {
	return f.tx.QueryContext(ctx, query, args...)
}

// UseExecutor joins a transaction another library started through any handle
// that runs statements in it, as UseTx does for a *sql.Tx: ant's writes stand or
// fall with it, a Tx inside is a savepoint, and its owner ends it (#370).
func TestConformanceUseExecutor(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		count := func(t *testing.T) int64 {
			t.Helper()

			n, err := app.Users.Count(ctx)
			require.NoError(t, err)

			return n
		}

		join := func(t *testing.T) (*sql.Tx, *fixture.AppDB) {
			t.Helper()

			tx, err := app.DB().BeginTx(ctx, nil)
			require.NoError(t, err)

			joined, err := ant.UseExecutor(app, frameworkTx{tx})
			require.NoError(t, err)

			return tx, joined
		}

		t.Run("writes roll back with the owner's transaction", func(t *testing.T) {
			tx, joined := join(t)

			require.NoError(
				t,
				joined.Users.Insert(ctx, &fixture.User{Name: "Ann", Email: "ann@x"}),
			)

			n, err := joined.Users.Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n, "reads see the transaction's own writes")

			require.NoError(t, tx.Rollback())
			require.Zero(t, count(t))
		})

		t.Run("and commit with it", func(t *testing.T) {
			tx, joined := join(t)

			require.NoError(
				t,
				joined.Users.Insert(ctx, &fixture.User{Name: "Bob", Email: "bob@x"}),
			)

			require.NoError(t, tx.Commit())
			require.EqualValues(t, 1, count(t))

			_, err := app.Users.Where(ant.Eq(&fixture.Users.Email, "bob@x")).Delete(ctx)
			require.NoError(t, err)
		})

		t.Run("a Tx inside is a savepoint", func(t *testing.T) {
			tx, joined := join(t)

			errRule := errors.New("rule")

			require.NoError(
				t,
				joined.Users.Insert(ctx, &fixture.User{Name: "Cid", Email: "cid@x"}),
			)

			err := joined.Tx(ctx, func(inner *fixture.AppDB) error {
				require.NoError(
					t,
					inner.Users.Insert(ctx, &fixture.User{Name: "Dee", Email: "dee@x"}),
				)

				return errRule
			})
			require.ErrorIs(t, err, errRule)

			names, err := ant.Pluck(ctx, joined.Users.Query(), &fixture.Users.Name)
			require.NoError(t, err)
			require.Equal(t, []string{"Cid"}, names, "only the savepoint rolled back")

			require.NoError(t, tx.Rollback())
			require.Zero(t, count(t))
		})

		t.Run("its owner ends it, not ant", func(t *testing.T) {
			tx, joined := join(t)

			require.ErrorIs(t, joined.Commit(), ant.ErrUnsupported)
			require.ErrorIs(t, joined.Rollback(), ant.ErrUnsupported)
			require.Nil(t, ant.CurrentTx(joined), "there is no *sql.Tx to share")

			require.NoError(
				t,
				joined.Users.Insert(ctx, &fixture.User{Name: "Eve", Email: "eve@x"}),
				"refusing Commit left the context working",
			)

			require.NoError(t, tx.Rollback())
			require.Zero(t, count(t))
		})

		t.Run("a *sql.Tx joins as UseTx does", func(t *testing.T) {
			tx, err := app.DB().BeginTx(ctx, nil)
			require.NoError(t, err)

			joined, err := ant.UseExecutor(app, tx)
			require.NoError(t, err)
			require.Same(t, tx, ant.CurrentTx(joined))
			require.NoError(t, tx.Rollback())
		})
	})
}

// A handle that does not run statements in one transaction cannot be joined:
// the pool would run each statement on any connection, outside any transaction.
func TestConformanceUseExecutorRefusals(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)

		_, err := ant.UseExecutor(app, nil)
		require.Error(t, err)

		_, err = ant.UseExecutor(app, app.DB())
		require.ErrorIs(t, err, ant.ErrUnsupported)
	})
}
