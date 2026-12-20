package value_handling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Reading has an int8 field, which SQL Server's driver sends as an unsigned
// tinyint unless ant widens it.
type Reading struct {
	ID    int64
	Delta int8
	Bias  *int8
}

var Readings = ant.Fields[Reading]()

type ReadingDB struct {
	ant.Context
	Readings ant.Table[Reading]
}

// A negative int8 is stored, matched and read back as itself on every
// database: SQL Server stored -5 as 251 (#459).
func TestConformanceInt8KeepsItsSign(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[ReadingDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(ctx) })

		bias := int8(-7)

		for _, v := range []int8{-128, -1, 127} {
			require.NoError(t, db.Readings.Insert(ctx, &Reading{Delta: v, Bias: &bias}))
		}

		all, err := db.Readings.OrderBy(&Readings.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, all, 3)
		require.Equal(t, []int8{-128, -1, 127}, []int8{all[0].Delta, all[1].Delta, all[2].Delta})
		require.Equal(t, int8(-7), *all[0].Bias)

		n, err := db.Readings.Where(ant.Eq(&Readings.Delta, int8(-1))).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		_, err = db.Readings.Where(ant.Eq(&Readings.Delta, int8(-128))).
			Update(ctx, ant.Set(&Readings.Delta, int8(-100)))
		require.NoError(t, err)

		got, err := ant.Raw[int64](
			db,
			"SELECT COUNT(*) FROM readings WHERE delta = ?",
			int8(-100),
		).First(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, *got)
	})
}
