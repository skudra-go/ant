package change_tracking

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Hamper has jams, whose model filter binds a value for each kind.
type Hamper struct {
	ID   int64
	Name string
	Jams []Jam
}

type Jam struct {
	ID       int64
	HamperID *int64
	Kind     string
}

func (Jam) Configure(b *ant.ModelBuilder[Jam]) {
	b.Filter("kinds", func(context.Context) ant.Cond {
		return ant.In(&Jams.Kind, jamKinds()...)
	})
}

func jamKinds() []string {
	kinds := make([]string, 12)
	for i := range kinds {
		kinds[i] = fmt.Sprintf("k%02d", i)
	}

	return kinds
}

var Jams = ant.Fields[Jam]()

type HamperDB struct {
	ant.Context
	Hampers ant.Table[Hamper]
	Jams    ant.Table[Jam]
}

// The read that checks children put into a relation without being loaded leaves
// room for the values the model's filters bind (#811).
func TestConformanceUnloadedChildrenCountTheFiltersParameters(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		const jams = 24

		ctx := t.Context()
		kinds := jamKinds()

		seed, err := ant.Open[HamperDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = seed.Close() })
		require.NoError(t, seed.EnsureCreated(ctx))

		hamper := &Hamper{Name: "c"}
		require.NoError(t, seed.Hampers.Insert(ctx, hamper))

		stored := make([]*Jam, jams)
		for i := range stored {
			stored[i] = &Jam{Kind: kinds[i%len(kinds)]}
		}

		require.NoError(t, seed.Jams.Insert(ctx, stored...))

		db, err := ant.Open[HamperDB](
			ctx,
			fixture.FewParameters{Dialect: target.Dialect},
			target.DSN,
			ant.WithInterceptor(fixture.RefuseMoreParameters{}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		put := func(t *testing.T, change func([]Jam)) error {
			t.Helper()

			session := ant.Session(db)

			tracked, err := session.Hampers.Find(ctx, hamper.ID)
			require.NoError(t, err)

			for _, jam := range stored {
				tracked.Jams = append(tracked.Jams, Jam{ID: jam.ID, Kind: jam.Kind})
			}

			change(tracked.Jams)

			return session.SaveChanges(ctx)
		}

		err = put(t, func(jams []Jam) { jams[len(jams)-1].Kind = "lost" })
		require.ErrorIs(t, err, ant.ErrNotTracked)
		require.ErrorContains(t, err, "Kind")

		require.NoError(t, put(t, func([]Jam) {}))

		linked, err := seed.Jams.Where(ant.Eq(&Jams.HamperID, &hamper.ID)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, jams, linked)
	})
}
