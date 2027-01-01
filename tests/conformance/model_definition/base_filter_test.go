package model_definition

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type landlordKey struct{}

// boundValues keeps the values of the statements it sees, as a log would show them.
type boundValues struct{ shown string }

func (b *boundValues) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	b.shown += fmt.Sprint(s.Args)

	return ctx, nil
}

func (*boundValues) After(context.Context, *ant.Statement, ant.Outcome) {}

// Landlorded is a base struct whose Configure adds filters on its own fields.
type Landlorded struct {
	LandlordID int64
	Hidden     bool
	Until      time.Time
	Secret     string
}

var Landlordeds = ant.Fields[Landlorded]()

func (Landlorded) Configure(b *ant.ModelBuilder[Landlorded]) {
	b.Column(&Landlordeds.Until).Type("date")
	b.Column(&Landlordeds.Secret).Length(40).Sensitive()

	b.Filter("landlord", func(ctx context.Context) ant.Cond {
		id, _ := ctx.Value(landlordKey{}).(int64)

		return ant.Eq(&Landlordeds.LandlordID, id)
	})

	b.Filter("shown", func(context.Context) ant.Cond {
		return ant.Or(
			ant.Not(ant.Eq(&Landlordeds.Hidden, true)),
			ant.In(&Landlordeds.LandlordID, 90, 91),
			ant.Between(&Landlordeds.LandlordID, 92, 93),
		)
	})
	// The day is the one the time shows, in any zone, and the value stays out of logs.
	b.Filter("current", func(context.Context) ant.Cond {
		zone := time.FixedZone("east", 10*60*60)

		return ant.And(
			ant.Gte(&Landlordeds.Until, time.Date(2026, 3, 1, 1, 0, 0, 0, zone)),
			ant.Ne(&Landlordeds.Secret, "burnt"),
			// So do values beside an expression over the field.
			ant.Lower(&Landlordeds.Secret).Ne("burnt too"),
			ant.Coalesce(&Landlordeds.Secret, "burnt as well").Ne("burnt again"),
			ant.Coalesce(&Landlordeds.Until, time.Date(2026, 3, 1, 1, 0, 0, 0, zone)).
				Gte(time.Date(2026, 3, 1, 1, 0, 0, 0, zone)),
		)
	})
}

// Flat embeds the base, as does Garage, whose filter reads its own model.
type Flat struct {
	ID int64
	Landlorded
	Name    string
	Garages []Garage
}

type Garage struct {
	ID     int64
	FlatID int64
	Flat   *Flat
	Landlorded
	Spots int
}

var (
	Flats   = ant.Fields[Flat]()
	Garages = ant.Fields[Garage]()
)

// Paired is a base whose filter reads the model that embeds it, in a subquery.
// The value it compares its own field with there stays out of logs too.
type Paired struct{ Code string }

var Paireds = ant.Fields[Paired]()

func (Paired) Configure(b *ant.ModelBuilder[Paired]) {
	b.Column(&Paireds.Code).Length(40).Sensitive()

	b.Filter("paired", func(context.Context) ant.Cond {
		var gloves ant.Table[Glove]

		left := gloves.IgnoreFilters().Where(ant.And(
			ant.Eq(&Gloves.Side, "left"),
			ant.EqCol(&Gloves.Code, &Paireds.Code),
			ant.Ne(&Paireds.Code, "burnt"),
		))

		return ant.Exists(left)
	})
}

// Glove is filtered to the codes that have a left one.
type Glove struct {
	ID int64
	Paired
	Side string
}

var Gloves = ant.Fields[Glove]()

// BaseFilterDB holds the models.
type BaseFilterDB struct {
	ant.Context
	Flats   ant.Table[Flat]
	Garages ant.Table[Garage]
	Gloves  ant.Table[Glove]
}

// A filter in a base struct's Configure named the table of the base, which there is none
// of, so every query of the model failed (#844).
func TestConformanceBaseStructFilter(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		bound := &boundValues{}

		db, err := ant.Open[BaseFilterDB](
			t.Context(),
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(bound),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		ctx := context.WithValue(t.Context(), landlordKey{}, int64(1))
		until := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		owned := Landlorded{LandlordID: 1, Until: until, Secret: "s"}
		others := Landlorded{LandlordID: 2, Until: until, Secret: "s"}

		hidden := Landlorded{
			LandlordID: 1,
			Hidden:     true,
			Until:      until,
			Secret:     "s",
		}

		past := Landlorded{LandlordID: 1, Until: until.AddDate(0, 0, -1), Secret: "s"}

		mine := &Flat{
			Landlorded: owned,
			Name:       "mine",
			Garages:    []Garage{{Landlorded: owned, Spots: 1}, {Landlorded: others, Spots: 2}},
		}

		theirs := &Flat{Landlorded: others, Name: "theirs"}

		require.NoError(t, db.Flats.Insert(
			ctx,
			mine,
			theirs,
			&Flat{Landlorded: hidden, Name: "hidden"},
			&Flat{Landlorded: past, Name: "past"},
		))

		t.Run("query", func(t *testing.T) {
			bound.shown = ""

			names, err := ant.Pluck(ctx, db.Flats.Query(), &Flats.Name)
			require.NoError(t, err)
			require.Equal(t, []string{"mine"}, names)
			require.Contains(t, bound.shown, "redacted")
			require.NotContains(t, bound.shown, "burnt")

			n, err := db.Flats.IgnoreFilters().Count(ctx)
			require.NoError(t, err)
			require.Equal(t, int64(4), n)
		})

		t.Run("include, has and join", func(t *testing.T) {
			flat, err := db.Flats.Include(&Flats.Garages).Find(ctx, mine.ID)
			require.NoError(t, err)
			require.Len(t, flat.Garages, 1)
			require.Equal(t, 1, flat.Garages[0].Spots)

			found, err := db.Flats.Where(ant.Has(&Flats.Garages, ant.Eq(&Garages.Spots, 2))).
				Exists(ctx)
			require.NoError(t, err)
			require.False(t, found)

			n, err := db.Garages.Join(&Garages.Flat).Count(ctx)
			require.NoError(t, err)
			require.Equal(t, int64(1), n)
		})

		t.Run("writes", func(t *testing.T) {
			n, err := db.Flats.Where(ant.Eq(&Flats.Name, "theirs")).
				Update(ctx, ant.Set(&Flats.Name, "taken"))
			require.NoError(t, err)
			require.Zero(t, n)

			s := ant.Session(db)
			require.NoError(t, ant.Attach(ctx, s, theirs))

			theirs.Name = "taken"

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrConcurrency)
		})

		t.Run("its own model in a subquery", func(t *testing.T) {
			require.NoError(t, db.Gloves.Insert(
				ctx,
				&Glove{Paired: Paired{Code: "a"}, Side: "left"},
				&Glove{Paired: Paired{Code: "a"}, Side: "right"},
				&Glove{Paired: Paired{Code: "b"}, Side: "right"},
			))

			bound.shown = ""

			codes, err := ant.Pluck(ctx, db.Gloves.OrderBy(&Gloves.ID), &Gloves.Code)
			require.NoError(t, err)
			require.Contains(t, bound.shown, "redacted")
			require.NotContains(t, bound.shown, "burnt")
			require.Equal(t, []string{"a", "a"}, codes)
		})
	})
}
