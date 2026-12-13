package querying

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// ArithOrder holds integers of both widths, an unsigned one and a float.
type ArithOrder struct {
	ID       int64
	Customer int64
	Amount   int64
	Units    uint32
	Price    float64
}

func (ArithOrder) Configure(b *ant.ModelBuilder[ArithOrder]) { b.Table("conf_arith_orders") }

var ArithOrders = ant.Fields[ArithOrder]()

type ArithDB struct {
	ant.Context
	Orders ant.Table[ArithOrder]
}

func arithDDL(name string) string {
	key := fixture.Serials[name]

	float := fixture.Doubles[name]

	return `CREATE TABLE conf_arith_orders (id ` + key + `, customer BIGINT NOT NULL,
		amount BIGINT NOT NULL, units INT NOT NULL, price ` + float + ` NOT NULL)`
}

type arithValue struct{ V int64 }

var arithValues = ant.Fields[arithValue]()

// Arithmetic on an integer Expr stays integer arithmetic on every database:
// Div cuts the fraction off, as / does on integers in Go, PostgreSQL, SQLite
// and SQL Server, where MySQL and MariaDB divided exactly (#435); and a sum, a
// decimal on PostgreSQL and MySQL, plus, times or divided by a value reads into
// an int64 field (#436).
func TestConformanceIntegerArithmetic(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, arithDDL(target.Name))
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_arith_orders")
		})

		db, err := ant.Open[ArithDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		for _, a := range []int64{10, 20, 36} {
			require.NoError(t, db.Orders.Insert(ctx, &ArithOrder{
				Customer: 1,
				Amount:   a,
				Units:    35,
				Price:    35,
			}))
		}

		one := func(t *testing.T, e ant.Expr[int64]) int64 {
			t.Helper()

			rows, err := ant.Project[arithValue](
				db.Orders.Where(ant.Eq(&ArithOrders.Customer, int64(1))).
					GroupBy(&ArithOrders.Customer),
				ant.IntoExpr(&arithValues.V, e),
			).All(ctx)
			require.NoError(t, err)
			require.Len(t, rows, 1)

			return rows[0].V
		}

		t.Run("Div in Where", func(t *testing.T) {
			n, err := db.Orders.Where(ant.Col(&ArithOrders.Amount).Div(10).Eq(3)).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n, "36 / 10 = 3")
		})

		t.Run("Div into a field", func(t *testing.T) {
			rows, err := ant.Project[arithValue](
				db.Orders.Where(ant.Eq(&ArithOrders.Amount, int64(36))),
				ant.IntoExpr(&arithValues.V, ant.Col(&ArithOrders.Amount).Div(10)),
			).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []arithValue{{V: 3}}, rows)
		})

		t.Run("Div of a negative cuts toward zero", func(t *testing.T) {
			rows, err := ant.Project[arithValue](
				db.Orders.Where(ant.Eq(&ArithOrders.Amount, int64(36))),
				ant.IntoExpr(&arithValues.V, ant.Col(&ArithOrders.Amount).Minus(100).Div(10)),
			).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []arithValue{{V: -6}}, rows, "-64 / 10 = -6")
		})

		t.Run("Div of an unsigned field", func(t *testing.T) {
			type units struct{ U uint32 }

			U := ant.Fields[units]()

			rows, err := ant.Project[units](
				db.Orders.Where(ant.Eq(&ArithOrders.Amount, int64(36))),
				ant.IntoExpr(&U.U, ant.Col(&ArithOrders.Units).Div(2)),
			).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []units{{U: 17}}, rows)
		})

		t.Run("Div of a float keeps the fraction", func(t *testing.T) {
			type price struct{ P float64 }

			P := ant.Fields[price]()

			rows, err := ant.Project[price](
				db.Orders.Where(ant.Eq(&ArithOrders.Amount, int64(36))),
				ant.IntoExpr(&P.P, ant.Col(&ArithOrders.Price).Div(2)),
			).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []price{{P: 17.5}}, rows)
		})

		t.Run("on a sum", func(t *testing.T) {
			require.EqualValues(t, 66, one(t, ant.Sum(&ArithOrders.Amount)))
			require.EqualValues(t, 1066, one(t, ant.Sum(&ArithOrders.Amount).Plus(1000)))
			require.EqualValues(t, 56, one(t, ant.Sum(&ArithOrders.Amount).Minus(10)))
			require.EqualValues(t, 132, one(t, ant.Sum(&ArithOrders.Amount).Times(2)))
			require.EqualValues(t, 13, one(t, ant.Sum(&ArithOrders.Amount).Div(5)), "66 / 5 = 13")
			require.EqualValues(t, 35, one(t, ant.Max(&ArithOrders.Amount).Minus(1)))
			require.EqualValues(t, 4, one(t, ant.Count().Plus(1)))
		})

		t.Run("on a sum in Having", func(t *testing.T) {
			rows, err := ant.Project[arithValue](
				db.Orders.GroupBy(&ArithOrders.Customer).
					Having(ant.Sum(&ArithOrders.Amount).Div(5).Eq(13)),
				ant.IntoExpr(&arithValues.V, ant.Sum(&ArithOrders.Amount).Div(5)),
			).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []arithValue{{V: 13}}, rows)
		})
	})
}
