package querying

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// requireDecimal checks a decimal exactly, except on SQLite, which has no
// decimal type: a NUMERIC column with a fraction holds a REAL, so a sum of them
// is a float's, to two places.
func requireDecimal(
	t *testing.T,
	target testdb.Target,
	want string,
	got decimal.Decimal,
	msg string,
) {
	t.Helper()

	if target.Name == "sqlite" {
		got = got.Round(2)
	}

	require.True(
		t,
		decimal.RequireFromString(want).Equal(got),
		"%s: got %s, want %s",
		msg,
		got,
		want,
	)
}

// Ordering, comparing, text, arithmetic, dates and aggregates take a column of
// any type the database can work with: a pointer, an sql.Null, a uuid, a
// decimal or ant.DeletedAt, not only the plain types Go can order (#171, #174).
func TestConformanceHelpersTakeAnyColumn(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := fixture.OpenTickets(t, target)
		ctx := t.Context()

		past := time.Date(2020, 3, 4, 5, 6, 7, 0, time.UTC)
		future := time.Date(2100, 1, 2, 3, 4, 5, 0, time.UTC)
		ann, bob := "Ann", "bob"
		five := 5

		require.NoError(t, db.Tickets.Insert(ctx,
			&fixture.Ticket{
				ID:     1,
				DueAt:  &past,
				Nick:   &ann,
				Votes:  &five,
				Ref:    uuid.MustParse("00000000-0000-0000-0000-000000000003"),
				Amount: decimal.RequireFromString("12.50"),
				Score:  sql.Null[float64]{V: 2, Valid: true},
			},
			&fixture.Ticket{
				ID:     2,
				DueAt:  &future,
				Nick:   &bob,
				Ref:    uuid.MustParse("00000000-0000-0000-0000-000000000001"),
				Amount: decimal.RequireFromString("3.25"),
				Score:  sql.Null[float64]{V: 1, Valid: true},
			},
			&fixture.Ticket{
				ID:     3,
				Ref:    uuid.MustParse("00000000-0000-0000-0000-000000000002"),
				Amount: decimal.RequireFromString("7.00"),
			},
		))

		require.NoError(t, db.TicketNotes.Insert(ctx,
			&fixture.TicketNote{
				ID:       10,
				TicketID: 1,
				At:       &past,
				AtValue:  past,
				Seen:     sql.Null[time.Time]{V: past, Valid: true},
				Legacy:   sql.NullTime{Time: past, Valid: true},
				Cost:     decimal.RequireFromString("1.10"),
			},
			&fixture.TicketNote{
				ID:       11,
				TicketID: 1,
				At:       &future,
				AtValue:  future,
				Seen:     sql.Null[time.Time]{V: future, Valid: true},
				Legacy:   sql.NullTime{Time: future, Valid: true},
				Cost:     decimal.RequireFromString("2.20"),
			},
			&fixture.TicketNote{
				ID:       12,
				TicketID: 2,
				AtValue:  past,
				Cost:     decimal.RequireFromString("4.00"),
			},
		))

		known := db.Tickets.Where(ant.IsNotNull(&fixture.Tickets.DueAt))

		t.Run("order by", func(t *testing.T) {
			got, err := known.OrderBy(&fixture.Tickets.DueAt).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{1, 2}, fixture.RowIDs(got, fixture.TicketID), "*time.Time")

			got, err = known.OrderByDesc(&fixture.Tickets.DueAt).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{2, 1}, fixture.RowIDs(got, fixture.TicketID))

			got, err = db.Tickets.OrderBy(&fixture.Tickets.Ref).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{2, 3, 1}, fixture.RowIDs(got, fixture.TicketID), "uuid.UUID")

			got, err = db.Tickets.OrderByDesc(&fixture.Tickets.Amount).All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{1, 3, 2},
				fixture.RowIDs(got, fixture.TicketID),
				"decimal.Decimal",
			)

			got, err = db.Tickets.Where(ant.IsNotNull(&fixture.Tickets.Score)).
				OrderBy(&fixture.Tickets.Score).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{2, 1},
				fixture.RowIDs(got, fixture.TicketID),
				"sql.Null[float64]",
			)

			got, err = db.Tickets.Query().
				OrderBy(&fixture.Tickets.DeletedAt).
				ThenByDesc(&fixture.Tickets.Ref).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{1, 3, 2},
				fixture.RowIDs(got, fixture.TicketID),
				"ant.DeletedAt, then a uuid",
			)

			got, err = known.Latest(&fixture.Tickets.DueAt).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{2, 1}, fixture.RowIDs(got, fixture.TicketID), "Latest")

			got, err = known.Oldest(&fixture.Tickets.DueAt).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{1, 2}, fixture.RowIDs(got, fixture.TicketID), "Oldest")

			notes, err := db.Tickets.Query().
				JoinMany(&fixture.Tickets.Notes).
				Where(ant.IsNotNull(&fixture.TicketNotes.At)).
				OrderByDesc(&fixture.TicketNotes.At).
				Select(func(_ *fixture.Ticket, n *fixture.TicketNote) int64 { return n.ID }).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{11, 10}, notes, "a join's OrderBy")
		})

		t.Run("compare", func(t *testing.T) {
			now := time.Now()

			got, err := db.Tickets.Where(ant.Lt(&fixture.Tickets.DueAt, &now)).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{1}, fixture.RowIDs(got, fixture.TicketID), "Lt on *time.Time")

			got, err = db.Tickets.Where(ant.Gte(&fixture.Tickets.DueAt, &now)).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{2}, fixture.RowIDs(got, fixture.TicketID), "Gte on *time.Time")

			got, err = db.Tickets.Where(ant.Gt(&fixture.Tickets.Amount, decimal.NewFromInt(5))).
				OrderBy(&fixture.Tickets.ID).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{1, 3},
				fixture.RowIDs(got, fixture.TicketID),
				"Gt on decimal.Decimal",
			)

			got, err = db.Tickets.Where(ant.Lte(&fixture.Tickets.Score, sql.Null[float64]{V: 1, Valid: true})).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{2},
				fixture.RowIDs(got, fixture.TicketID),
				"Lte on sql.Null[float64]",
			)

			got, err = db.Tickets.Where(ant.Between(
				&fixture.Tickets.Ref,
				uuid.MustParse("00000000-0000-0000-0000-000000000002"),
				uuid.MustParse("00000000-0000-0000-0000-000000000003"),
			)).
				OrderBy(&fixture.Tickets.ID).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{1, 3},
				fixture.RowIDs(got, fixture.TicketID),
				"Between on uuid.UUID",
			)

			nothing, err := db.Tickets.Where(ant.Gt(&fixture.Tickets.DueAt, (*time.Time)(nil))).
				All(ctx)
			require.NoError(t, err)
			require.Empty(t, nothing, "a comparison with NULL matches nothing, as in SQL")
		})

		t.Run("dates", func(t *testing.T) {
			got, err := db.Tickets.Where(ant.Past(&fixture.Tickets.DueAt)).All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{1},
				fixture.RowIDs(got, fixture.TicketID),
				"Past on *time.Time",
			)

			got, err = db.Tickets.Where(ant.Future(&fixture.Tickets.DueAt)).All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]int64{2},
				fixture.RowIDs(got, fixture.TicketID),
				"Future on *time.Time",
			)

			got, err = db.Tickets.Where(ant.Past(&fixture.Tickets.DeletedAt)).All(ctx)
			require.NoError(t, err)
			require.Empty(t, got, "Past on ant.DeletedAt")

			today, err := db.Tickets.Where(ant.Today(&fixture.Tickets.DueAt)).All(ctx)

			if fixture.Has(target, dialect.DateCast) {
				require.NoError(t, err)
				require.Empty(t, today)
			} else {
				require.ErrorIs(t, err, ant.ErrUnsupported)
			}

			type year struct{ Year float64 }

			Y := ant.Fields[year]()
			years, err := ant.Project[year](
				known.OrderBy(&fixture.Tickets.ID),
				ant.IntoExpr(&Y.Year, ant.DatePart(&fixture.Tickets.DueAt, "year")),
			).
				All(ctx)

			if fixture.Has(target, dialect.DatePart) {
				require.NoError(t, err)
				require.Equal(t, []year{{2020}, {2100}}, years, "DatePart on *time.Time")
			} else {
				require.ErrorIs(t, err, ant.ErrUnsupported)
			}
		})

		t.Run("text", func(t *testing.T) {
			got, err := db.Tickets.Where(ant.Like(&fixture.Tickets.Nick, "A%")).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{1}, fixture.RowIDs(got, fixture.TicketID), "Like on *string")

			got, err = db.Tickets.Where(ant.ILike(&fixture.Tickets.Nick, "B%")).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{2}, fixture.RowIDs(got, fixture.TicketID), "ILike on *string")

			lowered := "ann"
			got, err = db.Tickets.Where(ant.Lower(&fixture.Tickets.Nick).Eq(&lowered)).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []int64{1}, fixture.RowIDs(got, fixture.TicketID), "Lower on *string")

			type text struct {
				Upper  *string
				Length int
			}

			X := ant.Fields[text]()
			out, err := ant.Project[text](
				db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(2))),
				ant.IntoExpr(&X.Upper, ant.Upper(&fixture.Tickets.Nick)),
				ant.IntoExpr(&X.Length, ant.Length(&fixture.Tickets.Nick)),
			).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, out, 1)
			require.Equal(t, "BOB", *out[0].Upper, "Upper on *string")
			require.Equal(t, 3, out[0].Length, "Length on *string")
		})

		t.Run("aggregates", func(t *testing.T) {
			sum, err := ant.SumOf(ctx, db.Tickets.Query(), &fixture.Tickets.Amount)
			require.NoError(t, err)
			requireDecimal(t, target, "22.75", sum, "SumOf on decimal.Decimal")

			most, err := ant.MaxOf(ctx, db.Tickets.Query(), &fixture.Tickets.Amount)
			require.NoError(t, err)
			requireDecimal(t, target, "12.50", most, "MaxOf on decimal.Decimal")

			least, err := ant.MinOf(ctx, db.Tickets.Query(), &fixture.Tickets.Amount)
			require.NoError(t, err)
			requireDecimal(t, target, "3.25", least, "MinOf on decimal.Decimal")

			avg, err := ant.AvgOf(ctx, db.Tickets.Query(), &fixture.Tickets.Amount)
			require.NoError(t, err)
			require.InDelta(t, 22.75/3, avg, 0.001, "AvgOf on decimal.Decimal")

			votes, err := ant.SumOf(ctx, db.Tickets.Query(), &fixture.Tickets.Votes)
			require.NoError(t, err)
			require.NotNil(t, votes)
			require.Equal(t, 5, *votes, "SumOf on *int")

			none, err := ant.SumOf(
				ctx,
				db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(3))),
				&fixture.Tickets.Votes,
			)
			require.NoError(t, err)
			require.Nil(t, none, "the sum of NULLs is NULL, which a *int reads as nil")

			first, err := ant.MinOf(ctx, db.Tickets.Query(), &fixture.Tickets.Nick)
			require.NoError(t, err)
			require.Equal(t, "Ann", *first, "MinOf on *string")

			type totals struct {
				Sum   decimal.Decimal
				Votes *int
				Least decimal.Decimal
				Avg   float64
			}

			S := ant.Fields[totals]()
			rows, err := ant.Project[totals](db.Tickets.Query(),
				ant.IntoExpr(&S.Sum, ant.Sum(&fixture.Tickets.Amount)),
				ant.IntoExpr(&S.Votes, ant.Sum(&fixture.Tickets.Votes)),
				ant.IntoExpr(&S.Least, ant.Min(&fixture.Tickets.Amount)),
				ant.IntoExpr(&S.Avg, ant.Avg(&fixture.Tickets.Score)),
			).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			requireDecimal(t, target, "22.75", rows[0].Sum, "Sum on decimal.Decimal")
			require.Equal(t, 5, *rows[0].Votes, "Sum on *int")
			requireDecimal(t, target, "3.25", rows[0].Least, "Min on decimal.Decimal")
			require.InDelta(t, 1.5, rows[0].Avg, 0.001, "Avg on sql.Null[float64]")
		})

		// SQLite returns an aggregate of a time column as text, without the
		// declared type that tells its driver to decode a time (#317).
		t.Run("time aggregates", func(t *testing.T) {
			latest, err := ant.MaxOf(ctx, db.Tickets.Query(), &fixture.Tickets.DueAt)
			require.NoError(t, err)
			require.NotNil(t, latest)
			require.True(t, future.Equal(*latest), "MaxOf on *time.Time: %v", latest)

			earliest, err := ant.MinOf(ctx, db.Tickets.Query(), &fixture.Tickets.DueAt)
			require.NoError(t, err)
			require.NotNil(t, earliest)
			require.True(t, past.Equal(*earliest), "MinOf on *time.Time: %v", earliest)

			latestValue, err := ant.MaxOf(ctx, db.TicketNotes.Query(), &fixture.TicketNotes.AtValue)
			require.NoError(t, err)
			require.True(t, future.Equal(latestValue), "MaxOf on time.Time: %v", latestValue)

			earliestValue, err := ant.MinOf(
				ctx,
				db.TicketNotes.Query(),
				&fixture.TicketNotes.AtValue,
			)
			require.NoError(t, err)
			require.True(t, past.Equal(earliestValue), "MinOf on time.Time: %v", earliestValue)

			latestNull, err := ant.MaxOf(ctx, db.TicketNotes.Query(), &fixture.TicketNotes.Seen)
			require.NoError(t, err)
			require.True(t, latestNull.Valid)
			require.True(t, future.Equal(latestNull.V), "MaxOf on sql.Null[time.Time]")

			earliestNull, err := ant.MinOf(ctx, db.TicketNotes.Query(), &fixture.TicketNotes.Seen)
			require.NoError(t, err)
			require.True(t, earliestNull.Valid)
			require.True(t, past.Equal(earliestNull.V), "MinOf on sql.Null[time.Time]")

			latestLegacy, err := ant.MaxOf(ctx, db.TicketNotes.Query(), &fixture.TicketNotes.Legacy)
			require.NoError(t, err)
			require.True(t, latestLegacy.Valid)
			require.True(t, future.Equal(latestLegacy.Time), "MaxOf on sql.NullTime")

			earliestLegacy, err := ant.MinOf(
				ctx,
				db.TicketNotes.Query(),
				&fixture.TicketNotes.Legacy,
			)
			require.NoError(t, err)
			require.True(t, earliestLegacy.Valid)
			require.True(t, past.Equal(earliestLegacy.Time), "MinOf on sql.NullTime")

			type times struct {
				Latest   *time.Time
				Earliest *time.Time
			}

			M := ant.Fields[times]()
			rows, err := ant.Project[times](db.Tickets.Query(),
				ant.IntoExpr(&M.Latest, ant.Max(&fixture.Tickets.DueAt)),
				ant.IntoExpr(&M.Earliest, ant.Min(&fixture.Tickets.DueAt)),
			).
				All(ctx)
			require.NoError(t, err)
			require.True(t, future.Equal(*rows[0].Latest), "Max on *time.Time")
			require.True(t, past.Equal(*rows[0].Earliest), "Min on *time.Time")

			got, err := db.Tickets.OrderBy(&fixture.Tickets.ID).
				With(&fixture.Tickets.NoteLast, ant.MaxRelated(&fixture.Tickets.Notes, &fixture.TicketNotes.At)).
				With(&fixture.Tickets.NoteFirst, ant.MinRelated(&fixture.Tickets.Notes, &fixture.TicketNotes.Seen)).
				With(&fixture.Tickets.NoteLegacy, ant.MinRelated(&fixture.Tickets.Notes, &fixture.TicketNotes.Legacy)).
				All(ctx)
			require.NoError(t, err)
			require.True(t, got[0].NoteLast.Valid)
			require.True(t, future.Equal(*got[0].NoteLast.V), "MaxRelated on *time.Time")
			require.True(t, got[0].NoteFirst.Valid)
			require.True(t, got[0].NoteFirst.V.Valid)
			require.True(t, past.Equal(got[0].NoteFirst.V.V), "MinRelated on sql.Null[time.Time]")
			require.True(t, got[0].NoteLegacy.Valid)
			require.True(t, got[0].NoteLegacy.V.Valid)
			require.True(t, past.Equal(got[0].NoteLegacy.V.Time), "MinRelated on sql.NullTime")
			require.False(t, got[2].NoteLast.Valid)

			deleted := ant.DeletedAt{Null: sql.Null[time.Time]{V: past, Valid: true}}
			require.NoError(t, db.Tickets.Insert(ctx, &fixture.Ticket{
				ID:        4,
				Ref:       uuid.MustParse("00000000-0000-0000-0000-000000000004"),
				Amount:    decimal.RequireFromString("1.00"),
				DeletedAt: deleted,
			}))

			defer func() {
				_, _ = target.DB.ExecContext(
					context.Background(),
					"DELETE FROM tickets WHERE id = 4",
				)
			}()

			latestDeleted, err := ant.MaxOf(
				ctx,
				db.Tickets.WithDeleted(),
				&fixture.Tickets.DeletedAt,
			)
			require.NoError(t, err)
			require.True(t, latestDeleted.Valid)
			require.True(t, past.Equal(latestDeleted.V), "MaxOf on ant.DeletedAt")

			earliestDeleted, err := ant.MinOf(
				ctx,
				db.Tickets.WithDeleted(),
				&fixture.Tickets.DeletedAt,
			)
			require.NoError(t, err)
			require.True(t, earliestDeleted.Valid)
			require.True(t, past.Equal(earliestDeleted.V), "MinOf on ant.DeletedAt")
		})

		t.Run("related", func(t *testing.T) {
			got, err := db.Tickets.OrderBy(&fixture.Tickets.ID).
				With(&fixture.Tickets.NoteTotal, ant.SumRelated(&fixture.Tickets.Notes, &fixture.TicketNotes.Cost)).
				With(&fixture.Tickets.NoteMost, ant.MaxRelated(&fixture.Tickets.Notes, &fixture.TicketNotes.Cost)).
				With(&fixture.Tickets.NoteAvg, ant.AvgRelated(&fixture.Tickets.Notes, &fixture.TicketNotes.Cost)).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, 3)
			requireDecimal(t, target, "3.30", got[0].NoteTotal, "SumRelated on decimal.Decimal")
			requireDecimal(t, target, "2.20", got[0].NoteMost.V, "MaxRelated on decimal.Decimal")
			require.InDelta(t, 1.65, got[0].NoteAvg.V, 0.001, "AvgRelated on decimal.Decimal")
			requireDecimal(t, target, "0", got[2].NoteTotal, "SumRelated with no rows")
			require.False(t, got[2].NoteMost.Valid)

			ticket, err := db.Tickets.Query().
				IncludeOne(&fixture.Tickets.LastNote).
				Find(ctx, int64(1))
			require.NoError(t, err)
			require.NotNil(t, ticket.LastNote)
			require.Equal(t, int64(11), ticket.LastNote.ID, "RelationBuilder.Latest on *time.Time")
		})

		t.Run("increments", func(t *testing.T) {
			_, err := db.Tickets.Where(ant.In(&fixture.Tickets.ID, int64(1), int64(2))).
				Update(ctx, ant.Inc(&fixture.Tickets.Votes, 1))
			require.NoError(t, err)

			_, err = db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(3))).
				Update(ctx, ant.Dec(&fixture.Tickets.Votes, 2))
			require.NoError(t, err)

			_, err = db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(1))).
				Update(ctx, ant.Inc(&fixture.Tickets.Amount, decimal.RequireFromString("0.25")))
			require.NoError(t, err)

			_, err = db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(2))).
				Update(ctx, ant.Dec(&fixture.Tickets.Score, 0.5))
			require.NoError(t, err)

			got, err := db.Tickets.OrderBy(&fixture.Tickets.ID).All(ctx)
			require.NoError(t, err)
			require.Equal(t, 6, *got[0].Votes, "Inc on *int")
			require.Equal(t, 1, *got[1].Votes, "Inc on a NULL *int counts from 0")
			require.Equal(t, -2, *got[2].Votes, "Dec on a NULL *int counts from 0")
			requireDecimal(t, target, "12.75", got[0].Amount, "Inc on decimal.Decimal")
			require.InDelta(t, 0.5, got[1].Score.V, 0.001, "Dec on sql.Null[float64]")

			// A whole float is a whole step, as Inc[V Number] took the constant 2.0.
			_, err = db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(1))).
				Update(ctx, ant.Inc(&fixture.Tickets.Votes, 2.0))
			require.NoError(t, err)

			// An integer column would round a fraction away.
			_, err = db.Tickets.Where(ant.Eq(&fixture.Tickets.ID, int64(1))).
				Update(ctx, ant.Inc(&fixture.Tickets.Votes, 1.5))
			require.ErrorContains(t, err, "not 1.5")

			again, err := db.Tickets.Find(ctx, int64(1))
			require.NoError(t, err)
			require.Equal(t, 8, *again.Votes, "the refused step wrote nothing")
		})
	})
}
