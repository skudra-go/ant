package querying

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceAggregates(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		type row struct {
			Total, Adults, Young int64
			Longest              int
		}

		R := ant.Fields[row]()
		rows, err := ant.Project[row](
			app.Users.Where(ant.Gte(&fixture.Users.Age, 0)),
			ant.IntoExpr(&R.Total, ant.Count()),
			ant.IntoExpr(&R.Adults, ant.Count().Filter(ant.Gte(&fixture.Users.Age, 30))),
			ant.IntoExpr(
				&R.Young,
				ant.CountNonNull(&fixture.Users.Age).Filter(ant.Lt(&fixture.Users.Age, 30)),
			),
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, row{Total: 3, Adults: 2, Young: 1}, rows[0], "FILTER")

		lengths, err := ant.Project[row](app.Users.Where(ant.Eq(&fixture.Users.Name, "carol")),
			ant.IntoExpr(&R.Longest, ant.Length(&fixture.Users.Name))).All(ctx)
		require.NoError(t, err)
		require.Equal(t, 5, lengths[0].Longest, "LENGTH")
	})
}

// An average has a fraction, also over whole numbers. SQL Server's AVG of an
// integer column is an integer unless its argument is cast.
func TestConformanceAverageOfIntegers(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target) // 30, 25, 35
		fixture.SeedUsers(t, app, "dave", 31)
		ctx := t.Context()

		avg, err := ant.AvgOf(ctx, app.Users.Query(), &fixture.Users.Age)
		require.NoError(t, err)
		require.InDelta(t, 30.25, avg, 0.001, "AvgOf")

		byAge := app.Users.OrderBy(&fixture.Users.Age)

		avg, err = ant.AvgOf(ctx, byAge.Limit(2), &fixture.Users.Age)
		require.NoError(t, err)
		require.InDelta(t, 27.5, avg, 0.001, "AvgOf over a subquery")

		type row struct {
			Average float64
			Posts   sql.Null[float64]
		}

		R := ant.Fields[row]()

		grouped, err := ant.Project[row](
			app.Users.Where(ant.Gte(&fixture.Users.Age, 31)).GroupBy(&fixture.Users.Email),
			ant.IntoExpr(&R.Average, ant.Avg(&fixture.Users.Age)),
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, grouped, 2)

		whole, err := ant.Project[row](
			app.Users.Where(ant.Gte(&fixture.Users.Age, 31)),
			ant.IntoExpr(&R.Average, ant.Avg(&fixture.Users.Age)),
		).All(ctx)
		require.NoError(t, err)
		require.InDelta(t, 33, whole[0].Average, 0.001, "a whole average stays whole")

		alice, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "alice")).First(ctx)
		require.NoError(t, err)

		first, second := &fixture.Post{
			UserID: alice.ID,
			Title:  "a",
		}, &fixture.Post{
			UserID: alice.ID,
			Title:  "b",
		}
		require.NoError(t, app.Posts.Insert(ctx, first))
		require.NoError(t, app.Posts.Insert(ctx, second))
		require.EqualValues(t, 1, second.ID-first.ID)

		related, err := ant.Project[row](
			app.Users.Where(ant.Eq(&fixture.Users.Name, "alice")),
			ant.IntoExpr(&R.Posts, ant.AvgRelated(&fixture.Users.Posts, &fixture.Posts.ID)),
		).All(ctx)
		require.NoError(t, err)
		require.InDelta(t, float64(first.ID)+0.5, related[0].Posts.V, 0.001, "AvgRelated")

		filtered, err := ant.Project[row](
			app.Users.Query(),
			ant.IntoExpr(
				&R.Average,
				ant.Avg(&fixture.Users.Age).Filter(ant.Lte(&fixture.Users.Age, 30)),
			),
		).All(ctx)
		require.NoError(t, err)
		require.InDelta(t, 27.5, filtered[0].Average, 0.001, "with a FILTER")
	})
}

