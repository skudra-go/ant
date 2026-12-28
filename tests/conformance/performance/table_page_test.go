package performance

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type Shelf struct {
	Aisle  int64
	Number int64
	Label  string
}

func (Shelf) Configure(b *ant.ModelBuilder[Shelf]) {
	s := ant.Fields[Shelf]()

	b.CompositeKey(ant.F(&s.Aisle), ant.F(&s.Number))
}

type Reading struct {
	Celsius int64
}

func (Reading) Configure(b *ant.ModelBuilder[Reading]) { b.NoKey() }

type ShelfDB struct {
	ant.Context
	Shelves  ant.Table[Shelf]
	Readings ant.Table[Reading]
}

// A page of a table is in the order of its whole key, so the pages hold every row
// once. A model without a key has no such order.
func TestConformanceTablePageOrder(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		target.Connect(t)

		db, err := ant.Wrap[ShelfDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(t, db.Shelves.Insert(ctx,
			&Shelf{Aisle: 2, Number: 1, Label: "c"},
			&Shelf{Aisle: 1, Number: 2, Label: "b"},
			&Shelf{Aisle: 2, Number: 2, Label: "d"},
			&Shelf{Aisle: 1, Number: 1, Label: "a"},
		))

		var numbered, seeked []string

		cursor := ""

		for number := range 2 {
			page, err := db.Shelves.Page(ctx, number+1, 2)
			require.NoError(t, err)
			require.EqualValues(t, 4, page.Total)

			next, err := db.Shelves.After(ctx, cursor, 2)
			require.NoError(t, err)

			cursor = next.Next

			for i := range page.Items {
				numbered = append(numbered, page.Items[i].Label)
				seeked = append(seeked, next.Items[i].Label)
			}
		}

		require.Equal(t, []string{"a", "b", "c", "d"}, numbered)
		require.Equal(t, numbered, seeked)

		_, err = db.Readings.Page(ctx, 1, 2)
		require.ErrorIs(t, err, ant.ErrNoKey)
		_, err = db.Readings.After(ctx, "", 2)
		require.ErrorIs(t, err, ant.ErrNoKey)
	})
}
