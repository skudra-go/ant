package developer_tooling

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Outcome.Rows tells an interceptor how many rows a statement changed or the
// caller read, and says when a statement has no count, such as BEGIN.
func TestOutcomeRows(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		rec := &recorder{}
		db := fixture.Open[fixture.AppDB](t, target, ant.WithInterceptor(rec))
		fixture.Seed(t, db)

		only := func(t *testing.T) ant.Outcome {
			t.Helper()

			rec.mu.Lock()
			defer rec.mu.Unlock()

			require.Len(t, rec.done, 1)

			return rec.done[0]
		}

		t.Run("an UPDATE counts the rows it changed", func(t *testing.T) {
			rec.reset()

			_, err := db.Users.Where(ant.Gt(&Users.Age, 18)).Update(ctx, ant.Set(&Users.Age, 50))
			require.NoError(t, err)

			rows, ok := only(t).Rows()
			require.True(t, ok)
			require.EqualValues(t, 2, rows)
		})

		t.Run("an UPDATE that matches nothing counts 0", func(t *testing.T) {
			rec.reset()

			_, err := db.Users.Where(ant.Gt(&Users.Age, 1000)).Update(ctx, ant.Set(&Users.Age, 1))
			require.NoError(t, err)

			rows, ok := only(t).Rows()
			require.True(t, ok)
			require.EqualValues(t, 0, rows)
		})

		t.Run("a SELECT counts the rows read", func(t *testing.T) {
			rec.reset()

			users, err := db.Users.All(ctx)
			require.NoError(t, err)
			require.Len(t, users, 3)

			rows, ok := only(t).Rows()
			require.True(t, ok)
			require.EqualValues(t, 3, rows)
		})

		t.Run("BEGIN has no count", func(t *testing.T) {
			rec.reset()

			tx, err := ant.Begin(ctx, db)
			require.NoError(t, err)
			require.NoError(t, tx.Rollback())

			rec.mu.Lock()
			defer rec.mu.Unlock()

			require.NotEmpty(t, rec.done)

			for _, o := range rec.done {
				_, ok := o.Rows()
				require.False(t, ok)
			}
		})

		// SQLite keeps the count of its last INSERT, UPDATE or DELETE, and
		// PostgreSQL counts a SELECT run as a command, so only those writes
		// report affected rows.
		t.Run("DDL and a SELECT run with Exec have no count", func(t *testing.T) {
			_, err := db.Users.Where(ant.Gt(&Users.Age, 18)).Update(ctx, ant.Set(&Users.Age, 60))
			require.NoError(t, err)

			rec.reset()

			_, err = ant.Raw[any](db, `CREATE TABLE outcome_rows (x INT)`).Exec(ctx)
			require.NoError(t, err)

			_, err = ant.Raw[any](db, `SELECT name FROM users`).Exec(ctx)
			require.NoError(t, err)

			rec.mu.Lock()
			defer rec.mu.Unlock()

			require.Len(t, rec.done, 2)

			for i, o := range rec.done {
				_, ok := o.Rows()
				require.False(t, ok, rec.sql[i])
			}
		})

		t.Run("a refused statement has no count", func(t *testing.T) {
			first := &recorder{}
			refuser := &recorder{refuse: errors.New("read-only mode")}
			guarded := fixture.Open[fixture.AppDB](
				t,
				target,
				ant.WithInterceptor(first),
				ant.WithInterceptor(refuser),
			)

			_, err := guarded.Users.All(ctx)
			require.ErrorContains(t, err, "read-only mode")
			require.Len(t, first.done, 1)

			_, ok := first.done[0].Rows()
			require.False(t, ok)
		})
	})
}
