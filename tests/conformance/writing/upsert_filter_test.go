package writing

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// FilteredTask is a model whose filters read columns its upserts write, so a
// write can take a row out of them.
type FilteredTask struct {
	ID      int64
	Slug    string `ant:"unique"`
	Title   string
	Status  string
	Owner   int64
	Body    string
	Version int64 `ant:"version"`
}

var (
	FilteredTasks = ant.Fields[FilteredTask]()

	filteredTaskBuilds atomic.Int64
)

func (FilteredTask) Configure(b *ant.ModelBuilder[FilteredTask]) {
	b.Table("conf_filtered_tasks")

	b.Filter("open", func(context.Context) ant.Cond {
		filteredTaskBuilds.Add(1)

		return ant.Ne(&FilteredTasks.Status, "closed")
	})

	b.Filter("owned", func(context.Context) ant.Cond { return ant.Eq(&FilteredTasks.Owner, 1) })
}

// FilteredNote has one filter, in raw SQL, which ant can't read the columns of.
type FilteredNote struct {
	ID     int64
	Slug   string `ant:"unique"`
	Status string
	Title  string
	Body   string
}

var FilteredNotes = ant.Fields[FilteredNote]()

func (FilteredNote) Configure(b *ant.ModelBuilder[FilteredNote]) {
	b.Table("conf_filtered_notes")

	b.Filter("open", func(context.Context) ant.Cond {
		return ant.SQLCond("conf_filtered_notes.status <> ?", "closed")
	})
}

type filteredDB struct {
	ant.Context
	Tasks ant.Table[FilteredTask]
	Notes ant.Table[FilteredNote]
}

