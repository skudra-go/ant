package querying

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceSets(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		found, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "alice")).
			Union(app.Users.Where(ant.Eq(&fixture.Users.Name, "bob"))).All(ctx)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"alice", "bob"}, fixture.Names(found))
	})
}

// Except finds the rows of a first side that holds one row, wherever its result is
// read. MySQL lost that row when it looked a value up in the result, so a write
// changed nothing and said so without an error (decision 370).
func TestExceptFromOneRow(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		users := fixture.Users

		alice, err := app.Users.Where(ant.Eq(&users.Name, "alice")).Single(ctx)
		require.NoError(t, err)

		post := &fixture.Post{UserID: alice.ID, Title: "Hello"}
		require.NoError(t, app.Posts.Insert(ctx, post))

		none := app.Users.Where(ant.Eq(&users.Name, "nobody"))
		bob := app.Users.Where(ant.Eq(&users.Name, "bob"))

		one := app.Users.Where(ant.Eq(&users.ID, alice.ID))

		queries := map[string]*ant.Query[fixture.User]{
			"key":        one.Except(none),
			"limit":      app.Users.Query().OrderBy(&users.Name).Limit(1).Except(none),
			"twice":      one.Except(none).Except(bob),
			"then union": one.Except(none).Union(none),
			"derived":    app.Users.Query().From(one.Except(none)),
		}

		// SQL Server has no WITH inside a subquery.
		if target.Dialect.Name() != "sqlserver" {
			queries["CTE"] = app.Users.Query().FromCTE("kept", one.Except(none))
		}

		for name, query := range queries {
			t.Run(name, func(t *testing.T) {
				found, err := query.All(ctx)
				require.NoError(t, err)
				require.Equal(t, []string{"alice"}, fixture.Names(found))

				keys := ant.SubOf(query, &users.ID)

				found, err = app.Users.Where(ant.InSub(&users.ID, keys)).All(ctx)
				require.NoError(t, err)
				require.Equal(t, []string{"alice"}, fixture.Names(found))

				others, err := app.Users.Where(ant.NotInSub(&users.ID, keys)).All(ctx)
				require.NoError(t, err)
				require.NotContains(t, fixture.Names(others), "alice")

				pairs, err := ant.LeftJoinSub(
					app.Posts.Query(),
					query,
					ant.EqCol(&fixture.Posts.UserID, &users.ID),
				).
					Select(func(p *fixture.Post, u *fixture.User) bool { return u != nil }).
					All(ctx)
				require.NoError(t, err)
				require.Equal(t, []bool{true}, pairs)

				changed, err := query.AllRows().Update(ctx, ant.Set(&users.Age, 41))
				require.NoError(t, err)
				require.EqualValues(t, 1, changed)
			})
		}

		removed, err := one.Except(none).Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, removed)
	})
}

