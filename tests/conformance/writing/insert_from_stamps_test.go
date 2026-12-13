package writing

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type StampedImport struct {
	ant.Base
	Name    string
	Kind    string
	Note    string
	Version int `ant:"version"`
}

func (StampedImport) Configure(b *ant.ModelBuilder[StampedImport]) {
	b.Discriminator(&StampedImports.Kind, "import")
}

var StampedImports = ant.Fields[StampedImport]()

type StampedImportsDB struct {
	ant.Context
	Users   ant.Table[fixture.User]
	Imports ant.Table[StampedImport]
}

func TestConformanceInsertFromFillsMaintainedColumns(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		_, err := target.DB.ExecContext(ctx, fmt.Sprintf(
			`CREATE TABLE stamped_imports (
			id %s, name VARCHAR(60) NOT NULL UNIQUE, kind VARCHAR(20) NOT NULL,
			note VARCHAR(30) NOT NULL DEFAULT 'database default',
			created_at %s NOT NULL, updated_at %s NOT NULL, version INTEGER NOT NULL
		)`,
			fixture.Serials[target.Name],
			fixture.Timestamps[target.Name],
			fixture.Timestamps[target.Name],
		))
		require.NoError(t, err)

		clock := time.Date(2026, time.December, 1, 12, 15, 0, 0, time.UTC)
		db, err := ant.Open[StampedImportsDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithNow(func() time.Time {
				return clock
			}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.Users.Insert(ctx, &fixture.User{Name: "source"}))

		historical := clock.Add(-time.Hour)
		projection := ant.Project[StampedImport](
			db.Users.Query(),
			ant.Into(&StampedImports.Name, &fixture.Users.Name),
			ant.IntoExpr(&StampedImports.CreatedAt, ant.SQL[time.Time]("?", historical)),
		)
		n, err := db.Imports.InsertFrom(ctx, projection)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		got, err := db.Imports.Query().Single(ctx)
		require.NoError(t, err)
		require.True(t, historical.Equal(got.CreatedAt), "explicit creation time")
		require.True(t, clock.Equal(got.UpdatedAt), "automatic update time")
		require.Equal(t, 1, got.Version)
		require.Equal(t, "import", got.Kind)
		require.Equal(t, "database default", got.Note)

		if !fixture.Has(target, dialect.OnConflict) {
			return
		}

		_, err = target.DB.ExecContext(ctx, "UPDATE stamped_imports SET note = 'stored'")
		require.NoError(t, err)

		clock = clock.Add(time.Minute)

		_, err = db.Imports.InsertFrom(
			ctx,
			projection,
			ant.WithConflict(ant.OnConflict(&StampedImports.Name)),
		)
		require.NoError(t, err)

		got, err = db.Imports.Find(ctx, got.ID)
		require.NoError(t, err)
		require.True(t, historical.Equal(got.CreatedAt), "creation time of the stored row")
		require.True(t, clock.Equal(got.UpdatedAt), "conflict update time")
		require.Equal(t, 2, got.Version)
		require.Equal(t, "stored", got.Note)
	})
}
