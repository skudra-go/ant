package querying

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type voteTotal struct {
	Votes *int
	Total decimal.Decimal
}

var voteTotals = ant.Fields[voteTotal]()

// A decimal compared with an expression - a SUM in HAVING, an arithmetic
// result, a related aggregate - must compare numerically on every database. On
// SQLite the driver bound the decimal's string Value as TEXT, and an
// expression's result has no affinity to convert it, so `> 10` was never true
// and `< 10` matched everything (#384).
func TestConformanceDecimalComparedWithExpression(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)

		five, six := 5, 6
		require.NoError(t, db.Tickets.Insert(ctx,
			&fixture.Ticket{
				ID:     1,
				Votes:  &five,
				Ref:    uuid.New(),
				Amount: decimal.NewFromInt(15),
			},
			&fixture.Ticket{
				ID:     2,
				Votes:  &five,
				Ref:    uuid.New(),
				Amount: decimal.NewFromInt(15),
			},
			&fixture.Ticket{
				ID:     3,
				Votes:  &six,
				Ref:    uuid.New(),
				Amount: decimal.NewFromInt(30),
			},
		))

		require.NoError(t, db.TicketNotes.Insert(ctx,
			&fixture.TicketNote{ID: 1, TicketID: 1, Cost: decimal.NewFromInt(15)},
			&fixture.TicketNote{ID: 2, TicketID: 1, Cost: decimal.NewFromInt(15)},
			&fixture.TicketNote{ID: 3, TicketID: 3, Cost: decimal.NewFromInt(30)},
		))

		ten, forty, thirty := decimal.NewFromInt(10), decimal.NewFromInt(40), decimal.NewFromInt(30)

		t.Run("having a sum", func(t *testing.T) {
			got, err := ant.Project[voteTotal](
				db.Tickets.GroupBy(&fixture.Tickets.Votes).
					Having(ant.Sum(&fixture.Tickets.Amount).Gt(ten)),
				ant.Into(&voteTotals.Votes, &fixture.Tickets.Votes),
				ant.IntoExpr(&voteTotals.Total, ant.Sum(&fixture.Tickets.Amount)),
			).All(ctx)
			require.NoError(t, err)
			require.Len(t, got, 2)

			none, err := ant.Project[voteTotal](
				db.Tickets.GroupBy(&fixture.Tickets.Votes).
					Having(ant.Sum(&fixture.Tickets.Amount).Lt(ten)),
				ant.Into(&voteTotals.Votes, &fixture.Tickets.Votes),
				ant.IntoExpr(&voteTotals.Total, ant.Sum(&fixture.Tickets.Amount)),
			).All(ctx)
			require.NoError(t, err)
			require.Empty(t, none)
		})

		t.Run("arithmetic", func(t *testing.T) {
			two := decimal.NewFromInt(2)
			got, err := db.Tickets.Where(ant.Col(&fixture.Tickets.Amount).Times(two).Gt(forty)).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{3}, fixture.RowIDs(got, fixture.TicketID))
		})

		t.Run("a related aggregate", func(t *testing.T) {
			got, err := db.Tickets.
				Where(
					ant.SumRelated(&fixture.Tickets.Notes, &fixture.TicketNotes.Cost).Gte(thirty),
				).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{1, 3}, fixture.RowIDs(got, fixture.TicketID))
		})
	})
}