// A derived query reads only the columns its source returns. As in SQL, the
// first member names the columns and the others contribute by position (#734).
func TestDerivedColumns(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		users := fixture.Users
		names := app.Users.Column(&users.ID).Column(&users.Name)
		alice := names.Where(ant.Eq(&users.Name, "alice"))
		bob := names.Where(ant.Eq(&users.Name, "bob"))
		pair := bob.Union(alice)

		rows, err := pair.OrderBy(&users.Name).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice", "bob"}, fixture.Names(rows))
		require.NotZero(t, rows[0].ID)
		require.Zero(t, rows[0].Age)

		post := &fixture.Post{UserID: rows[0].ID, Title: "Hello"}
		require.NoError(t, app.Posts.Insert(ctx, post))
		row, err := pair.Omit(&users.ID).Include(&users.Posts).OrderBy(&users.Name).First(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"Hello"}, fixture.Titles(row.Posts))

		row, err = pair.Column(&users.Name).OrderBy(&users.Name).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "alice", row.Name)
		require.Zero(t, row.ID)

		row, err = app.Users.Column(&users.Name).From(pair).OrderBy(&users.Name).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "alice", row.Name)
		require.Zero(t, row.ID)

		row, err = app.Users.Query().From(pair.Intersect(alice)).Omit(&users.ID).Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "alice", row.Name)
		require.Zero(t, row.ID)

		row, err = app.Users.Query().FromCTE("n", names).
			Where(ant.Eq(&users.Name, "alice")).Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "alice", row.Name)
		require.Zero(t, row.Age)

		partial := app.Users.Omit(&users.Age)
		row, err = partial.Except(partial.Where(ant.Gt(&users.Age, 25))).Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "bob", row.Name)
		require.Zero(t, row.Age)

		emails := app.Users.Column(&users.ID).Column(&users.Email)
		rows, err = alice.UnionAll(emails.Where(ant.Eq(&users.Name, "bob"))).All(ctx)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"alice", row.Email}, fixture.Names(rows))

		_, err = target.DB.ExecContext(ctx, `CREATE TABLE conf_nodes (
			id BIGINT PRIMARY KEY,
			parent_id BIGINT NULL,
			name VARCHAR(20) NOT NULL)`)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE conf_nodes")
		})

		db, err := ant.Open[fixture.NodeDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		nodes := fixture.Nodes

		_, err = db.Nodes.InsertMany(ctx, []*fixture.Node{
			{ID: 1, Name: "root"},
			{ID: 2, ParentID: new(int64(1)), Name: "a"},
		})
		require.NoError(t, err)

		down, err := db.Nodes.Column(&nodes.ID).Column(&nodes.Name).
			Where(ant.Eq(&nodes.ID, 1)).
			Recursive(&nodes.Children).OrderBy(&nodes.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []*fixture.Node{{ID: 1, Name: "root"}, {ID: 2, Name: "a"}}, down)

		up, err := db.Nodes.Omit(&nodes.Name).Where(ant.Eq(&nodes.ID, 2)).
			RecursiveOne(&nodes.Parent).OrderBy(&nodes.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []*fixture.Node{{ID: 1}, {ID: 2, ParentID: new(int64(1))}}, up)
	})
}