func openFiltered(t *testing.T, target testdb.Target) *filteredDB {
	t.Helper()

	if !fixture.Has(target, dialect.OnConflict) && !dialect.SyntaxOf(target.Dialect).DuplicateKey {
		t.Skip("no conflict target on " + target.Name)
	}

	db, err := ant.Open[filteredDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

func (db *filteredDB) task(t *testing.T, slug string) FilteredTask {
	t.Helper()

	task, err := db.Tasks.IgnoreFilters().
		NoTracking().
		Where(ant.Eq(&FilteredTasks.Slug, slug)).
		First(t.Context())
	require.NoError(t, err)

	return *task
}

// A row that an upsert writes outside the model's filters is written all the same:
// the filters say which rows the update may touch, not what it may make of them.
// MySQL and MariaDB read the row back through the filters, found none, and undid
// the write without an error.
func TestConformanceUpsertWritesARowOutsideTheFilters(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openFiltered(t, target)
		ctx := t.Context()
		onSlug := ant.OnConflict(&FilteredTasks.Slug)

		add := func(t *testing.T, slug string) *FilteredTask {
			t.Helper()

			task := &FilteredTask{
				Slug:   slug,
				Title:  "old",
				Status: "open",
				Owner:  1,
				Body:   "old",
			}
			require.NoError(t, db.Tasks.Insert(ctx, task))

			return task
		}

		t.Run("a new row", func(t *testing.T) {
			task := &FilteredTask{Slug: "new", Status: "closed", Owner: 1}

			wrote, err := db.Tasks.Upsert(ctx, task, onSlug)
			require.NoError(t, err)
			require.True(t, wrote)
			require.NotZero(t, task.ID)
			require.Equal(t, task.ID, db.task(t, "new").ID)
		})

		t.Run("a stored row, on one column", func(t *testing.T) {
			add(t, "one")

			task := &FilteredTask{Slug: "one", Status: "closed", Owner: 1}

			wrote, err := db.Tasks.Upsert(ctx, task, onSlug.DoUpdate(ant.F(&FilteredTasks.Status)))
			require.NoError(t, err)
			require.True(t, wrote)
			require.Equal(t, "old", task.Title, "the stored row is read back")

			got := db.task(t, "one")
			require.Equal(t, "closed", got.Status)
			require.EqualValues(t, 2, got.Version, "the version moves on with it")
		})

		// Both filtered columns change, so neither assignment can go last.
		t.Run("a stored row, on every column", func(t *testing.T) {
			old := add(t, "all")

			task := &FilteredTask{
				Slug:   "all",
				Title:  "new",
				Status: "closed",
				Owner:  2,
				Body:   "new",
			}
			want := *task
			want.ID, want.Version = old.ID, 2

			before := filteredTaskBuilds.Load()

			wrote, err := db.Tasks.Upsert(ctx, task, onSlug)
			require.NoError(t, err)
			require.True(t, wrote)
			require.EqualValues(t, 1, filteredTaskBuilds.Load()-before, "a filter is built once")
			require.Equal(t, want, *task)
			require.Equal(t, want, db.task(t, "all"))
		})

		t.Run("a copy with its version", func(t *testing.T) {
			task := add(t, "copy")
			stale := *task

			task.Title, task.Status, task.Body = "new", "closed", "new"

			wrote, err := db.Tasks.Upsert(ctx, task, onSlug)
			require.NoError(t, err)
			require.True(t, wrote)
			require.EqualValues(t, 2, task.Version)
			require.Equal(t, *task, db.task(t, "copy"))

			stale.Title = "stale"

			_, err = db.Tasks.Upsert(ctx, &stale, onSlug)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.Equal(t, *task, db.task(t, "copy"))
		})

		// A stale copy one version behind: the version the update writes is the
		// one the stale copy's check would then find.
		t.Run("a stale copy of a row the filters show", func(t *testing.T) {
			task := add(t, "stale")
			stale := *task

			task.Title = "newer"
			_, err := db.Tasks.Upsert(ctx, task, onSlug)
			require.NoError(t, err)

			stale.Title, stale.Status = "stale", "closed"
			_, err = db.Tasks.Upsert(ctx, &stale, onSlug)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.Equal(t, *task, db.task(t, "stale"))
		})

		t.Run("rows in bulk", func(t *testing.T) {
			add(t, "bulk1")

			hidden := add(t, "bulk2")
			_, err := db.Tasks.Where(ant.Eq(&FilteredTasks.ID, hidden.ID)).
				Update(ctx, ant.Set(&FilteredTasks.Owner, 2))
			require.NoError(t, err)

			held := db.task(t, "bulk2")

			// The hidden row is between two that are written: each row answers for
			// itself.
			var rows []*FilteredTask

			for _, slug := range []string{"bulk1", "bulk2", "bulk3", "bulk1"} {
				rows = append(rows, &FilteredTask{
					Slug:   slug,
					Title:  "new",
					Status: "closed",
					Owner:  1,
					Body:   "new",
				})
			}

			if target.Name == "postgres" {
				rows = rows[:3] // it refuses to write a row twice in one statement
			}

			_, err = db.Tasks.InsertMany(ctx, rows, ant.WithConflict(onSlug))
			require.NoError(t, err)

			got := db.task(t, "bulk1")
			require.Equal(
				t,
				[]string{"new", "closed", "new"},
				[]string{got.Title, got.Status, got.Body},
			)

			require.EqualValues(t, 2, got.Version, "the second copy meets a closed row")
			require.Equal(t, held, db.task(t, "bulk2"), "a hidden row stays as it is")
			require.Equal(t, "new", db.task(t, "bulk3").Title)
		})

		t.Run("a hidden row", func(t *testing.T) {
			hidden := add(t, "hidden")
			_, err := db.Tasks.Where(ant.Eq(&FilteredTasks.ID, hidden.ID)).
				Update(ctx, ant.Set(&FilteredTasks.Owner, 2))
			require.NoError(t, err)

			held := db.task(t, "hidden")

			// Its new values are inside the filters.
			wrote, err := db.Tasks.Upsert(
				ctx,
				&FilteredTask{
					Slug:   "hidden",
					Title:  "new",
					Status: "open",
					Owner:  1,
				},
				onSlug,
			)
			require.NoError(t, err)
			require.False(t, wrote)
			require.Equal(t, held, db.task(t, "hidden"))
		})

		// An assignment that reads the column a filter reads sees the stored value.
		t.Run("a Set that reads the filtered column", func(t *testing.T) {
			add(t, "set")

			_, err := db.Tasks.Upsert(
				ctx,
				&FilteredTask{Slug: "set", Status: "closed", Owner: 1},
				onSlug.Set(
					ant.Inc(&FilteredTasks.Owner, 4),
					ant.Set(&FilteredTasks.Title, "new"),
					ant.Set(&FilteredTasks.Body, "new"),
				),
			)
			require.NoError(t, err)

			got := db.task(t, "set")
			require.EqualValues(t, 5, got.Owner)
			require.Equal(t, []string{"new", "new"}, []string{got.Title, got.Body})
		})

		t.Run("a filter in raw SQL", func(t *testing.T) {
			require.NoError(t, db.Notes.Insert(
				ctx,
				&FilteredNote{
					Slug:   "raw",
					Status: "open",
					Title:  "old",
					Body:   "old",
				},
			))

			note := &FilteredNote{
				Slug:   "raw",
				Status: "closed",
				Title:  "new",
				Body:   "new",
			}

			wrote, err := db.Notes.Upsert(ctx, note, ant.OnConflict(&FilteredNotes.Slug))
			require.NoError(t, err)
			require.True(t, wrote)

			got, err := db.Notes.IgnoreFilters().NoTracking().First(ctx)
			require.NoError(t, err)
			require.Equal(t, *note, *got)
		})
	})
}
