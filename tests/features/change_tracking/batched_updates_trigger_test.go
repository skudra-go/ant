package change_tracking

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Depot is one of a user's addresses, and only one is the default: a trigger
// clears the others when another becomes it.
type Depot struct {
	ID        int64
	City      string
	Main      bool
	UpdatedAt time.Time
}

// Depots is Depot's probe.
var Depots = ant.Fields[Depot]()

// Parcel is sent from a depot, and returned to one.
type Parcel struct {
	ID       int64
	DepotID  int64
	Depot    *Depot
	ReturnID *int64
	Return   *Depot
}

// DepotDB holds them.
type DepotDB struct {
	ant.Context
	Depots  ant.Table[Depot]
	Parcels ant.Table[Parcel]
}

const oneMainDepot = `
	CREATE FUNCTION one_main_depot() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		IF NEW.main AND NOT OLD.main THEN
			UPDATE depots SET main = false WHERE main AND id <> NEW.id;
		END IF;

		RETURN NEW;
	END $$;

	CREATE TRIGGER one_main_depot BEFORE UPDATE ON depots
	FOR EACH ROW EXECUTE FUNCTION one_main_depot()`

// saves counts what a context tells of its saves.
type saves struct{ asked, saving, saved, failed int }

func (s *saves) SavingChanges(context.Context, []ant.Change) error {
	s.asked++

	return nil
}

func (*saves) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, nil
}

func (*saves) After(context.Context, *ant.Statement, ant.Outcome) {}

