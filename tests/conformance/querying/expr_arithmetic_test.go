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

// A decimal divides with its fraction when the stored amount is whole, which SQLite
// keeps as an integer, and an integer still cuts its own off (#836).
func TestConformanceDividingAWholeDecimal(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)
		votes := 4

		require.NoError(t, db.Tickets.Insert(ctx, &fixture.Ticket{
			ID:     1,
			Votes:  &votes,
			Ref:    uuid.New(),
			Amount: decimal.RequireFromString("10.00"),
		}))

		amount, count := ant.Col(&fixture.Tickets.Amount), ant.Col(&fixture.Tickets.Votes)
		half := decimal.RequireFromString("2.5")

		type row struct {
			Value, Column, Percent, Total decimal.Decimal
		}

		into := ant.Fields[row]()

		rows, err := ant.Project[row](
			db.Tickets.Query(),
			ant.IntoExpr(&into.Value, ant.MaxExpr(amount.Div(decimal.NewFromInt(4)))),
			ant.IntoExpr(&into.Column, ant.MaxExpr(amount.DivExpr(count))),
			ant.IntoExpr(
				&into.Percent,
				ant.MaxExpr(amount.Times(decimal.NewFromInt(21)).Div(decimal.NewFromInt(100))),
			),
			ant.IntoExpr(&into.Total, ant.SumExpr(amount).Div(decimal.NewFromInt(4))),
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.True(t, half.Equal(rows[0].Value), "10 / 4 is %s", rows[0].Value)
		require.True(t, half.Equal(rows[0].Column), "10 / votes is %s", rows[0].Column)
		require.True(t, half.Equal(rows[0].Total), "sum / 4 is %s", rows[0].Total)

		require.True(
			t,
			decimal.RequireFromString("2.1").Equal(rows[0].Percent),
			"21%% is %s",
			rows[0].Percent,
		)

		n, err := db.Tickets.Where(amount.DivExpr(count).Eq(half)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		_, err = db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, 1)).
			Update(ctx, ant.SetExpr(&fixture.Tickets.Amount, amount.DivExpr(count)))
		require.NoError(t, err)

		ticket, err := db.Tickets.Find(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, "2.5", ticket.Amount.String())
	})
}

// An integer column computed with a decimal is stored as an integer, which SQLite
// would otherwise keep with its fraction, and the next read would refuse (#899).
func TestConformanceSettingAnIntegerFromADecimal(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)
		number := func(n int) *int { return &n }

		field := &fixture.Tickets.Votes
		votes, amount := ant.Col(field), ant.Col(&fixture.Tickets.Amount)

		for n, tc := range []struct {
			name   string
			amount string
			value  ant.Expr[*int]
			// SQL Server cuts a fraction off, and the others round it.
			rounded, cut []*int
		}{
			{
				"divided",
				"4.00",
				votes.DivExpr(amount),
				[]*int{number(3), number(-3), number(2), nil},
				[]*int{number(2), number(-2), number(2), nil},
			},
			{
				"multiplied",
				"0.25",
				votes.TimesExpr(amount),
				[]*int{number(3), number(-3), number(2), nil},
				[]*int{number(2), number(-2), number(2), nil},
			},
			{
				"then added to",
				"4.00",
				votes.DivExpr(amount).Plus(number(1)),
				[]*int{number(4), number(-2), number(3), nil},
				[]*int{number(3), number(-1), number(3), nil},
			},
			{
				"in a CASE",
				"4.00",
				ant.Case[*int]().
					WhenExpr(ant.Ne(field, number(9)), votes.DivExpr(amount)).
					ElseExpr(votes),
				[]*int{number(3), number(-3), number(9), nil},
				[]*int{number(2), number(-2), number(9), nil},
			},
		} {
			want := tc.rounded

			if target.Name == "sqlserver" {
				want = tc.cut
			}

			first := int64(10*n + 1)

			for id, ticket := range []fixture.Ticket{
				{Votes: number(10)},
				{Votes: number(-10)},
				{Votes: number(9)},
				{},
			} {
				ticket.ID, ticket.Ref = first+int64(id), uuid.New()
				ticket.Amount = decimal.RequireFromString(tc.amount)
				require.NoError(t, db.Tickets.Insert(ctx, &ticket))
			}

			_, err := db.Tickets.Where(ant.Gte(&fixture.Tickets.ID, first)).
				Update(ctx, ant.SetExpr(field, tc.value))
			require.NoError(t, err, tc.name)

			for i, votes := range want {
				ticket, err := db.Tickets.Find(ctx, first+int64(i))
				require.NoError(t, err, "%s, ticket %d", tc.name, i+1)
				require.Equal(t, votes, ticket.Votes, "%s, ticket %d", tc.name, i+1)
			}
		}
	})
}

// A count past the integers a float holds keeps every digit where the value written
// is whole, whether it is computed with a decimal or stepped (#899).
func TestConformanceSettingALargeIntegerKeepsItsDigits(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)
		id := int64(1<<53 + 1)

		require.NoError(t, db.Tickets.Insert(ctx, &fixture.Ticket{
			ID:     id,
			Ref:    uuid.New(),
			Amount: decimal.NewFromInt(1),
		}))

		field := &fixture.Tickets.ID

		for _, step := range []struct {
			name string
			set  ant.Assignment
			want int64
		}{
			{
				"times a decimal",
				ant.SetExpr(field, ant.Col(field).TimesExpr(ant.Col(&fixture.Tickets.Amount))),
				id,
			},
			{"Inc", ant.Inc(field, 2), id + 2},
			{"Dec", ant.Dec(field, 2), id},
		} {
			_, err := db.Tickets.Where(ant.Gt(field, 0)).Update(ctx, step.set)
			require.NoError(t, err, step.name)

			_, err = db.Tickets.Find(ctx, step.want)
			require.NoError(t, err, step.name)
		}
	})
}

// Inc and Dec step an integer column by a whole number, so the sum has no fraction
// to round on SQLite, and the SQL stays as short as on the other databases.
func TestConformanceAnIntegerStepIsNotRounded(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)
		ticket := db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(1)))

		for name, set := range map[string]ant.Assignment{
			"Inc":               ant.Inc(&fixture.Tickets.ID, 1),
			"Dec":               ant.Dec(&fixture.Tickets.ID, 1),
			"a nullable column": ant.Inc(&fixture.Tickets.Votes, 1),
			"a whole float":     ant.Inc(&fixture.Tickets.Votes, 2.0),
		} {
			text, _, err := ticket.UpdateSQL(ctx, set)
			require.NoError(t, err, name)
			require.NotContains(t, text, "ROUND", name)
		}
	})
}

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