// SumOf, AvgOf, MinOf and MaxOf aggregate the rows a Limit, Offset or
// Distinct picks, not the one row the aggregate returns.
func TestConformanceAggregatesOverPage(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		fixture.SeedUsers(t, app, "dave", 30)
		ctx := t.Context()

		byAge := app.Users.Order(
			ant.Col(&fixture.Users.Age).Asc(),
			ant.Col(&fixture.Users.Name).Asc(),
		)

		sum, err := ant.SumOf(ctx, byAge.Limit(1), &fixture.Users.Age)
		require.NoError(t, err)
		require.Equal(t, 25, sum, "SumOf with Limit")

		largest, err := ant.MaxOf(ctx, byAge.Limit(2), &fixture.Users.Age)
		require.NoError(t, err)
		require.Equal(t, 30, largest, "MaxOf with Limit")

		smallest, err := ant.MinOf(ctx, byAge.Offset(1), &fixture.Users.Age)
		require.NoError(t, err)
		require.Equal(t, 30, smallest, "MinOf with Offset")

		avg, err := ant.AvgOf(ctx, byAge.Limit(1).Offset(3), &fixture.Users.Age)
		require.NoError(t, err)
		require.InDelta(t, 35, avg, 0.001, "AvgOf with Limit and Offset")

		none, err := ant.MinOf(ctx, byAge.Offset(10), &fixture.Users.Age)
		require.NoError(t, err)
		require.Zero(t, none, "MinOf past the last row")

		some, err := ant.CountOf(ctx, byAge.Limit(2), &fixture.Users.Age)
		require.NoError(t, err)
		require.EqualValues(t, 2, some, "CountOf with Limit")

		kinds, err := ant.CountOf(
			ctx,
			app.Users.Column(&fixture.Users.Age).Distinct(),
			&fixture.Users.Age,
		)
		require.NoError(t, err)
		require.EqualValues(t, 3, kinds, "CountOf with Distinct")

		distinct, err := ant.SumOf(
			ctx,
			app.Users.Column(&fixture.Users.Age).Distinct(),
			&fixture.Users.Age,
		)
		require.NoError(t, err)
		require.Equal(t, 90, distinct, "SumOf with Distinct")

		all, err := ant.SumOf(ctx, app.Users.Column(&fixture.Users.Age), &fixture.Users.Age)
		require.NoError(t, err)
		require.Equal(t, 120, all, "SumOf without paging")
	})
}

// An expression is a value, so one is safely the base of several others. Filter appended
// to the conditions and models of its base, and a base with three of them has room for a
// fourth: the second aggregate made from it put its condition over the first one's.
func TestConformanceAggregatesShareABase(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target) // alice 30, bob 25, carol 35

		type row struct {
			Young, Old int64
		}

		R := ant.Fields[row]()

		named := ant.Count().Filter(
			ant.Ne(&fixture.Users.Name, "dave"),
			ant.Ne(&fixture.Users.Name, "erin"),
			ant.Ne(&fixture.Users.Name, "frank"),
		)
		young := named.Filter(ant.Lt(&fixture.Users.Age, 30))
		old := named.Filter(ant.Gte(&fixture.Users.Age, 30))

		got, err := ant.Project[row](
			app.Users.Query(),
			ant.IntoExpr(&R.Young, young),
			ant.IntoExpr(&R.Old, old),
		).All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []row{{Young: 1, Old: 2}}, got)
	})
}

// A mistake in an aggregate is the error, whatever is added to the aggregate after it.
// Filter and Over said that they need a function.
func TestConformanceAggregateKeepsItsMistake(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)

		type row struct{ Total int64 }

		var local int64

		R := ant.Fields[row]()
		//antvet:ignore not a probe, on purpose: the test checks the error
		sum := ant.Sum(&local)

		for name, e := range map[string]ant.Expr[int64]{
			"Filter": sum.Filter(ant.Gte(&fixture.Users.Age, 30)),
			"Over":   sum.Over(ant.OrderedBy(ant.Col(&fixture.Users.Age).Asc())),
		} {
			_, err := ant.Project[row](
				app.Users.Query(),
				ant.IntoExpr(&R.Total, e),
			).All(t.Context())
			require.ErrorIs(t, err, ant.ErrNotProbe, name)
			require.NotContains(t, err.Error(), "needs a function", name)
		}
	})
}
