package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type ensureCreatedTxWidget struct {
	ant.Base
	Name string
}

type ensureCreatedTxDB struct {
	ant.Context
	Widgets ant.Table[ensureCreatedTxWidget]
}

// EnsureCreated must introspect through the same transaction handle the DDL
// ran on. Reading the schema from the pool while a transaction has created the
// table but not committed it cannot see it, so a second EnsureCreated issues
// CREATE TABLE again and fails with duplicate relation (PostgreSQL 42P07).
// The observing executor returns exec.Rows, which cannot satisfy
// schema.Querier; the concrete physical handle selected from the transaction
// state preserves the binding (#423 review, H1).
func TestEnsureCreatedTwiceInTransaction(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[ensureCreatedTxDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		// Start from a known state so the first call really creates the table
		// inside the transaction instead of relying on a prior committed run.
		_, err = ant.Raw[any](db, `DROP TABLE IF EXISTS ensure_created_tx_widgets`).Exec(ctx)
		require.NoError(t, err)

		err = db.Tx(ctx, func(tx *ensureCreatedTxDB) error {
			if err := tx.EnsureCreated(ctx); err != nil {
				return err
			}

			return tx.EnsureCreated(ctx)
		})
		require.NoError(t, err)

		// The table is committed and usable after the transaction.
		n, err := ant.Raw[int](db, `SELECT count(*) FROM ensure_created_tx_widgets`).First(ctx)
		require.NoError(t, err)
		require.Equal(t, 0, *n)
	})
}
