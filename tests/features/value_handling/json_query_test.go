package value_handling

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Address and Settings are the document of a JSON column.
type Address struct {
	City string `json:"city"`
}

type Settings struct {
	Address Address   `json:"address"`
	Level   int       `json:"level"`
	Since   time.Time `json:"since"`
	Nick    *string   `json:"nick"`
	Tags    []string  `json:"tags"`
}

type Customer struct {
	ID       int64
	Settings ant.JSON[Settings]
}

type CustomersDB struct {
	ant.Context
	Customers ant.Table[Customer]
}

var Customers = ant.Fields[Customer]()

// A field pointer into a JSON column's value reads the value at its json keys,
// as its Go type: a typo is a compile error, and a number or a time compares as
// one. The JSON conditions work on every database.
func TestJSONProbes(t *testing.T) {
	ddl := `CREATE TABLE customers (id BIGSERIAL PRIMARY KEY, settings JSONB NOT NULL)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *CustomersDB) {
		ctx := t.Context()
		since := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
		riga := &Customer{
			Settings: ant.JSON[Settings]{
				V: Settings{
					Address: Address{City: "Riga"},
					Level:   30,
					Since:   since,
					Tags:    []string{"vip"},
				},
			},
		}

		tallinn := &Customer{
			Settings: ant.JSON[Settings]{
				V: Settings{
					Address: Address{City: "Tallinn"},
					Level:   9,
					Since:   since.AddDate(0, 1, 0),
				},
			},
		}
		require.NoError(t, db.Customers.Insert(ctx, riga, tallinn))

		t.Run("conditions", func(t *testing.T) {
			got, err := db.Customers.Where(
				ant.Eq(&Customers.Settings.V.Address.City, "Riga"),
				ant.Gt(&Customers.Settings.V.Level, 10),
				ant.Lt(&Customers.Settings.V.Since, since.AddDate(0, 0, 7)),
			).Single(ctx)
			require.NoError(t, err)
			require.Equal(t, riga.ID, got.ID)
		})

		t.Run("order and projection", func(t *testing.T) {
			cities, err := ant.Pluck(
				ctx,
				db.Customers.OrderBy(&Customers.Settings.V.Level),
				&Customers.Settings.V.Address.City,
			)
			require.NoError(t, err)
			require.Equal(t, []string{"Tallinn", "Riga"}, cities, "9 sorts before 30")
		})

		t.Run("null or missing", func(t *testing.T) {
			n, err := db.Customers.Where(ant.IsNull(&Customers.Settings.V.Nick)).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
		})

		t.Run("JSON conditions", func(t *testing.T) {
			vip, err := db.Customers.Where(ant.JSONContains(&Customers.Settings.V.Tags, []string{"vip"})).
				Single(ctx)
			require.NoError(t, err)
			require.Equal(t, riga.ID, vip.ID)

			n, err := db.Customers.Where(
				ant.JSONHasKey(&Customers.Settings, "address"),
				ant.JSONLength(&Customers.Settings.V.Tags).Gt(0),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})
	})
}
