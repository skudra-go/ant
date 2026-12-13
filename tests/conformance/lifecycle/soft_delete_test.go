package lifecycle

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// A soft delete and a restore are updates: they move the version on and stamp
// UpdatedAt, tracked or in bulk, so a copy loaded before either cannot save
// into the row.
func TestConformanceSoftDeleteMovesVersion(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
		db := fixture.OpenEmps(t, target, &now)

		require.NoError(
			t,
			db.Emps.InsertOnly(ctx, &fixture.Emp{ID: 1, Name: "a"}, &fixture.Emp{ID: 2, Name: "b"}),
		)

		stored := func(id int64) *fixture.Emp {
			e, err := db.Emps.NoTracking().
				WithDeleted().
				Where(ant.Eq(&fixture.Emps.ID, id)).
				First(ctx)
			require.NoError(t, err)

			return e
		}

		var conflict *ant.ConcurrencyError

		steps := []struct {
			name  string
			id    int64
			write func() error
		}{
			{"tracked Remove", 1, func() error {
				one := ant.Session(db)

				e, err := one.Emps.Find(ctx, int64(1))
				if err != nil {
					return err
				}

				if err := ant.Remove(ctx, one, e); err != nil {
					return err
				}

				return one.SaveChanges(ctx)
			}},
			{"Restore", 1, func() error {
				_, err := db.Emps.Where(ant.Eq(&fixture.Emps.ID, int64(1))).Restore(ctx)

				return err
			}},
			{"bulk Delete", 2, func() error {
				_, err := db.Emps.Where(ant.Eq(&fixture.Emps.ID, int64(2))).Delete(ctx)

				return err
			}},
			{"DeleteByID", 1, func() error { return db.Emps.DeleteByID(ctx, int64(1)) }},
		}

		for _, step := range steps {
			stale := ant.Session(db)
			copyOf, err := stale.Emps.WithDeleted().
				Where(ant.Eq(&fixture.Emps.ID, step.id)).
				First(ctx)
			require.NoError(t, err)

			before := stored(step.id).Version
			now = now.Add(time.Hour)

			require.NoError(t, step.write(), step.name)

			after := stored(step.id)
			require.Equal(t, before+1, after.Version, "%s moves the version on", step.name)
			require.Equal(t, now, after.UpdatedAt.UTC(), "%s stamps UpdatedAt", step.name)

			copyOf.Name = "stale"

			require.ErrorAs(
				t,
				stale.SaveChanges(ctx),
				&conflict,
				"%s: a stale copy saved",
				step.name,
			)
		}
	})
}
