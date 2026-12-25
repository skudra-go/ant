package change_tracking

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
)

// Hatch is hidden from its own context once it is locked.
type Hatch struct {
	ID   int64
	Name string
}

// Hatches is Hatch's probe.
var Hatches = ant.Fields[Hatch]()

func (Hatch) Configure(b *ant.ModelBuilder[Hatch]) {
	b.Filter("open", func(context.Context) ant.Cond { return ant.Ne(&Hatches.Name, "locked") })
}

type hatchDB struct {
	ant.Context
	Hatches ant.Table[Hatch]
}

// A save names the row that is gone, not one that it moved out of the model's
// filter itself (#701).
func TestConflictNamesTheRowThatIsGone(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		saving, failed := 0, 0

		db, err := ant.Open[hatchDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithEvents(ant.Events{
				Saving:     func(context.Context, []ant.Change) { saving++ },
				SaveFailed: func(context.Context, error) { failed++ },
			}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		deleted := func(t *testing.T, h *Hatch) {
			t.Helper()
			require.NoError(t, db.Hatches.DeleteByID(ctx, h.ID))
		}

		// edited returns three hatches a session is about to lock, of which the
		// second is gone since they were loaded.
		edited := func(t *testing.T, gone func(*testing.T, *Hatch)) (*hatchDB, []*Hatch) {
			t.Helper()

			_, err := db.Hatches.IgnoreFilters().AllRows().Delete(ctx)
			require.NoError(t, err)

			require.NoError(
				t,
				db.Hatches.Insert(ctx, &Hatch{Name: "a"}, &Hatch{Name: "b"}, &Hatch{Name: "c"}),
			)

			s := ant.Session(db)
			hatches, err := s.Hatches.OrderBy(&Hatches.ID).All(ctx)
			require.NoError(t, err)
			require.Len(t, hatches, 3)
			gone(t, hatches[1])

			for _, h := range hatches {
				h.Name = "locked"
			}

			saving, failed = 0, 0

			return s, hatches
		}

		conflicts := func(t *testing.T, err error, gone *Hatch) {
			t.Helper()

			var conflict *ant.ConcurrencyError

			require.ErrorAs(t, err, &conflict)
			require.EqualValues(t, gone.ID, conflict.Key)
			require.Equal(t, 1, saving, "Saving")
			require.Equal(t, 1, failed, "SaveFailed")
		}

		names := func(t *testing.T, h *hatchDB) []string {
			t.Helper()

			out, err := ant.Pluck(
				ctx,
				h.Hatches.IgnoreFilters().OrderBy(&Hatches.ID),
				&Hatches.Name,
			)
			require.NoError(t, err)

			return out
		}

		t.Run("deleted", func(t *testing.T) {
			s, hatches := edited(t, deleted)

			conflicts(t, s.SaveChanges(ctx), hatches[1])
			require.Equal(t, []string{"a", "c"}, names(t, db))

			// The others are still to be saved.
			require.NoError(t, ant.Detach(ctx, s, hatches[1]))
			require.NoError(t, s.SaveChanges(ctx))
			require.Equal(t, []string{"locked", "locked"}, names(t, db))
		})

		t.Run("hidden by another context", func(t *testing.T) {
			s, hatches := edited(t, func(t *testing.T, h *Hatch) {
				t.Helper()

				n, err := db.Hatches.Where(ant.Eq(&Hatches.ID, h.ID)).
					Update(ctx, ant.Set(&Hatches.Name, "locked"))
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			})

			conflicts(t, s.SaveChanges(ctx), hatches[1])
			require.Equal(t, []string{"a", "locked", "c"}, names(t, db))
		})

		t.Run("in a transaction", func(t *testing.T) {
			s, hatches := edited(t, deleted)

			require.NoError(t, s.Tx(ctx, func(tx *hatchDB) error {
				conflicts(t, tx.SaveChanges(ctx), hatches[1])
				require.Equal(t, []string{"a", "c"}, names(t, tx))
				require.NoError(t, ant.Detach(ctx, tx, hatches[1]))

				return tx.SaveChanges(ctx)
			}))

			require.Equal(t, []string{"locked", "locked"}, names(t, db))
		})

		t.Run("with a rollback that fails", func(t *testing.T) {
			// The code is the one of a trigger's refusal, which also calls for a second
			// run when the undo went well.
			refused := &pgconn.PgError{Code: "27000", Message: "refused"}
			seen := &refuseRollback{err: refused}
			other, err := ant.Open[hatchDB](
				ctx,
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(seen),
			)
			require.NoError(t, err)
			t.Cleanup(func() { _ = other.Close() })

			_, hatches := edited(t, deleted)
			s := ant.Session(other)

			for _, h := range hatches {
				h.Name = "open"
				require.NoError(t, ant.Attach(ctx, s, h))
				h.Name = "locked"
			}

			// There is no second run after an undo that failed: the conflict has the
			// rollback's error beside it, and no key where rows share an UPDATE.
			check := func(err error) {
				t.Helper()

				var conflict *ant.ConcurrencyError

				require.ErrorAs(t, err, &conflict)
				require.ErrorIs(t, err, refused)

				if dialect.SyntaxOf(target.Dialect).UpdateFrom {
					require.Nil(t, conflict.Key)
					require.Equal(t, 1, seen.updates)
				}

				seen.updates = 0
			}

			check(s.SaveChanges(ctx))
			require.Equal(t, []string{"a", "c"}, names(t, db))

			_ = s.Tx(ctx, func(tx *hatchDB) error {
				err := tx.SaveChanges(ctx)
				check(err)

				return err
			})

			require.Equal(t, []string{"a", "c"}, names(t, db))
		})
	})
}

// refuseRollback fails every ROLLBACK with its error, and counts the UPDATEs.
type refuseRollback struct {
	err     error
	updates int
}

func (r *refuseRollback) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	switch {
	case strings.HasPrefix(s.SQL, "ROLLBACK"):
		return ctx, r.err
	case strings.HasPrefix(s.SQL, "UPDATE"):
		r.updates++
	}

	return ctx, nil
}

func (*refuseRollback) After(context.Context, *ant.Statement, ant.Outcome) {}
