package migrations

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
)

// Money is an amount in whole cents. It stores itself as an integer, but no
// dialect knows which column type it wants.
type Money struct{ cents int64 }

// Value implements driver.Valuer.
func (m Money) Value() (driver.Value, error) { return m.cents, nil }

// Scan implements sql.Scanner.
func (m *Money) Scan(src any) error {
	switch v := src.(type) {
	case int64:
		m.cents = v
	default:
		return fmt.Errorf("money: cannot scan %T", src)
	}

	return nil
}

// Bill has a Money column.
type Bill struct {
	ID    int64
	Total Money
}

type BillDB struct {
	ant.Context
	Bills ant.Table[Bill]
}

// moneyTypes is the Types part of a built-in dialect, which it embeds, with
// one more type: Money is a bigint on every column that holds it.
type moneyTypes struct{ schema.Types }

func (t moneyTypes) ColumnType(d *schema.Dialect, of reflect.Type, f schema.Facets) (string, bool) {
	if of == reflect.TypeFor[Money]() {
		return "bigint", true
	}

	return t.Types.ColumnType(d, of, f)
}

// A project replaces one part of its database's migration support and keeps
// the rest. Here the Types part learns a type of the application's, so no
// model has to name its column type; the same works for the DDL, to write a
// table another way, or for every part, to give migrations to a dialect of
// your own. ant.WithMigrations hands it to Open, SchemaOf and the migrate
// program alike.
func TestReplaceAPartOfMigrations(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		t.Run("without it the type has no column", func(t *testing.T) {
			_, err := run[BillDB](p, "diff", "start")
			require.ErrorContains(t, err, "Total")
		})

		m, err := schema.Of(p.target.Dialect)
		require.NoError(t, err)

		m.Types = moneyTypes{m.Types}
		p.config.Options = append(p.config.Options, ant.WithMigrations(m))

		models, err := ant.SchemaOf[BillDB](p.target.Dialect, ant.WithMigrations(m))
		require.NoError(t, err)
		require.Equal(t, "bigint", models.Table(schema.Ref{Name: "bills"}).Column("total").Type)

		must[BillDB](p, "diff", "start")
		require.Contains(t, p.read("versions/0001_start.up.sql"), m.Quote("total")+" bigint")

		must[BillDB](p, "up")

		db := open[BillDB](p)
		bill := &Bill{Total: Money{cents: 1999}}
		require.NoError(t, db.Bills.Insert(t.Context(), bill))

		read, err := db.Bills.Find(t.Context(), bill.ID)
		require.NoError(t, err)
		require.Equal(t, bill.Total, read.Total)

		_, err = run[BillDB](p, "drift")
		require.NotErrorIs(t, err, migrate.ErrDrift)
	})
}