// A set operation's members keep their own ordering and paging: the youngest
// two users, united with the oldest one, are three users, not the youngest of
// all six. Every pair of member shapes is checked against the same rows worked
// out in Go, for each kind of set operation.
func TestConformanceSetMembers(t *testing.T) {
	people := []struct {
		name string
		age  int
	}{{"alice", 30}, {"bob", 25}, {"carol", 35}, {"dan", 40}, {"eve", 20}}

	// pick works out a member's rows in Go, from people sorted by less.
	pick := func(keep func(age int) bool, less func(a, b int) bool, offset, limit int) []string {
		var rows []int

		for i, p := range people {
			if keep(p.age) {
				rows = append(rows, i)
			}
		}

		slices.SortFunc(rows, func(a, b int) int {
			if less(a, b) {
				return -1
			}

			return 1
		})

		rows = rows[min(offset, len(rows)):]

		if limit >= 0 {
			rows = rows[:min(limit, len(rows))]
		}

		out := make([]string, len(rows))

		for i, r := range rows {
			out[i] = people[r].name
		}

		return out
	}

	all := func(int) bool { return true }
	byAge := func(a, b int) bool { return people[a].age < people[b].age }
	byAgeDesc := func(a, b int) bool { return people[a].age > people[b].age }
	byName := func(a, b int) bool { return people[a].name < people[b].name }

	members := []struct {
		name  string
		shape func(q *ant.Query[fixture.User]) *ant.Query[fixture.User]
		rows  []string
	}{
		{
			"filtered",
			func(q *ant.Query[fixture.User]) *ant.Query[fixture.User] {
				return q.Where(ant.Gt(&fixture.Users.Age, 22))
			},
			pick(func(age int) bool { return age > 22 }, byName, 0, -1),
		},
		{
			"youngest two",
			func(q *ant.Query[fixture.User]) *ant.Query[fixture.User] {
				return q.OrderBy(&fixture.Users.Age).Limit(2)
			},
			pick(all, byAge, 0, 2),
		},
		{
			"second oldest",
			func(q *ant.Query[fixture.User]) *ant.Query[fixture.User] {
				return q.OrderByDesc(&fixture.Users.Age).Offset(1).Limit(1)
			},
			pick(all, byAgeDesc, 1, 1),
		},
		{
			"ordered, not paged",
			func(q *ant.Query[fixture.User]) *ant.Query[fixture.User] {
				return q.OrderByDesc(&fixture.Users.Name)
			},
			pick(all, byName, 0, -1),
		},
		{
			"offset alone",
			func(q *ant.Query[fixture.User]) *ant.Query[fixture.User] {
				return q.OrderBy(&fixture.Users.Name).Offset(3)
			},
			pick(all, byName, 3, -1),
		},
		{
			"filtered and paged",
			func(q *ant.Query[fixture.User]) *ant.Query[fixture.User] {
				return q.Where(ant.Lt(&fixture.Users.Age, 30)).
					OrderByDesc(&fixture.Users.Age).
					Limit(1)
			},
			pick(func(age int) bool { return age < 30 }, byAgeDesc, 0, 1),
		},
	}

	kinds := []struct {
		name    string
		combine func(a, b *ant.Query[fixture.User]) *ant.Query[fixture.User]
		rows    func(a, b []string) []string
	}{
		{
			"Union",
			(*ant.Query[fixture.User]).Union[ant.Query[fixture.User]],
			func(a, b []string) []string {
				return slices.Compact(slices.Sorted(slices.Values(append(slices.Clone(a), b...))))
			},
		},
		{
			"UnionAll",
			(*ant.Query[fixture.User]).UnionAll[ant.Query[fixture.User]],
			func(a, b []string) []string {
				return slices.Sorted(slices.Values(append(slices.Clone(a), b...)))
			},
		},
		{
			"Intersect",
			(*ant.Query[fixture.User]).Intersect[ant.Query[fixture.User]],
			func(a, b []string) []string {
				return slices.Sorted(
					slices.Values(slices.DeleteFunc(slices.Clone(a), func(s string) bool {
						return !slices.Contains(b, s)
					})),
				)
			},
		},
		{
			"Except",
			(*ant.Query[fixture.User]).Except[ant.Query[fixture.User]],
			func(a, b []string) []string {
				return slices.Sorted(
					slices.Values(slices.DeleteFunc(slices.Clone(a), func(s string) bool {
						return slices.Contains(b, s)
					})),
				)
			},
		},
	}

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		for _, p := range people {
			fixture.SeedUsers(t, app, p.name, p.age)
		}

		for _, kind := range kinds {
			for _, left := range members {
				for _, right := range members {
					name := kind.name + "/" + left.name + "/" + right.name

					t.Run(name, func(t *testing.T) {
						q := kind.combine(
							left.shape(app.Users.Query()),
							right.shape(app.Users.Query()),
						)

						got, err := q.OrderBy(&fixture.Users.Name).All(ctx)
						require.NoError(t, err)

						want := kind.rows(left.rows, right.rows)
						if want == nil {
							want = []string{}
						}

						require.Equal(t, want, fixture.Names(got))
					})
				}
			}
		}

		youngTwo := app.Users.OrderBy(&fixture.Users.Age).Limit(2)   // eve, bob
		oldest := app.Users.OrderByDesc(&fixture.Users.Age).Limit(1) // dan
		thirty := app.Users.Where(ant.Eq(&fixture.Users.Age, 30))    // alice

		byName := func(t *testing.T, q *ant.Query[fixture.User]) []string {
			t.Helper()

			got, err := q.OrderBy(&fixture.Users.Name).All(ctx)
			require.NoError(t, err)

			return fixture.Names(got)
		}

		t.Run("nested sets", func(t *testing.T) {
			want := []string{"alice", "bob", "dan", "eve"}
			require.Equal(t, want, byName(t, youngTwo.Union(oldest).Union(thirty)))
			require.Equal(t, want, byName(t, youngTwo.Union(oldest.Union(thirty))))
		})

		t.Run("a paged set as a member", func(t *testing.T) {
			firstTwo := youngTwo.Union(oldest).OrderBy(&fixture.Users.Name).Limit(2) // bob, dan
			require.Equal(t, []string{"alice", "bob", "dan"}, byName(t, firstTwo.Union(thirty)))
			require.Equal(t, []string{"bob"}, byName(t, firstTwo.Intersect(youngTwo)))
		})

		t.Run("counted", func(t *testing.T) {
			n, err := youngTwo.Union(oldest).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 3, n)
		})

		// A limit is not a condition, so each side has one for the write guard.
		t.Run("an update changes the members' rows only", func(t *testing.T) {
			adults := app.Users.Where(ant.Gt(&fixture.Users.Age, 0))
			changed, err := adults.OrderBy(&fixture.Users.Age).Limit(2).
				Union(adults.OrderByDesc(&fixture.Users.Age).Limit(1)).
				Update(ctx, ant.Inc(&fixture.Users.Age, 100))
			require.NoError(t, err)
			require.EqualValues(t, 3, changed)

			old, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 100)).
				OrderBy(&fixture.Users.Name).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"bob", "dan", "eve"}, fixture.Names(old))

			_, err = app.Users.Where(ant.Gt(&fixture.Users.Age, 100)).
				Update(ctx, ant.Inc(&fixture.Users.Age, -100))
			require.NoError(t, err)
		})

		t.Run("a delete removes the members' rows only", func(t *testing.T) {
			removed, err := app.Users.OrderBy(&fixture.Users.Age).Limit(3). // eve, bob, alice
											Intersect(app.Users.Where(ant.Gt(&fixture.Users.Age, 22))).
											Delete(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, removed)
			require.Equal(t, []string{"carol", "dan", "eve"}, byName(t, app.Users.Query()))
		})
	})
}

