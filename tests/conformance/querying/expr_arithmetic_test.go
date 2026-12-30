package querying

import (
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Arithmetic between two columns, of one type or of two, gives the same on every
// database, in a projection, a condition, an ordering, an aggregate and an update.
func TestConformanceArithmeticBetweenExpressions(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)
		votes := func(n int) *int { return &n }

		require.NoError(t, db.Tickets.Insert(ctx,
			&fixture.Ticket{
				ID:     1,
				Votes:  votes(7),
				Ref:    uuid.New(),
				Amount: decimal.RequireFromString("1.25"),
			},
			&fixture.Ticket{
				ID:     2,
				Votes:  votes(3),
				Ref:    uuid.New(),
				Amount: decimal.RequireFromString("10.50"),
			},
			&fixture.Ticket{ID: 3, Ref: uuid.New(), Amount: decimal.NewFromInt(100)},
		))

		amount, count := ant.Col(&fixture.Tickets.Amount), ant.Col(&fixture.Tickets.Votes)
		id := ant.Col(&fixture.Tickets.ID)
		worth := amount.TimesExpr(count)

		type row struct {
			ID   int64
			Left sql.Null[int64]
			Rest int64
		}

		probe := ant.Fields[row]()

		rows, err := ant.Project[row](
			db.Tickets.OrderBy(&fixture.Tickets.ID),
			ant.Into(&probe.ID, &fixture.Tickets.ID),
			ant.IntoExpr(&probe.Left, ant.Nullable(id.PlusExpr(id).MinusExpr(id.Times(3)))),
			ant.IntoExpr(&probe.Rest, id.Times(7).DivExpr(id.Plus(1))),
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 3)

		for i, r := range rows {
			require.EqualValues(t, -r.ID, r.Left.V, "id + id - id * 3")
			require.EqualValues(t, []int64{3, 4, 5}[i], r.Rest, "7 / 2, 14 / 3 and 21 / 4")
		}

		worths, err := ant.Project[struct{ Worth sql.Null[decimal.Decimal] }](
			db.Tickets.Query().Order(worth.Desc().NullsLast()),
			ant.IntoExpr(
				&ant.Fields[struct{ Worth sql.Null[decimal.Decimal] }]().Worth,
				ant.Nullable(worth),
			),
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, worths, 3)
		require.Equal(t, "31.5", worths[0].Worth.V.String())
		require.Equal(t, "8.75", worths[1].Worth.V.String())
		require.False(t, worths[2].Worth.Valid, "nothing times NULL")

		n, err := db.Tickets.Where(worth.Gt(decimal.NewFromInt(9))).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		// NULL is not equal to a value, as with Ne of a column.
		n, err = db.Tickets.Where(worth.Ne(decimal.RequireFromString("31.5"))).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		type totals struct {
			Sum, Min, Max decimal.Decimal
			Avg           float64
		}

		into := ant.Fields[totals]()

		sums, err := ant.Project[totals](
			db.Tickets.Query(),
			ant.IntoExpr(&into.Sum, ant.SumExpr(worth)),
			ant.IntoExpr(&into.Min, ant.MinExpr(worth)),
			ant.IntoExpr(&into.Max, ant.MaxExpr(worth)),
			ant.IntoExpr(&into.Avg, ant.AvgExpr(worth)),
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, sums, 1)
		require.Equal(t, "40.25", sums[0].Sum.String())
		require.Equal(t, "8.75", sums[0].Min.String())
		require.Equal(t, "31.5", sums[0].Max.String())
		require.InDelta(t, 20.125, sums[0].Avg, 0.0001)

		changed, err := db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, 2)).
			Update(ctx, ant.SetExpr(&fixture.Tickets.Amount, worth))
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		second, err := db.Tickets.Find(ctx, 2)
		require.NoError(t, err)
		require.Equal(t, "31.5", second.Amount.String())

		// An error of either side is the expression's.
		_, err = db.Tickets.Where(id.PlusExpr(ant.FailedExpr[int64](sql.ErrNoRows)).Eq(1)).
			Count(ctx)
		require.ErrorIs(t, err, sql.ErrNoRows)
	})
}

// A zero divides as the doc comment of DivExpr says.
func TestConformanceDivisionByAZeroInARow(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)
		zero := 0

		require.NoError(t, db.Tickets.Insert(ctx, &fixture.Ticket{
			ID:     1,
			Votes:  &zero,
			Ref:    uuid.New(),
			Amount: decimal.NewFromInt(1),
		}))

		n, err := db.Tickets.Where(
			ant.Col(&fixture.Tickets.ID).DivExpr(ant.Col(&fixture.Tickets.Votes)).IsNull(),
		).Count(ctx)

		switch target.Name {
		case "postgres", "sqlserver":
			require.ErrorContains(t, err, "zero")
		default:
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		}
	})
}
