package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Shelf holds shelves of its own, so that a write can read the rows it changes.
type Shelf struct {
	ID       int64
	Name     string `ant:"unique"`
	ParentID *int64
	Inside   []Shelf
	Books    int
	Before   int
	Version  int `ant:"version"`
}

func (Shelf) Configure(b *ant.ModelBuilder[Shelf]) {
	b.HasMany(&Shelves.Inside).ForeignKey(&Shelves.ParentID).NoForeignKey()
}

type ShelfDB struct {
	ant.Context
	Shelves ant.Table[Shelf]
}

var Shelves = ant.Fields[Shelf]()

// An UPDATE or DELETE reads every row as it was before the statement, as the SQL
// standard has it. MySQL and MariaDB run SET from left to right, and they and
// SQLite show a subquery the rows changed so far, so ant writes such statements
// another way there. Each of these changed the wrong rows, or gave them the wrong
// values, on at least one of them.
func TestConformanceWritesReadTheRowsAsTheyWere(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[ShelfDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		// fresh seeds a with b inside it, and b with c. The keys fall as the
		// shelves get deeper, so a shelf is written before the one around it.
		fresh := func(t *testing.T) (a, b, c *Shelf) {
			t.Helper()

			_, err := db.Shelves.AllRows().Delete(ctx)
			require.NoError(t, err)

			c = &Shelf{Name: "c", Books: 3, Before: 30}
			b = &Shelf{Name: "b", Books: 2, Before: 20}
			a = &Shelf{Name: "a", Books: 1, Before: 10}

			for _, s := range []*Shelf{c, b, a} {
				require.NoError(t, db.Shelves.Insert(ctx, s))
			}

			for _, s := range []struct{ child, parent *Shelf }{{b, a}, {c, b}} {
				_, err := db.Shelves.Where(ant.Eq(&Shelves.ID, s.child.ID)).
					Update(ctx, ant.Set(&Shelves.ParentID, &s.parent.ID))
				require.NoError(t, err)
			}

			return a, b, c
		}

		// books returns what each shelf says it holds, and held before.
		books := func(t *testing.T) map[string][2]int {
			t.Helper()

			all, err := db.Shelves.NoTracking().All(ctx)
			require.NoError(t, err)

			out := map[string][2]int{}

			for _, s := range all {
				out[s.Name] = [2]int{s.Books, s.Before}
			}

			return out
		}

		t.Run("a value reads a column that is assigned before it", func(t *testing.T) {
			fresh(t)

			_, err := db.Shelves.AllRows().Update(
				ctx,
				ant.Inc(&Shelves.Books, 100),
				ant.SetExpr(&Shelves.Before, ant.Col(&Shelves.Books)),
			)
			require.NoError(t, err)

			require.Equal(
				t,
				map[string][2]int{"a": {101, 1}, "b": {102, 2}, "c": {103, 3}},
				books(t),
			)
		})

		t.Run("raw SQL reads a column that is assigned before it", func(t *testing.T) {
			fresh(t)

			_, err := db.Shelves.AllRows().Update(
				ctx,
				ant.Set(&Shelves.Books, 0),
				ant.SetExpr(&Shelves.Before, ant.SQL[int]("books + 1")),
			)
			require.NoError(t, err)
			require.Equal(t, map[string][2]int{"a": {0, 2}, "b": {0, 3}, "c": {0, 4}}, books(t))
		})

		t.Run("two columns trade places", func(t *testing.T) {
			fresh(t)

			_, err := db.Shelves.AllRows().Update(
				ctx,
				ant.SetExpr(&Shelves.Books, ant.Col(&Shelves.Before)),
				ant.SetExpr(&Shelves.Before, ant.Col(&Shelves.Books)),
			)
			require.NoError(t, err)
			require.Equal(t, map[string][2]int{"a": {10, 1}, "b": {20, 2}, "c": {30, 3}}, books(t))
		})

		t.Run("a value reads rows the statement changes", func(t *testing.T) {
			a, _, _ := fresh(t)

			_, err := db.Shelves.Where(ant.Lte(&Shelves.ID, a.ID)).Update(
				ctx,
				ant.SetExpr(&Shelves.Books, ant.SumRelated(&Shelves.Inside, &Shelves.Books)),
				ant.SetExpr(&Shelves.Before, ant.Col(&Shelves.Books)),
			)
			require.NoError(t, err)
			require.Equal(t, map[string][2]int{"a": {2, 1}, "b": {3, 2}, "c": {0, 3}}, books(t))
		})

		t.Run("a condition reads rows the statement changes", func(t *testing.T) {
			fresh(t)

			// c is emptied first, and b still counts as one with a full shelf.
			full := ant.Has(&Shelves.Inside, ant.Gt(&Shelves.Books, 0))

			_, err := db.Shelves.Where(ant.Or(full, ant.Eq(&Shelves.Name, "c"))).
				Update(ctx, ant.Set(&Shelves.Books, 0))
			require.NoError(t, err)
			require.Equal(t, map[string][2]int{"a": {0, 10}, "b": {0, 20}, "c": {0, 30}}, books(t))
		})

		t.Run("a delete whose condition reads rows it removes", func(t *testing.T) {
			fresh(t)

			n, err := db.Shelves.Where(ant.Or(
				ant.Has(&Shelves.Inside),
				ant.Eq(&Shelves.Name, "c"),
			)).Delete(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 3, n)
			require.Empty(t, books(t))
		})

		// MySQL drops the subquery as it sees that the list is empty, and then
		// refused the write.
		t.Run("a condition with an empty list around a read of the table", func(t *testing.T) {
			fresh(t)

			n, err := db.Shelves.Where(
				ant.In[string](&Shelves.Name),
				ant.Has(
					&Shelves.Inside,
					ant.CountRelated(&Shelves.Inside).Gt(0),
				),
			).Update(ctx, ant.Set(&Shelves.Books, 0))
			require.NoError(t, err)
			require.Zero(t, n)
		})

		t.Run(
			"an upsert whose value reads a column that is assigned before it",
			func(t *testing.T) {
				fresh(t)

				moved := ant.OnConflict(&Shelves.Name).
					DoUpdate(ant.F(&Shelves.Books)).
					Set(ant.SetExpr(&Shelves.Before, ant.Col(&Shelves.Books)))

				_, err := db.Shelves.Upsert(ctx, &Shelf{Name: "a", Books: 7}, moved)

				if !fixture.Has(target, dialect.OnConflict) {
					require.ErrorIs(t, err, ant.ErrUnsupported)

					return
				}

				require.NoError(t, err)
				require.Equal(t, [2]int{7, 1}, books(t)["a"])
			},
		)

		t.Run("an upsert whose columns trade places", func(t *testing.T) {
			fresh(t)

			traded := ant.OnConflict(&Shelves.Name).Set(
				ant.SetExpr(&Shelves.Books, ant.Col(&Shelves.Before)),
				ant.SetExpr(&Shelves.Before, ant.Col(&Shelves.Books)),
			)

			_, err := db.Shelves.Upsert(ctx, &Shelf{Name: "a"}, traded)

			switch target.Name {
			case "mysql", "mariadb", "sqlserver":
				require.ErrorIs(t, err, ant.ErrUnsupported)
				require.Equal(t, [2]int{1, 10}, books(t)["a"])
			default:
				require.NoError(t, err)
				require.Equal(t, [2]int{10, 1}, books(t)["a"])
			}
		})
	})
}
