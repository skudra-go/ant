package migrations

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// VoyageV1 has a numbered key, which its stops refer to.
type VoyageV1 struct {
	ID    int64
	Name  string
	Stops []VoyageStopV1
}

func (VoyageV1) Configure(b *ant.ModelBuilder[VoyageV1]) {
	b.Table("voyages")
	b.HasMany(&VoyageV1s.Stops).ForeignKey(&VoyageStopV1s.VoyageID)
}

type VoyageStopV1 struct {
	ID       int64
	VoyageID int64
	City     string
	Previous *int64
}

func (VoyageStopV1) Configure(b *ant.ModelBuilder[VoyageStopV1]) { b.Table("voyage_stops") }

// VoyageV2 has a UUID in its place.
type VoyageV2 struct {
	ID    uuid.UUID
	Name  string
	Stops []VoyageStopV2
}

func (VoyageV2) Configure(b *ant.ModelBuilder[VoyageV2]) {
	b.Table("voyages")
	b.HasMany(&VoyageV2s.Stops).ForeignKey(&VoyageStopV2s.VoyageID)
}

type VoyageStopV2 struct {
	ID       int64
	VoyageID uuid.UUID
	City     string
	Previous *uuid.UUID
}

func (VoyageStopV2) Configure(b *ant.ModelBuilder[VoyageStopV2]) { b.Table("voyage_stops") }

type VoyageV1DB struct {
	ant.Context
	Voyages ant.Table[VoyageV1]
	Stops   ant.Table[VoyageStopV1]
}

type VoyageV2DB struct {
	ant.Context
	Voyages ant.Table[VoyageV2]
	Stops   ant.Table[VoyageStopV2]
}

var (
	VoyageV1s     = ant.Fields[VoyageV1]()
	VoyageV2s     = ant.Fields[VoyageV2]()
	VoyageStopV1s = ant.Fields[VoyageStopV1]()
	VoyageStopV2s = ant.Fields[VoyageStopV2]()
)

// A numbered key becomes a UUID with the number in its last digits, and so do the
// columns that refer to it, so every row keeps its relations.
func TestNumberedKeyBecomesAUUID(t *testing.T) {
	eachOf(t, []string{"postgres", "mysql", "mariadb"}, func(t *testing.T, p *project) {
		ctx := t.Context()

		must[VoyageV1DB](p, "diff", "start")
		must[VoyageV1DB](p, "up")

		before := open[VoyageV1DB](p)
		previous := int64(9_007_199_254_740_993)

		require.NoError(t, before.Voyages.Insert(
			ctx,
			&VoyageV1{Name: "books", Stops: []VoyageStopV1{{City: "Riga"}, {City: "Oslo"}}},
			&VoyageV1{
				ID:    42,
				Name:  "tea",
				Stops: []VoyageStopV1{{City: "Bergen", Previous: &previous}},
			},
		))

		require.Contains(
			t,
			must[VoyageV2DB](p, "diff", "uuids"),
			"42 becomes 00000000-0000-0000-0000-00000000002a",
		)

		must[VoyageV2DB](p, "up")
		require.Contains(t, must[VoyageV2DB](p, "drift"), "No drift")

		after := open[VoyageV2DB](p)

		tea, err := after.Voyages.
			Include(&VoyageV2s.Stops).
			Find(ctx, uuid.MustParse("00000000-0000-0000-0000-00000000002a"))
		require.NoError(t, err)
		require.Equal(t, "tea", tea.Name)
		require.Len(t, tea.Stops, 1)
		require.Equal(t, "Bergen", tea.Stops[0].City)

		require.Equal(
			t,
			uuid.MustParse("00000000-0000-0000-0020-000000000001"),
			*tea.Stops[0].Previous,
			"every digit of a large number is kept",
		)

		books, err := after.Voyages.
			Include(&VoyageV2s.Stops).
			Where(ant.Eq(&VoyageV2s.Name, "books")).
			First(ctx)
		require.NoError(t, err)
		require.Len(t, books.Stops, 2)
		require.Nil(t, books.Stops[0].Previous, "NULL stays NULL")

		added := &VoyageV2{
			ID:    uuid.New(),
			Name:  "coffee",
			Stops: []VoyageStopV2{{City: "Lima"}},
		}
		require.NoError(t, after.Voyages.Insert(ctx, added))
	})
}
