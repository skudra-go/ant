package loading

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
)

// fewParameters is a dialect that takes 20 bound values in a statement, so that
// an Include reads 18 keys at a time, where databases take thousands.
type fewParameters struct {
	dialect.Dialect
}

func (d fewParameters) Syntax() *dialect.Syntax {
	syntax := *dialect.SyntaxOf(d.Dialect)
	syntax.MaxParameters = 20

	return &syntax
}

// An ordered Include through a join table, or a table in between, is in order as
// a whole when its related rows take more than one statement to read (#725).
func TestConformanceIncludeOrderPastOneBatch(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		const (
			venues = 20 // more than one batch of parents
			many   = 50 // of each relation, for the first venue
		)

		ctx := t.Context()

		seed, err := ant.Open[VenueDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = seed.Close() })
		require.NoError(t, seed.EnsureCreated(ctx))

		var (
			acts    []*Act
			stages  []*Stage
			gigs    []*Gig
			encores []*Encore
			byName  []string
		)

		// 7 and 50 share no factor, so each name is used once, and the order by
		// name is far from the order by key. The last name is not in the first
		// batch of keys.
		for i := range int64(many) {
			name := fmt.Sprintf("n%02d", (i*7+10)%many)
			byName = append(byName, name)

			acts = append(acts, &Act{ID: i + 1, Name: name})
			stages = append(stages, &Stage{ID: i + 1, VenueID: 1})
			gigs = append(gigs, &Gig{ID: i + 1, StageID: i + 1, Title: name})
			encores = append(encores, &Encore{StageID: i + 1, Title: name})
		}

		slices.Sort(byName)

		// The last venue is in another batch of parents than the first, and
		// shares acts with it.
		stages = append(stages, &Stage{ID: many + 1, VenueID: venues})

		gigs = append(
			gigs,
			&Gig{ID: many + 1, StageID: many + 1, Title: "z"},
			&Gig{ID: many + 2, StageID: many + 1, Title: "y"},
		)

		require.NoError(t, seed.Acts.Insert(ctx, acts...))
		require.NoError(t, seed.Stages.Insert(ctx, stages...))
		require.NoError(t, seed.Gigs.Insert(ctx, gigs...))
		_, err = seed.Encores.InsertMany(ctx, encores)
		require.NoError(t, err)

		for id := range int64(venues) {
			venue := &Venue{ID: id + 1, Name: "v"}

			switch venue.ID {
			case 1:
				for _, act := range acts {
					venue.Acts = append(venue.Acts, *act)
				}
			case 2:
				// n30, n35 and n40, which come much later in the first venue.
				venue.Acts = []Act{*acts[40], *acts[25], *acts[10]}
			case venues:
				venue.Acts = []Act{*acts[4], *acts[3], *acts[2]}
			}

			require.NoError(t, seed.Venues.Insert(ctx, venue))
		}

		db, err := ant.Open[VenueDB](ctx, fewParameters{target.Dialect}, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		actNames := func(v *Venue) []string {
			return names(v.Acts, func(a Act) string { return a.Name })
		}

		gigTitles := func(v *Venue) []string {
			return names(v.Gigs, func(g Gig) string { return g.Title })
		}

		t.Run("all rows", func(t *testing.T) {
			got, err := db.Venues.OrderBy(&Venues.ID).
				Include(&Venues.Acts, func(q *ant.Query[Act]) *ant.Query[Act] {
					return q.OrderBy(&Acts.Name)
				}).
				Include(&Venues.Gigs, func(q *ant.Query[Gig]) *ant.Query[Gig] {
					return q.OrderBy(&Gigs.Title)
				}).
				Include(&Venues.Encores, func(q *ant.Query[Encore]) *ant.Query[Encore] {
					return q.OrderBy(&Encores.Title)
				}).
				IncludeOne(&Venues.Closer, func(q *ant.Query[Gig]) *ant.Query[Gig] {
					return q.OrderByDesc(&Gigs.Title)
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, venues)

			require.Equal(t, "n49", got[0].Closer.Title)
			require.Nil(t, got[1].Closer)
			require.Equal(t, "z", got[venues-1].Closer.Title)

			require.Equal(t, byName, actNames(got[0]))
			require.Equal(t, byName, gigTitles(got[0]))

			require.Equal(
				t,
				byName,
				names(got[0].Encores, func(e Encore) string { return e.Title }),
			)

			// Acts 3, 4 and 5 are n24, n31 and n38.
			require.Equal(t, []string{"n24", "n31", "n38"}, actNames(got[venues-1]))
			require.Equal(t, []string{"y", "z"}, gigTitles(got[venues-1]))
			require.Equal(t, []string{"n30", "n35", "n40"}, actNames(got[1]))
			require.Empty(t, got[2].Acts)
		})

		t.Run("with a limit", func(t *testing.T) {
			got, err := db.Venues.OrderBy(&Venues.ID).
				Include(&Venues.Acts, func(q *ant.Query[Act]) *ant.Query[Act] {
					return q.OrderBy(&Acts.Name).Offset(1).Limit(40)
				}).
				Include(&Venues.Gigs, func(q *ant.Query[Gig]) *ant.Query[Gig] {
					return q.OrderBy(&Gigs.Title).Offset(1).Limit(40)
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, venues)

			require.Equal(t, byName[1:41], actNames(got[0]))
			require.Equal(t, byName[1:41], gigTitles(got[0]))

			require.Equal(t, []string{"n35", "n40"}, actNames(got[1]))

			// The first venue keeps n24 too, and the last one drops it.
			require.Equal(t, []string{"n31", "n38"}, actNames(got[venues-1]))
			require.Equal(t, []string{"z"}, gigTitles(got[venues-1]))
		})
	})
}

func names[T any](rows []T, name func(T) string) []string {
	out := make([]string, len(rows))

	for i, row := range rows {
		out[i] = name(row)
	}

	return out
}