// Scored is a model with a field that only a query fills.
type Scored struct {
	ID    int64
	Name  string
	Score int64 `ant:"computed"`
}

type ScoredDB struct {
	ant.Context
	Scored ant.Table[Scored]
}

var Scores = ant.Fields[Scored]()

type Ranked struct {
	ID    int64
	Score int64 `ant:"computed"`
	Rank  int64 `ant:"computed"`
}

type RankedDB struct {
	ant.Context
	Rows ant.Table[Ranked]
}

func TestSetComputedFields(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[RankedDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		row := &Ranked{}
		require.NoError(t, db.Rows.Insert(ctx, row))

		f := ant.Fields[Ranked]()
		score := ant.Col(&f.ID).Plus(10)
		rank := ant.Col(&f.ID).Plus(20)
		left := db.Rows.With(&f.Score, score).With(&f.Rank, rank)
		right := db.Rows.With(&f.Rank, rank).With(&f.Score, score)
		want := &Ranked{ID: row.ID, Score: row.ID + 10, Rank: row.ID + 20}

		for name, tc := range map[string]struct {
			query *ant.Query[Ranked]
			count int
		}{
			"union":       {left.Union(right), 1},
			"union all":   {left.UnionAll(right), 2},
			"intersect":   {left.Intersect(right), 1},
			"except":      {left.Except(right), 0},
			"paged":       {left.Union(right.Limit(1)), 1},
			"nested":      {right.Union(left.Union(right)), 1},
			"before From": {left.Union(db.Rows.With(&f.Rank, rank).From(left)), 1},
			"after From":  {left.Union(db.Rows.Query().From(left).With(&f.Rank, rank)), 1},
			"explicit":    {left.Union(db.Rows.Query().From(right).Column(&f.ID).Column(&f.Rank).Column(&f.Score)), 1},
		} {
			t.Run(name, func(t *testing.T) {
				rows, err := tc.query.All(ctx)
				require.NoError(t, err)
				require.Len(t, rows, tc.count)

				for _, got := range rows {
					require.Equal(t, want, got)
				}
			})
		}

		different := right.With(&f.Rank, ant.Col(&f.ID).Plus(30))
		rows, err := left.UnionAll(different).OrderBy(&f.Rank).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []*Ranked{want, {ID: row.ID, Score: row.ID + 10, Rank: row.ID + 30}}, rows)

		one := db.Rows.With(&f.Score, score)
		other := db.Rows.With(&f.Rank, rank)

		for _, query := range []*ant.Query[Ranked]{
			one.Union(other),
			one.UnionAll(other),
			one.Intersect(other),
			one.Except(other),
			one.Union(left),
			left.Union(one),
			one.Union(db.Rows.Query()),
			left.Union(right.Omit(&f.ID)),
			one.Union(db.Rows.Query().From(right).Column(&f.ID).Column(&f.Rank)),
			left.Union(db.Rows.Query().From(right).Column(&f.Rank).Column(&f.Score).Column(&f.ID)),
		} {
			_, _, err := query.ToSQL(ctx)
			require.ErrorContains(t, err, "same computed fields")
		}
	})
}

