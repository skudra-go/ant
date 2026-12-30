package transactions

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// invalidating is a library's wrapper around any application's context: it runs
// work in a transaction and, once that has committed, drops the keys it changed
// from a cache.
type invalidating[T any, DB interface {
	*T
	ant.Handle
}] struct {
	db      DB
	dropped []string
}

func (w *invalidating[T, DB]) exec(
	ctx context.Context,
	f func(tx *T) error,
	keys ...string,
) error {
	if err := ant.ContextOf(w.db).Tx(ctx, f); err != nil {
		return err
	}

	w.dropped = append(w.dropped, keys...)

	return nil
}

// ContextOf gives a library that knows only ant.Handle the methods of the context
// an application embeds.
func TestContextOf(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		cache := &invalidating[fixture.AppDB, *fixture.AppDB]{
			db: fixture.Open[fixture.AppDB](t, target),
		}

		require.NoError(t, cache.exec(
			ctx,
			func(tx *fixture.AppDB) error {
				return tx.Users.Insert(ctx, user("kept"))
			},
			"users",
		))

		failed := errors.New("no")

		require.ErrorIs(
			t,
			cache.exec(
				ctx,
				func(tx *fixture.AppDB) error {
					if err := tx.Users.Insert(ctx, user("undone")); err != nil {
						return err
					}

					return failed
				},
				"more",
			),
			failed,
		)

		require.Equal(t, []string{"users"}, cache.dropped)

		n, err := cache.db.Users.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		require.Same(t, &cache.db.Context, ant.ContextOf(cache.db))
		require.Nil(t, ant.ContextOf(nil))
	})
}
