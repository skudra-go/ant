package writing

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Issue has columns with a default that a row may leave zero. SQLite has no
// DEFAULT in a VALUES list, so InsertMany leaves those columns out (#372).
type Issue struct {
	ID     int64
	Title  string
	Status string `ant:"default='open'"`
	Active bool   `ant:"default=true"`
}

func (Issue) Configure(b *ant.ModelBuilder[Issue]) {
	b.Table("conf_imd_issues")
	b.Key(&Issues.ID).NotGenerated()
}

type IssueDB struct {
	ant.Context
	Issues ant.Table[Issue]
}

var Issues = ant.Fields[Issue]()

func TestConformanceInsertManyLeavesZeroDefaultsToTheDatabase(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		boolean, yes := "BOOLEAN", "TRUE"

		if target.Name == "sqlserver" {
			boolean, yes = "BIT", "1"
		}

		_, err := target.DB.ExecContext(
			ctx,
			`CREATE TABLE conf_imd_issues (id BIGINT PRIMARY KEY, title VARCHAR(40) NOT NULL, `+
				`status VARCHAR(20) DEFAULT 'open' NOT NULL, active `+boolean+` DEFAULT `+yes+` NOT NULL)`,
		)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_imd_issues")
		})

		db, err := ant.Open[IssueDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		n, err := db.Issues.InsertMany(ctx, []*Issue{
			{ID: 1, Title: "Login fails"},
			{
				ID:     2,
				Title:  "Typo",
				Status: "closed",
				Active: true,
			},
			{ID: 3, Title: "Slow page", Status: "closed"},
		})
		require.NoError(t, err)
		require.EqualValues(t, 3, n)

		all, err := db.Issues.OrderBy(&Issues.ID).All(ctx)
		require.NoError(t, err)

		require.Equal(
			t,
			[]*Issue{
				{
					ID:     1,
					Title:  "Login fails",
					Status: "open",
					Active: true,
				},
				{
					ID:     2,
					Title:  "Typo",
					Status: "closed",
					Active: true,
				},
				{
					ID:     3,
					Title:  "Slow page",
					Status: "closed",
					Active: true,
				},
			},
			all,
		)

		n, err = db.Issues.InsertMany(
			ctx,
			[]*Issue{{ID: 3, Title: "Again"}, {ID: 4, Title: "Crash"}},
			ant.WithConflict(ant.OnConflict(&Issues.ID).DoNothing()),
		)

		// SQL Server has no conflict clause.
		if target.Name == "sqlserver" {
			require.ErrorIs(t, err, ant.ErrUnsupported)

			return
		}

		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		_, err = db.Issues.InsertMany(
			ctx,
			[]*Issue{
				{ID: 1, Title: "Login fails on Safari"},
				{ID: 5, Title: "Logo", Status: "closed"},
			},
			ant.WithConflict(ant.OnConflict(&Issues.ID).DoUpdate(ant.F(&Issues.Title))),
		)
		require.NoError(t, err)

		all, err = db.Issues.OrderBy(&Issues.ID).All(ctx)
		require.NoError(t, err)

		require.Equal(
			t,
			[]*Issue{
				{
					ID:     1,
					Title:  "Login fails on Safari",
					Status: "open",
					Active: true,
				},
				{
					ID:     2,
					Title:  "Typo",
					Status: "closed",
					Active: true,
				},
				{
					ID:     3,
					Title:  "Slow page",
					Status: "closed",
					Active: true,
				},
				{
					ID:     4,
					Title:  "Crash",
					Status: "open",
					Active: true,
				},
				{
					ID:     5,
					Title:  "Logo",
					Status: "closed",
					Active: true,
				},
			},
			all,
		)
	})
}

// Visit leaves every column it writes to the database when Hits is zero.
type Visit struct {
	ID   int64
	Hits int `ant:"default=0"`
}

type VisitDB struct {
	ant.Context
	Visits ant.Table[Visit]
}

func TestInsertManyOfRowsOfOnlyDefaultsOnSQLite(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlite"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(
			ctx,
			`CREATE TABLE visits (id INTEGER PRIMARY KEY AUTOINCREMENT, hits INTEGER DEFAULT 0 NOT NULL)`,
		)
		require.NoError(t, err)

		db, err := ant.Open[VisitDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		visits := []*Visit{{}, {}, {Hits: 3}}
		n, err := db.Visits.InsertMany(ctx, visits)
		require.NoError(t, err)
		require.EqualValues(t, 3, n)

		for _, v := range visits {
			require.NotZero(t, v.ID, "the generated key is copied back")
		}

		count, err := db.Visits.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, count)
	})
}