// A derived query reads the columns its source computes, as it reads the
// source's stored ones (#780).
func TestDerivedComputedColumns(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[ScoredDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		ann, bob := &Scored{Name: "ann"}, &Scored{Name: "bob"}
		require.NoError(t, db.Scored.Insert(ctx, ann))
		require.NoError(t, db.Scored.Insert(ctx, bob))

		scored := db.Scored.With(&Scores.Score, ant.Coalesce(&Scores.ID, 0))
		first := scored.Where(ant.Eq(&Scores.Name, "ann"))
		second := scored.Where(ant.Eq(&Scores.Name, "bob"))

		both := []*Scored{
			{ID: ann.ID, Name: "ann", Score: ann.ID},
			{ID: bob.ID, Name: "bob", Score: bob.ID},
		}

		for name, c := range map[string]struct {
			query *ant.Query[Scored]
			want  []*Scored
		}{
			"union":           {first.Union(second), both},
			"union all":       {first.UnionAll(second), both},
			"intersect":       {scored.Intersect(second), both[1:]},
			"except":          {scored.Except(second), both[:1]},
			"from":            {db.Scored.Query().From(scored), both},
			"from CTE":        {db.Scored.Query().FromCTE("scores", scored), both},
			"nested union":    {first.Union(first).Union(second), both},
			"from a union":    {db.Scored.Query().From(first.Union(second)), both},
			"paged member":    {first.Limit(1).Union(second), both},
			"where on it":     {scored.Union(scored).Where(ant.Eq(&Scores.Score, bob.ID)), both[1:]},
			"added condition": {db.Scored.Where(ant.Gt(&Scores.Score, ann.ID)).From(scored), both[1:]},
		} {
			t.Run(name, func(t *testing.T) {
				rows, err := c.query.OrderBy(&Scores.ID).All(ctx)
				require.NoError(t, err)
				require.Equal(t, c.want, rows)
			})
		}

		union := first.Union(second)

		top, err := union.OrderByDesc(&Scores.Score).First(ctx)
		require.NoError(t, err)
		require.Equal(t, both[1], top)

		n, err := union.Where(ant.Gt(&Scores.Score, 0)).Distinct().Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		found, err := union.Where(ant.Lt(&Scores.Score, 0)).Exists(ctx)
		require.NoError(t, err)
		require.False(t, found)
	})
}

