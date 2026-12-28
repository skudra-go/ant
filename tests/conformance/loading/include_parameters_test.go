package loading

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// An Include whose own condition binds many values leaves room for them when it
// splits its parents' keys, on every path that reads by keys (#811).
func TestConformanceIncludeCountsItsOwnParameters(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		const (
			parents = 24
			kinds   = 12 // values in each condition, which leave room for 8 keys
			some    = 15 // keys that fit in one statement without those values
		)

		ctx := t.Context()

		createVenueTables(t, target)

		seed, err := ant.Open[VenueDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = seed.Close() })

		kind := func(i int64) string { return fmt.Sprintf("n%02d", i*7%kinds) }

		var (
			titles  []string
			byName  []string
			acts    []*Act
			stages  []*Stage
			gigs    []*Gig
			encores []*Encore
		)

		for i := range int64(kinds) {
			titles = append(titles, kind(i))
		}

		for id := int64(1); id <= parents; id++ {
			acts = append(acts, &Act{ID: id, Name: kind(id)})
			byName = append(byName, kind(id))
			stages = append(stages, &Stage{ID: id, VenueID: id})
			gigs = append(gigs, &Gig{ID: id, StageID: id, Title: kind(id)})

			encores = append(
				encores,
				&Encore{StageID: id, Title: kind(id)},
				&Encore{StageID: id, Title: "other"},
			)
		}

		someByName := slices.Sorted(slices.Values(byName[:some]))
		slices.Sort(byName)

		require.NoError(t, seed.Acts.Insert(ctx, acts...))
		require.NoError(t, seed.Stages.Insert(ctx, stages...))
		require.NoError(t, seed.Gigs.Insert(ctx, gigs...))
		_, err = seed.Encores.InsertMany(ctx, encores)
		require.NoError(t, err)

		for id := int64(1); id <= parents; id++ {
			venue := &Venue{ID: id, Name: "v", Acts: []Act{*acts[id-1]}}

			if count := map[int64]int{1: parents, 2: some}[id]; count > 0 {
				venue.Acts = nil

				for _, act := range acts[:count] {
					venue.Acts = append(venue.Acts, *act)
				}
			}

			require.NoError(t, seed.Venues.Insert(ctx, venue))
		}

		db, err := ant.Open[VenueDB](
			ctx,
			fixture.FewParameters{Dialect: target.Dialect},
			target.DSN,
			ant.WithInterceptor(fixture.RefuseMoreParameters{}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		actNames := func(v *Venue) []string {
			return names(v.Acts, func(a Act) string { return a.Name })
		}

		t.Run("one-to-many", func(t *testing.T) {
			got, err := db.Stages.OrderBy(&Stages.ID).
				Include(&Stages.Encores, func(q *ant.Query[Encore]) *ant.Query[Encore] {
					return q.Where(ant.In(&Encores.Title, titles...))
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, parents)

			for _, stage := range got {
				require.Equal(
					t,
					[]Encore{{StageID: stage.ID, Title: kind(stage.ID)}},
					stage.Encores,
				)
			}
		})

		t.Run("one-to-many, with a limit", func(t *testing.T) {
			got, err := db.Stages.OrderBy(&Stages.ID).
				Include(&Stages.Encores, func(q *ant.Query[Encore]) *ant.Query[Encore] {
					return q.Where(ant.In(&Encores.Title, titles...)).
						OrderBy(&Encores.Title).
						Limit(1)
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, parents)

			for _, stage := range got {
				require.Len(t, stage.Encores, 1)
				require.Equal(t, kind(stage.ID), stage.Encores[0].Title)
			}
		})

		t.Run("one, through a table", func(t *testing.T) {
			got, err := db.Venues.OrderBy(&Venues.ID).
				IncludeOne(&Venues.Closer, func(q *ant.Query[Gig]) *ant.Query[Gig] {
					return q.Where(ant.In(&Gigs.Title, titles...))
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, parents)

			for _, venue := range got {
				require.NotNil(t, venue.Closer)
				require.Equal(t, venue.ID, venue.Closer.ID)
			}
		})

		t.Run("many-to-many", func(t *testing.T) {
			got, err := db.Venues.OrderBy(&Venues.ID).
				Include(&Venues.Acts, func(q *ant.Query[Act]) *ant.Query[Act] {
					return q.Where(ant.In(&Acts.Name, titles...))
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, parents)
			require.ElementsMatch(t, byName, actNames(got[0]))
			require.ElementsMatch(t, someByName, actNames(got[1]))

			for _, venue := range got[2:] {
				require.Equal(t, []string{kind(venue.ID)}, actNames(venue))
			}
		})

		t.Run("many-to-many, in order as a whole", func(t *testing.T) {
			got, err := db.Venues.OrderBy(&Venues.ID).
				Include(&Venues.Acts, func(q *ant.Query[Act]) *ant.Query[Act] {
					return q.Where(ant.In(&Acts.Name, titles...)).OrderBy(&Acts.Name)
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, parents)
			require.Equal(t, byName, actNames(got[0]))
			require.Equal(t, someByName, actNames(got[1]))

			for _, venue := range got[2:] {
				require.Equal(t, []string{kind(venue.ID)}, actNames(venue))
			}
		})

		t.Run("many-to-many, with a limit", func(t *testing.T) {
			few := titles[:6]

			first := func(names []string) []string {
				kept := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
					return !slices.Contains(few, name)
				})

				return kept[:min(2, len(kept))]
			}

			got, err := db.Venues.OrderBy(&Venues.ID).
				Include(&Venues.Acts, func(q *ant.Query[Act]) *ant.Query[Act] {
					return q.Where(ant.In(&Acts.Name, few...)).OrderBy(&Acts.Name).Limit(2)
				}).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, got, parents)
			require.Equal(t, first(byName), actNames(got[0]))
			require.Equal(t, first(someByName), actNames(got[1]))

			for _, venue := range got[2:] {
				require.Equal(t, first([]string{kind(venue.ID)}), actNames(venue))
			}
		})

		t.Run(
			"many-to-many, in order, with keys that fit without the condition",
			func(t *testing.T) {
				got, err := db.Venues.Where(ant.Eq(&Venues.ID, 2)).
					Include(&Venues.Acts, func(q *ant.Query[Act]) *ant.Query[Act] {
						return q.Where(ant.In(&Acts.Name, titles...)).OrderBy(&Acts.Name)
					}).
					Single(ctx)
				require.NoError(t, err)
				require.Equal(t, someByName, actNames(got))
			},
		)
	})
}

// The read that asks which keys the database matched by its collation leaves
// room for the condition's values as well (#811).
func TestConformanceIncludeCountsItsOwnParametersForLooseKeys(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		const (
			nations = 24
			kinds   = 12
		)

		ctx := t.Context()

		createCaseInsensitive(t, target)

		seed := openNations(t, target, caseInsensitive(target.Name))

		var (
			kindNames []string
			towns     []*Town
		)

		for i := range kinds {
			kindNames = append(kindNames, fmt.Sprintf("k%02d", i))
		}

		for i := range nations {
			code := fmt.Sprintf("LV%02d", i)
			require.NoError(
				t,
				seed.Nations.Insert(ctx, &Nation{Code: code, Name: kindNames[i%kinds]}),
			)

			towns = append(
				towns,
				&Town{ID: int64(2*i + 1), NationCode: code, Name: "exact"},
				&Town{ID: int64(2*i + 2), NationCode: fmt.Sprintf("lv%02d", i), Name: "loose"},
			)
		}

		require.NoError(t, seed.Towns.Insert(ctx, towns...))

		db, err := ant.Open[NationDB](
			ctx,
			fixture.FewParameters{Dialect: target.Dialect},
			target.DSN,
			ant.WithInterceptor(fixture.RefuseMoreParameters{}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		var repeated []string

		watched := ant.Diagnose(db, ant.Diagnostics{
			RepeatLimit: 1,
			Alert: func(_ context.Context, a ant.Alert) {
				if a.Kind == "repeated" {
					repeated = append(repeated, a.SQL)
				}
			},
		})

		got, err := watched.Towns.OrderBy(&Towns.ID).
			IncludeOne(&Towns.Nation, func(q *ant.Query[Nation]) *ant.Query[Nation] {
				return q.Where(ant.In(&Nations.Name, kindNames...))
			}).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, got, 2*nations)
		require.Empty(t, repeated)

		for i, town := range got {
			require.NotNil(t, town.Nation, town.NationCode)
			require.Equal(t, fmt.Sprintf("LV%02d", i/2), town.Nation.Code)
		}
	})
}

