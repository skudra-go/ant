package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Tick is narrow, so many rows fit one statement's parameters.
type Tick struct {
	ID int64
	N  int
}

func (Tick) Configure(b *ant.ModelBuilder[Tick]) { b.Table("conf_ticks") }

type TickDB struct {
	ant.Context
	Ticks ant.Table[Tick]
}

// A batch larger than one VALUES list takes is split: SQL Server refuses more
// than 1000 rows in one (error 10738), whatever BatchSize says.
func TestInsertManyPastTheRowLimit(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[TickDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		rows := make([]*Tick, 1001)
		for i := range rows {
			rows[i] = &Tick{N: i}
		}

		n, err := db.Ticks.InsertMany(ctx, rows, ant.BatchSize(1500))
		require.NoError(t, err)
		require.EqualValues(t, len(rows), n)

		stored, err := db.Ticks.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, len(rows), stored)
	})
}
