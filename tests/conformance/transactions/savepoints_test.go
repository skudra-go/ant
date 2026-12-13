package transactions

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceSavepoints(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		err := app.Tx(ctx, func(tx *fixture.AppDB) error {
			require.NoError(t, tx.Users.Insert(ctx, &fixture.User{Name: "kept", Email: "kept@x"}))

			inner := tx.Tx(ctx, func(nested *fixture.AppDB) error {
				require.NoError(
					t,
					nested.Users.Insert(ctx, &fixture.User{Name: "undone", Email: "undone@x"}),
				)

				return sql.ErrNoRows
			})
			require.ErrorIs(t, inner, sql.ErrNoRows)

			return tx.Users.Insert(ctx, &fixture.User{Name: "after", Email: "after@x"})
		})
		require.NoError(t, err)
		found, err := app.Users.OrderBy(&fixture.Users.Name).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"after", "kept"}, fixture.Names(found))
	})
}

// ReadOnly on a nested Tx holds on a database that can change it inside a
// transaction, and is refused on one that cannot, rather than dropped.
func TestConformanceNestedReadOnly(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		err := app.Tx(ctx, func(tx *fixture.AppDB) error {
			return tx.Tx(
				ctx,
				func(nested *fixture.AppDB) error {
					return nested.Users.Insert(
						ctx,
						&fixture.User{Name: "nested", Email: "nested@x"},
					)
				},
				ant.ReadOnly(),
			)
		})

		if fixture.Has(target, dialect.ReadOnlyInTx) {
			require.ErrorContains(t, err, "read-only")
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
			require.ErrorContains(t, err, target.Dialect.Name())
		}

		found, err := app.Users.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, found, "nothing was written")
	})
}