// The real limits of the databases, with the numbers SQL Server refused: 2,000
// parents and 401 values in the condition (#811).
func TestConformanceIncludePastTheParameterLimit(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		const (
			parents = 2000
			kinds   = 401
		)

		ctx := t.Context()

		createVenueTables(t, target)

		db, err := ant.Open[VenueDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		titles := make([]string, kinds)
		for i := range titles {
			titles[i] = fmt.Sprintf("n%03d", i)
		}

		stages := make([]*Stage, parents)
		encores := make([]*Encore, parents)

		for i := range stages {
			stages[i] = &Stage{ID: int64(i + 1), VenueID: 1}
			encores[i] = &Encore{StageID: int64(i + 1), Title: titles[i%kinds]}
		}

		_, err = db.Stages.InsertMany(ctx, stages)
		require.NoError(t, err)
		_, err = db.Encores.InsertMany(ctx, encores)
		require.NoError(t, err)

		got, err := db.Stages.OrderBy(&Stages.ID).
			Include(&Stages.Encores, func(q *ant.Query[Encore]) *ant.Query[Encore] {
				return q.Where(ant.In(&Encores.Title, titles...))
			}).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, got, parents)

		for i, stage := range got {
			require.Equal(t, []Encore{*encores[i]}, stage.Encores)
		}
	})
}