// What a derived query says about a computed column wins over its source's,
// whether it says so before From or after it, and leaves the query it was built
// from as it was (#780).
func TestDerivedComputedColumnsReplaced(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[ScoredDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		ann := &Scored{Name: "ann"}
		require.NoError(t, db.Scored.Insert(ctx, ann))

		scored := db.Scored.With(&Scores.Score, ant.Coalesce(&Scores.ID, 0))
		derived := db.Scored.Query().From(scored)
		more := ant.Col(&Scores.ID).Plus(100)
		plain := &Scored{ID: ann.ID, Name: "ann"}

		for name, c := range map[string]struct {
			query *ant.Query[Scored]
			want  *Scored
		}{
			"With after":    {derived.With(&Scores.Score, more), &Scored{ann.ID, "ann", ann.ID + 100}},
			"With before":   {db.Scored.With(&Scores.Score, more).From(scored), &Scored{ann.ID, "ann", ann.ID + 100}},
			"With twice":    {scored.With(&Scores.Score, more), &Scored{ann.ID, "ann", ann.ID + 100}},
			"Column after":  {derived.Column(&Scores.Name), &Scored{Name: "ann"}},
			"Column before": {db.Scored.Column(&Scores.Name).From(scored), &Scored{Name: "ann"}},
			"Column of it":  {derived.Column(&Scores.Score), &Scored{Score: ann.ID}},
			"Omit after":    {derived.Omit(&Scores.Score), plain},
			"Omit before":   {db.Scored.Omit(&Scores.Score).From(scored), plain},
			"From again":    {derived.From(db.Scored.Query()), plain},
		} {
			t.Run(name, func(t *testing.T) {
				row, err := c.query.Single(ctx)
				require.NoError(t, err)
				require.Equal(t, c.want, row)
			})
		}

		only := scored.Omit(&Scores.ID).Omit(&Scores.Name)

		for name, c := range map[string]struct {
			query *ant.Query[Scored]
			want  int64
		}{
			"From":        {db.Scored.Query().From(only), ann.ID},
			"FromCTE":     {db.Scored.Query().FromCTE("scores", only), ann.ID},
			"Union":       {only.Union(only), ann.ID},
			"nested":      {db.Scored.Query().From(only.Union(only)), ann.ID},
			"With":        {db.Scored.Column(&Scores.Score).With(&Scores.Score, more), ann.ID + 100},
			"With before": {db.Scored.With(&Scores.Score, ant.Col(&Scores.Score).Plus(100)).From(derived.Column(&Scores.Score)), ann.ID + 100},
		} {
			t.Run("only computed, "+name, func(t *testing.T) {
				row, err := c.query.Single(ctx)
				require.NoError(t, err)
				require.Equal(t, &Scored{Score: c.want}, row)
			})
		}

		_, err = db.Scored.Query().From(only).Omit(&Scores.Score).All(ctx)
		require.ErrorIs(t, err, ant.ErrNoColumns)

		row, err := derived.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, &Scored{ann.ID, "ann", ann.ID}, row)
	})
}

// IncludeJoined reads the joined row after the computed columns of a derived
// query (#780).
func TestDerivedComputedColumnsWithIncludeJoined(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := fixture.OpenTickets(t, target)
		tickets := fixture.Tickets

		require.NoError(t, db.Tickets.Insert(ctx, &fixture.Ticket{
			ID:     1,
			Ref:    uuid.New(),
			Amount: decimal.NewFromInt(1),
		}))

		require.NoError(t, db.TicketNotes.Insert(ctx, &fixture.TicketNote{
			ID:       10,
			TicketID: 1,
			Cost:     decimal.NewFromInt(4),
		}))

		totaled := db.Tickets.With(
			&tickets.NoteTotal,
			ant.SumRelated(&tickets.Notes, &fixture.TicketNotes.Cost),
		)

		got, err := db.Tickets.Query().From(totaled).IncludeJoined(&tickets.LastNote).Single(ctx)
		require.NoError(t, err)
		require.True(t, got.NoteTotal.Equal(decimal.NewFromInt(4)), got.NoteTotal.String())
		require.NotNil(t, got.LastNote)
		require.EqualValues(t, 10, got.LastNote.ID)
	})
}