// A BEFORE trigger that writes to another row of the same save makes PostgreSQL
// refuse the UPDATE they share. The save then writes each row by itself, and is
// still one save to everything that watches it.
func TestATriggerThatWritesToAnotherRowOfTheSave(t *testing.T) {
	reason := "only PostgreSQL refuses an UPDATE for what its trigger did"

	fixture.Postgres(t, reason, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		told, seen := &saves{}, &updates{}

		root := fixture.Open[DepotDB](
			t,
			target,
			ant.WithInterceptor(told),
			ant.WithInterceptor(seen),
			ant.WithEvents(ant.Events{
				Saving:     func(context.Context, []ant.Change) { told.saving++ },
				Saved:      func(context.Context, []ant.Change) { told.saved++ },
				SaveFailed: func(context.Context, error) { told.failed++ },
			}),
		)
		require.NoError(t, root.EnsureCreated(ctx))

		_, err := root.DB().ExecContext(ctx, oneMainDepot)
		require.NoError(t, err)

		require.NoError(
			t,
			root.Depots.Insert(ctx, &Depot{City: "Riga"}, &Depot{City: "Cēsis", Main: true}),
		)

		// load returns both depots in a session of their own.
		load := func(t *testing.T) (*DepotDB, []*Depot) {
			t.Helper()

			db := ant.Session(root)
			depots, err := db.Depots.OrderBy(&Depots.ID).All(ctx)
			require.NoError(t, err)
			require.Len(t, depots, 2)

			*told = saves{}

			seen.taken()

			return db, depots
		}

		// swap makes the first depot the main one, whose trigger writes to the
		// second before the statement reaches it.
		swap := func(depots []*Depot) { depots[0].Main, depots[1].Main = true, false }

		// swapped checks the rows against the entities, and puts them back.
		swapped := func(t *testing.T, depots []*Depot) {
			t.Helper()

			stored, err := root.Depots.OrderBy(&Depots.ID).All(ctx)
			require.NoError(t, err)

			for i, main := range []bool{true, false} {
				require.Equal(t, main, stored[i].Main)

				require.WithinDuration(
					t,
					depots[i].UpdatedAt,
					stored[i].UpdatedAt,
					time.Millisecond,
				)
			}

			for i, main := range []bool{false, true} {
				_, err := root.Depots.Where(ant.Eq(&Depots.ID, depots[i].ID)).
					Update(ctx, ant.Set(&Depots.Main, main))
				require.NoError(t, err)
			}
		}

		t.Run("each row is written by itself", func(t *testing.T) {
			db, depots := load(t)
			before := depots[0].UpdatedAt
			swap(depots)

			require.NoError(t, db.SaveChanges(ctx))
			require.Equal(t, 3, seen.taken(), "one for both, which failed, and one for each")
			require.Equal(t, saves{asked: 1, saving: 1, saved: 1}, *told)
			require.True(t, depots[0].UpdatedAt.After(before), "stamped again")
			require.False(t, fixture.HasChanges(t, db))
			swapped(t, depots)
		})

		t.Run("in a transaction, which stays usable", func(t *testing.T) {
			db, depots := load(t)

			require.NoError(t, db.Tx(ctx, func(tx *DepotDB) error {
				if err := tx.Parcels.Insert(ctx, &Parcel{DepotID: depots[0].ID}); err != nil {
					return err
				}

				swap(depots)

				return tx.SaveChanges(ctx)
			}))

			n, err := root.Parcels.Query().Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n, "what the transaction wrote before is kept")
			swapped(t, depots)
		})

		// With no savepoint to go back to, the save can't be run again, and says so.
		t.Run("in a transaction that is all or nothing", func(t *testing.T) {
			db, depots := load(t)
			swap(depots)

			err := db.Tx(
				ctx,
				func(tx *DepotDB) error {
					return tx.SaveChanges(ctx)
				},
				ant.AllOrNothing(),
			)
			require.Equal(t, "27000", ant.SQLState(err))
			require.ErrorContains(t, err, "without ant.AllOrNothing")
			require.True(t, fixture.HasChanges(t, db))

			require.NoError(t, db.SaveChanges(ctx))
			swapped(t, depots)
		})

		t.Run("with rows inserted in the same save", func(t *testing.T) {
			db, depots := load(t)
			swap(depots)

			parcel := &Parcel{Depot: depots[1]}
			require.NoError(t, ant.Add(ctx, db, parcel))
			require.NoError(t, db.SaveChanges(ctx))
			require.NotZero(t, parcel.ID)

			found, err := root.Parcels.Find(ctx, parcel.ID)
			require.NoError(t, err)
			require.Equal(t, depots[1].ID, found.DepotID)
			swapped(t, depots)
		})

		t.Run("changed parents of an insert", func(t *testing.T) {
			db, depots := load(t)
			swap(depots)

			parcel := &Parcel{Depot: depots[0], Return: depots[1]}
			require.NoError(t, db.Parcels.Insert(ctx, parcel))
			require.Equal(t, 3, seen.taken())
			require.Equal(t, saves{asked: 1, saving: 1, saved: 1}, *told)
			require.False(t, fixture.HasChanges(t, db))

			found, err := root.Parcels.Find(ctx, parcel.ID)
			require.NoError(t, err)
			require.Equal(t, depots[1].ID, *found.ReturnID)
			swapped(t, depots)
		})

		// The trigger of a row that writes to that row itself fails however the
		// row is written, and that failure is the save's.
		t.Run("a trigger that fails for one row too", func(t *testing.T) {
			_, err := root.DB().ExecContext(ctx, `
				CREATE FUNCTION touch_itself() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					IF NEW.city = 'itself' THEN
						UPDATE depots SET main = main WHERE id = NEW.id;
					END IF;

					RETURN NEW;
				END $$;

				CREATE TRIGGER touch_itself BEFORE UPDATE ON depots
				FOR EACH ROW EXECUTE FUNCTION touch_itself()`)
			require.NoError(t, err)

			db, depots := load(t)
			before := depots[1].UpdatedAt
			depots[0].City, depots[1].City = "Valka", "itself"

			err = db.SaveChanges(ctx)
			require.Equal(t, "27000", ant.SQLState(err))
			require.Equal(t, saves{asked: 1, saving: 1, failed: 1}, *told)
			require.Equal(t, before, depots[1].UpdatedAt, "the stamp is taken back")
			require.True(t, fixture.HasChanges(t, db))

			stored, err := root.Depots.OrderBy(&Depots.ID).All(ctx)
			require.NoError(t, err)
			require.Equal(t, "Riga", stored[0].City, "the save is all or nothing")
		})
	})
}
