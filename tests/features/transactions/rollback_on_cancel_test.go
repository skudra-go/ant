package transactions

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// WithRollbackOnCancel has MySQL and MariaDB undo a write whose context ends while
// it runs, as the other databases do by themselves. It takes a transaction, which
// a write whose context cannot end goes without.
func TestRollbackOnCancel(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		var statements []string

		db := fixture.Open[fixture.AppDB](
			t,
			target,
			ant.WithRollbackOnCancel(),
			ant.WithInterceptor(recorder{&statements}),
		)
		alice, _, _ := fixture.Seed(t, db)

		rename := func(ctx context.Context) []string {
			statements = nil

			n, err := db.Users.Where(ant.Eq(&Users.ID, alice.ID)).
				Update(ctx, ant.Inc(&Users.Age, 1))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			return statements
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		if target.Name == "mysql" || target.Name == "mariadb" {
			got := rename(ctx)
			require.Len(t, got, 3)
			require.Equal(t, "BEGIN", got[0])
			require.Equal(t, "COMMIT", got[2])
		} else {
			require.Len(t, rename(ctx), 1)
		}

		require.Len(t, rename(context.Background()), 1)

		// A write in a transaction is rolled back with it, and gets none of its own.
		var inTx []string

		err := db.Tx(ctx, func(tx *fixture.AppDB) error {
			statements = nil

			_, err := tx.Users.Where(ant.Eq(&Users.ID, alice.ID)).
				Update(ctx, ant.Inc(&Users.Age, 1))

			inTx = statements

			return err
		})
		require.NoError(t, err)
		require.Len(t, inTx, 1)

		begun, err := ant.Begin(ctx, db)
		require.NoError(t, err)

		statements = nil

		_, err = begun.Users.Where(ant.Eq(&Users.ID, alice.ID)).
			Update(ctx, ant.Inc(&Users.Age, 1))
		require.NoError(t, err)
		require.Len(t, statements, 1)
		require.NoError(t, begun.Commit())

		db = fixture.Open[fixture.AppDB](
			t,
			target,
			ant.WithRollbackOnCancel(),
			ant.WithoutAutoTx(),
			ant.WithInterceptor(recorder{&statements}),
		)

		require.Len(t, rename(ctx), 1)
	})
}

// recorder keeps the statements that run.
type recorder struct{ statements *[]string }

func (r recorder) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	*r.statements = append(*r.statements, s.SQL)

	return ctx, nil
}

func (recorder) After(context.Context, *ant.Statement, ant.Outcome) {}
