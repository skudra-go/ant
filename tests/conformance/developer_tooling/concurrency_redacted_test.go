package developer_tooling

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// A row that changed or went away under a tracked copy names it by key in the
// ConcurrencyError, but a key marked Sensitive must not reach the error text,
// which ends up in the same logs as the values (#740).
func TestConformanceConcurrencyErrorRedactsSensitiveKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[NotFoundDB](ctx, target.Dialect, target.DSN, ant.WithTracking(true))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(
			t,
			db.Invites.Insert(ctx, &Invite{Token: "secret-1", Email: "a@example.com"}),
		)

		s := ant.Session(db, ant.WithTracking(true))
		inv, err := s.Invites.Find(ctx, "secret-1")
		require.NoError(t, err)

		_, err = db.Invites.Where(ant.Eq(&Invites.Token, "secret-1")).Delete(ctx)
		require.NoError(t, err)

		inv.Email = "b@example.com"

		err = s.SaveChanges(ctx)
		require.ErrorIs(t, err, ant.ErrConcurrency)

		ce, ok := errors.AsType[*ant.ConcurrencyError](err)
		require.True(t, ok)
		require.NotContains(t, err.Error(), "secret-1", "the error leaks the sensitive key")
		require.Contains(t, err.Error(), "[redacted]")
		require.Equal(t, "Invite", ce.Model)
		require.Equal(t, "secret-1", ce.Key)
	})
}
