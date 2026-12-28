package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Cart has nothing of its own but its key, which the database makes.
type Cart struct {
	ID    int64
	Items []CartItem
}

type CartItem struct {
	ID     int64
	CartID int64
	Cart   *Cart
	Name   string
}

type CartDB struct {
	ant.Context
	Carts ant.Table[Cart]
	Items ant.Table[CartItem]
}

// A row of only defaults can't share a statement with another. Two of them were
// a syntax error or a panic, and InsertMany failed with one.
func TestConformanceRowsOfOnlyAKeyAreInserted(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[CartDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		seen := map[int64]bool{}

		check := func(t *testing.T, carts []*Cart) {
			t.Helper()

			for _, cart := range carts {
				require.NotZero(t, cart.ID)
				require.False(t, seen[cart.ID], "a key given twice")

				seen[cart.ID] = true
			}

			n, err := db.Carts.Count(ctx)
			require.NoError(t, err)
			require.Equal(t, int64(len(seen)), n)
		}

		// More than five rows ask MySQL how far apart its keys are.
		for _, count := range []int{1, 2, 8} {
			carts := make([]*Cart, count)
			for i := range carts {
				carts[i] = &Cart{}
			}

			require.NoError(t, db.Carts.Insert(ctx, carts...))
			check(t, carts)

			carts = make([]*Cart, count)
			for i := range carts {
				carts[i] = &Cart{}
			}

			n, err := db.Carts.InsertMany(ctx, carts)
			require.NoError(t, err)
			require.Equal(t, int64(count), n)
			check(t, carts)

			s := ant.Session(db)

			carts = make([]*Cart, count)
			for i := range carts {
				carts[i] = &Cart{Items: []CartItem{{Name: "a"}, {Name: "b"}}}
				require.NoError(t, ant.Add(ctx, s, carts[i]))
			}

			require.NoError(t, s.SaveChanges(ctx))
			check(t, carts)

			for _, cart := range carts {
				require.Equal(t, cart.ID, cart.Items[1].CartID)
			}
		}

		// A key given is a column like any other.
		if target.Name != "sqlserver" {
			given := []*Cart{{ID: 1001}, {ID: 1002}}
			require.NoError(t, db.Carts.Insert(ctx, given...))
			check(t, given)
		}
	})
}
