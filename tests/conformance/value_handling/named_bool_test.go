package value_handling

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// NamedBoolFlag is a bool by another name. MySQL, MariaDB and SQLite return a
// boolean column as an int64, which database/sql converts into a bool but not
// into a named bool (#390).
type NamedBoolFlag bool

// NamedBoolRow has a named bool, a pointer to one and sql.Null of one.
type NamedBoolRow struct {
	ID     int64
	Name   string
	Active NamedBoolFlag
	Paused *NamedBoolFlag
	Seen   sql.Null[NamedBoolFlag]
}

func (NamedBoolRow) Configure(b *ant.ModelBuilder[NamedBoolRow]) {
	b.Key(&NamedBoolRows.ID).NotGenerated()
}

type NamedBoolDB struct {
	ant.Context
	NamedBoolRows ant.Table[NamedBoolRow]
}

var NamedBoolRows = ant.Fields[NamedBoolRow]()

func TestConformanceNamedBoolReads(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		boolean := "BOOLEAN"

		if target.Name == "sqlserver" {
			boolean = "BIT"
		}

		_, err := target.DB.ExecContext(ctx, "DROP TABLE IF EXISTS named_bool_rows")
		require.NoError(t, err)

		_, err = target.DB.ExecContext(
			ctx,
			`CREATE TABLE named_bool_rows (id BIGINT PRIMARY KEY, name VARCHAR(40) NOT NULL, active `+boolean+
				` NOT NULL, paused `+boolean+`, seen `+boolean+`)`,
		)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE named_bool_rows")
		})

		db, err := ant.Open[NamedBoolDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		paused := NamedBoolFlag(true)
		ann := NamedBoolRow{
			ID:     1,
			Name:   "ann",
			Active: true,
			Paused: &paused,
			Seen:   sql.Null[NamedBoolFlag]{V: true, Valid: true},
		}

		bob := NamedBoolRow{ID: 2, Name: "bob"}

		for _, row := range []NamedBoolRow{ann, bob} {
			require.NoError(t, db.NamedBoolRows.Insert(ctx, &row))
		}

		found, err := db.NamedBoolRows.Find(ctx, int64(1))
		require.NoError(t, err)
		require.Equal(t, &ann, found)

		found, err = db.NamedBoolRows.Find(ctx, int64(2))
		require.NoError(t, err)
		require.Equal(t, &bob, found)

		raw, err := ant.Raw[NamedBoolRow](
			db,
			"SELECT id, name, active, paused, seen FROM named_bool_rows ORDER BY id",
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []NamedBoolRow{ann, bob}, raw)

		active, err := ant.Pluck(
			ctx,
			db.NamedBoolRows.Where(ant.Eq(&NamedBoolRows.ID, int64(1))),
			&NamedBoolRows.Active,
		)
		require.NoError(t, err)
		require.Equal(t, []NamedBoolFlag{true}, active)

		seen, err := ant.Pluck(
			ctx,
			db.NamedBoolRows.OrderBy(&NamedBoolRows.ID),
			&NamedBoolRows.Seen,
		)
		require.NoError(t, err)
		require.Equal(t, []sql.Null[NamedBoolFlag]{{V: true, Valid: true}, {}}, seen)

		// PostgreSQL and SQL Server have no MAX or MIN of a boolean.
		if target.Name == "postgres" || target.Name == "sqlserver" {
			return
		}

		most, err := ant.MaxOf(ctx, db.NamedBoolRows.Query(), &NamedBoolRows.Active)
		require.NoError(t, err)
		require.Equal(t, NamedBoolFlag(true), most)

		least, err := ant.MinOf(ctx, db.NamedBoolRows.Query(), &NamedBoolRows.Active)
		require.NoError(t, err)
		require.Equal(t, NamedBoolFlag(false), least)
	})
}
