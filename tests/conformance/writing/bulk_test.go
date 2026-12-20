package writing

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceBulkInsertKeys(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		users := []*fixture.User{
			{Name: "a", Email: "a@x"},
			{Name: "b", Email: "b@x"},
			{Name: "c", Email: "c@x"},
		}
		n, err := app.Users.InsertMany(ctx, users)
		require.NoError(t, err)
		require.EqualValues(t, 3, n)

		for _, u := range users {
			stored, err := app.Users.Find(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, u.Name, stored.Name, "the key belongs to this row")
		}

		// SaveChanges batches these where it can.
		more := []*fixture.User{{Name: "d", Email: "d@x"}, {Name: "e", Email: "e@x"}}
		for _, u := range more {
			require.NoError(t, ant.Add(ctx, app, u))
		}

		require.NoError(t, app.SaveChanges(ctx))

		for _, u := range more {
			stored, err := app.Users.Find(ctx, u.ID)
			require.NoError(t, err)
			require.Equal(t, u.Name, stored.Name)
			require.False(t, stored.CreatedAt.IsZero())
		}
	})
}

// More rows than any database takes parameters for in one statement: SQL Server
// stops at 2100, so inserts and loads have to split their work.
func TestConformanceParameterLimits(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		users := make([]*fixture.User, 2500)
		for i := range users {
			users[i] = &fixture.User{Name: "u", Email: fmt.Sprintf("u%d@x", i), Age: 20}
		}

		_, err := app.Users.InsertMany(ctx, users)
		require.NoError(t, err)

		require.NoError(
			t,
			app.Posts.Insert(ctx, &fixture.Post{UserID: users[len(users)-1].ID, Title: "last"}),
		)

		loaded, err := app.Users.NoTracking().
			OrderBy(&fixture.Users.ID).
			Include(&fixture.Users.Posts).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, loaded, len(users))
		require.Equal(t, []string{"last"}, fixture.Titles(loaded[len(loaded)-1].Posts))
	})
}

// UpdateMany keeps what a bulk Update keeps: it moves the version on, so a copy
// loaded before cannot save over it, stamps UpdatedAt, and leaves soft-deleted
// rows alone.
func TestConformanceUpdateManyKeepsUp(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
		db := fixture.OpenEmps(t, target, &now)

		require.NoError(t, db.Emps.InsertOnly(
			ctx,
			&fixture.Emp{ID: 1, Name: "a"},
			&fixture.Emp{ID: 2, Name: "b"},
			&fixture.Emp{ID: 3, Name: "gone"},
		))

		_, err := db.Emps.Where(ant.Eq(&fixture.Emps.ID, int64(3))).Delete(ctx)
		require.NoError(t, err)

		stale, err := db.Emps.Where(ant.Eq(&fixture.Emps.ID, int64(1))).First(ctx)
		require.NoError(t, err)

		now = now.Add(time.Hour)

		n, err := db.Emps.UpdateMany(
			ctx,
			[]*fixture.Emp{{ID: 1, Name: "renamed"}, {ID: 2, Name: "b2"}, {ID: 3, Name: "revived"}},
			ant.F(&fixture.Emps.Name),
		)
		require.NoError(t, err)
		require.EqualValues(t, 2, n, "the soft-deleted row is left alone")

		rows, err := db.Emps.NoTracking().WithDeleted().OrderBy(&fixture.Emps.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, "renamed", rows[0].Name)
		require.EqualValues(t, 2, rows[0].Version, "the version moved on")
		require.Equal(t, now, rows[0].UpdatedAt.UTC(), "UpdatedAt is stamped")
		require.Equal(t, "gone", rows[2].Name)

		stale.Name = "stale edit"
		err = db.SaveChanges(ctx)

		var conflict *ant.ConcurrencyError
		require.ErrorAs(t, err, &conflict, "a copy loaded before cannot save over it")
		require.NoError(t, db.ClearTracked(ctx))

		mine := time.Date(2020, 5, 5, 5, 5, 5, 0, time.UTC)
		_, err = db.Emps.UpdateMany(
			ctx,
			[]*fixture.Emp{{ID: 2, Name: "b3", UpdatedAt: mine}},
			ant.F(&fixture.Emps.Name),
			ant.F(&fixture.Emps.UpdatedAt),
		)
		require.NoError(t, err)

		b, err := db.Emps.NoTracking().Where(ant.Eq(&fixture.Emps.ID, int64(2))).First(ctx)
		require.NoError(t, err)
		require.Equal(t, mine, b.UpdatedAt.UTC(), "a named UpdatedAt keeps its value")
	})
}
