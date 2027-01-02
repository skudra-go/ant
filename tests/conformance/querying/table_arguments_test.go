package querying

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type Crate struct {
	ID    int64
	Label string
	Size  int
}

func (Crate) Configure(b *ant.ModelBuilder[Crate]) {
	b.Filter("small", func(context.Context) ant.Cond {
		return ant.Lt(&ant.Fields[Crate]().Size, 100)
	})
}

type CrateDB struct {
	ant.Context
	Crates ant.Table[Crate]
}

// crateScope is a named function type, as an application may have for its scopes.
type crateScope func(*ant.Query[Crate]) *ant.Query[Crate]

// requestContext is a context with a type of its own, as web frameworks have.
type requestContext struct{ context.Context }

func bySize(q *ant.Query[Crate]) *ant.Query[Crate] {
	return q.OrderBy(&ant.Fields[Crate]().Size)
}

// firstTwo is a generic scope, whose type argument is inferred from the table.
func firstTwo[T any](q *ant.Query[T]) *ant.Query[T] {
	return q.Limit(2)
}

// The methods of Table and Query have type parameters (decisions 355 and 373), and take
// every argument they took without them: none, a slice, a constant, a named function type,
// a generic function, a comparison, and a context of any type.
func TestConformanceTableAndQueryArguments(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[CrateDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		crates := ant.Fields[Crate]()

		require.NoError(t, db.Crates.Insert(ctx))

		require.NoError(t, db.Crates.Insert(ctx, []*Crate{
			{Label: "c", Size: 3},
			{Label: "a", Size: 1},
			{Label: "b", Size: 2},
			{Label: "huge", Size: 500},
		}...))

		labels := func(q *ant.Query[Crate]) string {
			t.Helper()

			found, err := q.All(&requestContext{ctx})
			require.NoError(t, err)

			all := ""

			for _, crate := range found {
				all += crate.Label
			}

			return all
		}

		var named crateScope = bySize

		conds := []ant.Cond{ant.Gt(&crates.Size, 1), ant.Ne(&crates.Label, "c")}
		terms := []ant.Sort{ant.Col(&crates.Size).Desc()}
		two := 2

		require.Equal(t, "b", labels(db.Crates.Where(conds...)))
		require.Equal(t, "abc", labels(db.Crates.Where().Scope(bySize)))
		require.Equal(t, "cba", labels(db.Crates.Order(terms...)))
		require.Equal(t, "abc", labels(db.Crates.Scope(bySize)))
		require.Equal(t, "abc", labels(db.Crates.Scope(named)))
		require.Equal(t, "ab", labels(db.Crates.Scope(firstTwo).Scope(bySize)))
		require.Equal(t, "ab", labels(db.Crates.Scope(bySize, firstTwo)))
		require.Equal(t, "ab", labels(db.Crates.Limit(two).Scope(named)))
		require.Equal(t, "abchuge", labels(db.Crates.IgnoreFilters("small").Scope(named)))
		require.Equal(t, "abc", labels(db.Crates.AllRows().Scope(named)))

		small := db.Crates.Where(ant.Lt(&crates.Size, 3))
		none := []ant.Cond(nil)

		require.Equal(t, "b", labels(db.Crates.Query().Where(conds...)))
		require.Equal(t, "abc", labels(db.Crates.Query().Where(none...).Where().Scope(named)))
		require.Equal(t, "cba", labels(db.Crates.Query().Order(terms...)))
		require.Equal(t, "ab", labels(db.Crates.Query().Scope(bySize, firstTwo)))
		require.Equal(t, "abc", labels(db.Crates.Query().Scope().OrderBy(&crates.Size)))
		require.Equal(t, "bc", labels(db.Crates.Query().Scope(bySize).Limit(two).Offset(1)))
		require.Equal(t, "ab", labels(small.When(two > 1, bySize)))
		require.Equal(t, "ab", labels(small.When(len(conds) == 2, named)))
		require.Equal(t, "abchuge", labels(db.Crates.Query().IgnoreFilters().Scope(named)))
		require.Equal(t, "ab", labels(db.Crates.Query().From(small).Scope(named)))
		require.Equal(t, "ab", labels(db.Crates.Query().FromCTE("small", small).Scope(named)))

		require.Equal(t, "abc", labels(small.Union(db.Crates.Where(conds[1])).
			UnionAll(db.Crates.Where(ant.Eq(&crates.Label, "c"))).
			Scope(named)))

		require.Equal(t, "ab", labels(small.Tag("small").Hint("none").Scope(named)))

		page, err := db.Crates.Query().Scope(bySize).Page(&requestContext{ctx}, 1, two)
		require.NoError(t, err)
		require.EqualValues(t, 3, page.Total)

		n, err := db.Crates.Count(&requestContext{ctx})
		require.NoError(t, err)
		require.EqualValues(t, 3, n)

		created, isNew, err := db.Crates.FirstOrCreate(
			&requestContext{ctx},
			&Crate{Label: "d", Size: 4},
			ant.Eq(&crates.Label, "d"),
		)
		require.NoError(t, err)
		require.True(t, isNew)
		require.NotZero(t, created.ID)
	})
}
