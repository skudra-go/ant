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

type Folder struct {
	ID        int64
	ParentID  *int64
	DeletedAt ant.DeletedAt
	Parent    *Folder
	Children  []Folder
}

type FolderDB struct {
	ant.Context
	Folders ant.Table[Folder]
}

var Folders = ant.Fields[Folder]()

// A query that reads from another, as one after Recursive, From or Union does, has no
// deleted row that the other left out, so a Restore of it says so instead of restoring
// nothing (#901).
func TestConformanceRestoreFromALiveSource(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[FolderDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		// The keys are generated: SQL Server's identity column refuses an
		// explicit value.
		top := &Folder{}
		require.NoError(t, db.Folders.Insert(ctx, top))

		middle := &Folder{ParentID: &top.ID}
		require.NoError(t, db.Folders.Insert(ctx, middle))

		bottom := &Folder{ParentID: &middle.ID}
		require.NoError(t, db.Folders.Insert(ctx, bottom))

		all := func() *ant.Query[Folder] {
			return db.Folders.Where(ant.Gt(&Folders.ID, int64(0)))
		}

		deleteAll := func() {
			t.Helper()

			_, err := all().Delete(ctx)
			require.NoError(t, err)
		}

		root := db.Folders.Where(ant.Eq(&Folders.ID, top.ID))
		leaf := db.Folders.Where(ant.Eq(&Folders.ID, bottom.ID))
		down := root.Recursive(&Folders.Children)

		deleteAll()

		for name, q := range map[string]*ant.Query[Folder]{
			"Recursive":         down,
			"RecursiveOne":      leaf.RecursiveOne(&Folders.Parent),
			"Where":             down.Where(ant.Gt(&Folders.ID, top.ID)),
			"Recursive twice":   down.Recursive(&Folders.Children),
			"From":              all().From(down),
			"FromCTE":           all().FromCTE("tree", down),
			"Union":             down.Union(leaf.RecursiveOne(&Folders.Parent)),
			"Intersect":         all().WithDeleted().Intersect(down),
			"Except, left side": down.Except(leaf),
			"From live":         all().From(all()),
			"FromCTE live":      all().FromCTE("live", all()),
			"Union live":        root.Union(leaf),
			"Intersect live":    all().WithDeleted().Intersect(all()),
			"Except live":       all().Except(leaf.WithDeleted()),
			"Union, then From":  all().From(root.Union(leaf)),
		} {
			n, err := q.Restore(ctx)
			require.ErrorContains(t, err, "call WithDeleted on the query", name)
			require.Zero(t, n, name)
		}

		// SQL Server takes no WITH inside an UPDATE, so no recursive write runs.
		if target.Name == "sqlserver" {
			return
		}

		for name, q := range map[string]*ant.Query[Folder]{
			"WithDeleted before Recursive": root.WithDeleted().Recursive(&Folders.Children),
			"From":                         all().From(root.WithDeleted().Recursive(&Folders.Children)),
			"From with no Recursive":       all().From(all().WithDeleted()),
			"Except, right side":           all().WithDeleted().Except(down),
			"Union, one side":              all().WithDeleted().Union(leaf),
			"From a union":                 all().From(all().WithDeleted().Union(leaf)),
		} {
			deleteAll()

			n, err := q.Restore(ctx)
			require.NoError(t, err, name)
			require.EqualValues(t, 3, n, name)
		}
	})
}
