package transactions

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// SaveChanges in a Tx takes a savepoint, so that the function can go on after a save
// that failed. With AllOrNothing a failed write fails the transaction instead, which
// spares the two statements.
func TestAllOrNothing(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		var statements []string

		db := fixture.Open[fixture.AppDB](t, target, ant.WithInterceptor(recorder{&statements}))
		alice, _, _ := fixture.Seed(t, db)
		ctx := t.Context()

		birthday := func(options ...ant.TxOption) int {
			statements = nil

			err := db.Tx(
				ctx,
				func(tx *fixture.AppDB) error {
					s := ant.Session(tx)

					u, err := s.Users.Find(ctx, alice.ID)
					if err != nil {
						return err
					}

					u.Age++

					return s.SaveChanges(ctx)
				},
				options...,
			)
			require.NoError(t, err)

			return len(statements)
		}

		saved := birthday() - birthday(ant.AllOrNothing())

		// SQL Server has no statement that releases a savepoint.
		if target.Name == "sqlserver" {
			require.Equal(t, 1, saved)
		} else {
			require.Equal(t, 2, saved)
		}

		// The first failure is the transaction's, whatever the function returns.
		err := db.Tx(
			ctx,
			func(tx *fixture.AppDB) error {
				if err := tx.Users.Insert(ctx, user("new")); err != nil {
					return err
				}

				taken := user("taken")
				taken.Email = alice.Email

				require.True(t, ant.IsUniqueViolation(tx.Users.Insert(ctx, taken)))
				require.ErrorIs(t, tx.Users.Insert(ctx, user("later")), ant.ErrTxDone)

				return nil
			},
			ant.AllOrNothing(),
		)
		require.True(t, ant.IsUniqueViolation(err))

		n, err := db.Users.Where(ant.Eq(&Users.Name, "new")).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, n)
	})
}
