package tests

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Shout has an enum column whose type name needs quotes.
type Shout struct {
	ID     int64
	Status string
}

func (Shout) Configure(b *ant.ModelBuilder[Shout]) {
	b.Column(&Shouts.Status).Enum("Shout Status", "loud", "quiet")
}

var Shouts = ant.Fields[Shout]()

type ShoutDB struct {
	ant.Context
	Shouts ant.Table[Shout]
}

// A CASE set into an enum column runs on every database: PostgreSQL casts its
// values to the enum's type, quoted, and the others, which hold an enum in a
// plain column, cast nothing.
func TestConformanceSetCaseOnAnEnum(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[ShoutDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(ctx) })

		require.NoError(t, db.Shouts.Insert(ctx, &Shout{Status: "loud"}))
		require.NoError(t, db.Shouts.Insert(ctx, &Shout{Status: "quiet"}))

		flip := ant.Case[string]().
			When(ant.Eq(&Shouts.Status, "loud"), "quiet").
			Else("loud")

		n, err := db.Shouts.Where(ant.Gt(&Shouts.ID, int64(0))).
			Update(ctx, ant.SetExpr(&Shouts.Status, flip))
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		all, err := db.Shouts.OrderBy(&Shouts.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, "quiet", all[0].Status)
		require.Equal(t, "loud", all[1].Status)
	})
}
