package value_handling

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// requireDay checks that the one value query reads, past ant, is 2 January 2026,
// with no clock where the database keeps a date as text.
func requireDay(t *testing.T, target testdb.Target, query string) {
	t.Helper()

	var stored any

	require.NoError(t, target.DB.QueryRowContext(t.Context(), query).Scan(&stored), query)

	switch v := stored.(type) {
	case time.Time:
		stored = v.Format("2006-01-02 15:04:05")
	case []byte:
		stored = string(v)
	}

	day, clock, _ := strings.Cut(stored.(string), " ")
	require.Equal(t, "2026-01-02", day, query)
	require.True(t, clock == "" || strings.HasPrefix(clock, "00:00:00"), "%s: %v", query, stored)
}

// Trip has the shapes a date is held in.
type Trip struct {
	ID    int64
	Day   time.Time
	Maybe *time.Time
	Opt   sql.Null[time.Time]
	Old   sql.NullTime
}

func (Trip) Configure(b *ant.ModelBuilder[Trip]) {
	b.Key(&Trips.ID).NotGenerated()
	b.Column(&Trips.Day).Type("date")
	b.Column(&Trips.Maybe).Type("date")
	b.Column(&Trips.Opt).Type("date").Sensitive()
	b.Column(&Trips.Old).Type("DATE")
}

var Trips = ant.Fields[Trip]()

// Holiday is keyed by its day.
type Holiday struct {
	Day    time.Time
	Name   string
	Visits []Visit
}

func (Holiday) Configure(b *ant.ModelBuilder[Holiday]) {
	b.Key(&Holidays.Day).NotGenerated()
	b.Column(&Holidays.Day).Type("date")
	b.HasMany(&Holidays.Visits).ForeignKey(&Visits.HolidayDay)
}

var Holidays = ant.Fields[Holiday]()

// Visit belongs to a Holiday.
type Visit struct {
	ID         int64
	HolidayDay time.Time
	Holiday    *Holiday
}

func (Visit) Configure(b *ant.ModelBuilder[Visit]) {
	b.Column(&Visits.HolidayDay).Type("date")
	b.BelongsTo(&Visits.Holiday).ForeignKey(&Visits.HolidayDay)
}

var Visits = ant.Fields[Visit]()

type TripDB struct {
	ant.Context
	Trips    ant.Table[Trip]
	Holidays ant.Table[Holiday]
	Visits   ant.Table[Visit]
}

func openTrips(t *testing.T, target testdb.Target, options ...ant.Option) *TripDB {
	t.Helper()

	db, err := ant.Open[TripDB](t.Context(), target.Dialect, target.DSN, options...)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

func newTrip(id int64, day time.Time) *Trip {
	return &Trip{
		ID:    id,
		Day:   day,
		Maybe: &day,
		Opt:   sql.Null[time.Time]{V: day, Valid: true},
		Old:   sql.NullTime{Time: day, Valid: true},
	}
}

// A date column holds the day a time shows, on every database and whichever call
// writes it, and a condition with any time of that day finds the row (#765).
func TestLocalDays(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db := openTrips(t, target)
		columns := []string{"day", "maybe", "opt", "old"}
		midnight := time.Date(2026, 1, 2, 0, 0, 0, 0, east)
		evening := time.Date(2026, 1, 2, 22, 0, 0, 0, time.FixedZone("UTC-5", -5*60*60))

		// stored checks the row past ant, and gives it another day for the next write.
		stored := func(t *testing.T) {
			t.Helper()

			for _, column := range columns {
				requireDay(t, target, "SELECT "+column+" FROM trips WHERE id = 1")
			}

			_, err := target.DB.ExecContext(
				ctx,
				"UPDATE trips SET day = '2001-01-01', maybe = NULL, opt = NULL, old = NULL",
			)
			require.NoError(t, err)
		}

		for name, day := range map[string]time.Time{"midnight": midnight, "evening": evening} {
			t.Run(name, func(t *testing.T) {
				_, err := db.Trips.Where(ant.Gt(&Trips.ID, 0)).Delete(ctx)
				require.NoError(t, err)

				trip := newTrip(1, day)
				sets := []ant.Assignment{
					ant.Set(&Trips.Day, trip.Day),
					ant.Set(&Trips.Maybe, trip.Maybe),
					ant.Set(&Trips.Opt, trip.Opt),
					ant.Set(&Trips.Old, trip.Old),
				}

				require.NoError(t, db.Trips.Insert(ctx, newTrip(1, day)))
				stored(t)

				if target.Name != "sqlserver" { // it has ant.Merge, which writes what Set does
					_, err = db.Trips.Upsert(ctx, newTrip(1, day), ant.OnConflict(&Trips.ID))
					require.NoError(t, err)
					stored(t)
				}

				_, err = db.Trips.Where(ant.Eq(&Trips.ID, int64(1))).Update(ctx, sets...)
				require.NoError(t, err)
				stored(t)

				_, err = db.Trips.UpdateMany(
					ctx,
					[]*Trip{newTrip(1, day)},
					ant.F(&Trips.Day),
					ant.F(&Trips.Maybe),
					ant.F(&Trips.Opt),
					ant.F(&Trips.Old),
				)
				require.NoError(t, err)
				stored(t)

				tracked := openTrips(t, target, ant.WithTracking(true))
				row, err := tracked.Trips.Find(ctx, int64(1))
				require.NoError(t, err)

				*row = *newTrip(1, day)

				require.NoError(t, tracked.SaveChanges(ctx))
				stored(t)

				_, err = db.Trips.Where(ant.Eq(&Trips.ID, int64(1))).Delete(ctx)
				require.NoError(t, err)
				_, err = db.Trips.InsertMany(ctx, []*Trip{newTrip(1, day), newTrip(2, day)})
				require.NoError(t, err)

				for cond, where := range map[string]ant.Cond{
					"Eq":         ant.Eq(&Trips.Day, day),
					"Eq pointer": ant.Eq(&Trips.Maybe, &day),
					"Eq hidden":  ant.Eq(&Trips.Opt, trip.Opt),
					"Eq another time of the day": ant.Eq(
						&Trips.Day,
						time.Date(2026, 1, 2, 12, 0, 0, 0, east),
					),
					"In":         ant.In(&Trips.Day, day, day.AddDate(0, 0, 5)),
					"Between":    ant.Between(&Trips.Day, day, day),
					"Gte":        ant.Gte(&Trips.Old, trip.Old),
					"Lte":        ant.Lte(&Trips.Day, day),
					"expression": ant.Col(&Trips.Day).Eq(day),
					"Coalesce":   ant.Coalesce(&Trips.Maybe, &day).Eq(&day),
				} {
					n, err := db.Trips.Where(where).Count(ctx)
					require.NoError(t, err, cond)
					require.EqualValues(t, 2, n, cond)
				}

				back, err := db.Trips.NoTracking().Find(ctx, int64(1))
				require.NoError(t, err)
				require.Equal(t, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), back.Day)
				stored(t)
			})
		}
	})
}

// A day that is a key finds its row, whichever call the key goes through.
func TestLocalDayAsAKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := context.Background()
		db := openTrips(t, target, ant.WithTracking(true))
		day := time.Date(2026, 1, 2, 0, 0, 0, 0, east)

		holiday := &Holiday{Day: day, Name: "first"}
		require.NoError(t, ant.Add(ctx, db, holiday))
		require.NoError(t, db.SaveChanges(ctx))

		holiday.Name = "second"

		require.NoError(t, db.SaveChanges(ctx), "an update by the key as it was given")

		visit := &Visit{HolidayDay: day}
		require.NoError(t, db.Visits.Insert(ctx, visit))

		requireDay(t, target, "SELECT day FROM holidays")
		requireDay(t, target, "SELECT holiday_day FROM visits")

		fresh := openTrips(t, target)

		found, err := fresh.Holidays.Find(ctx, day)
		require.NoError(t, err)
		require.Equal(t, "second", found.Name)

		found, err = fresh.Holidays.Find(ctx, day) // from the cache of plans
		require.NoError(t, err)
		require.Equal(t, "second", found.Name)

		found, err = fresh.Holidays.FindKey(ctx, day)
		require.NoError(t, err)
		require.Equal(t, "second", found.Name)

		n, err := ant.Related(fresh, found, &Holidays.Visits).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		sum, err := fresh.Holidays.
			Where(ant.MaxRelated(&Holidays.Visits, &Visits.HolidayDay).
				Eq(sql.Null[time.Time]{V: day, Valid: true})).
			Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, sum)

		third := &Holiday{Day: day, Name: "third"}
		changed, err := fresh.Holidays.UpdateMany(ctx, []*Holiday{third}, ant.F(&Holidays.Name))
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		third.Name = ""
		require.NoError(t, fresh.Holidays.Reload(ctx, third))
		require.Equal(t, "third", third.Name)

		require.NoError(t, fresh.Visits.DeleteByID(ctx, visit.ID))
		require.NoError(t, fresh.Holidays.DeleteByID(ctx, day))

		left, err := fresh.Holidays.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, left)
	})
}

// OnDay is a mixin that shows only the rows of one day, given as a local time.
type OnDay struct {
	Day time.Time
}

// ConfigureMixin implements ant.MixinConfigurer.
func (OnDay) ConfigureMixin(m *ant.Mixin) {
	m.Filter("day", func(context.Context) ant.Cond {
		return m.Eq("day", time.Date(2026, 1, 2, 0, 0, 0, 0, east))
	})
}

// Rota embeds it.
type Rota struct {
	ID int64
	OnDay
}

func (Rota) Configure(b *ant.ModelBuilder[Rota]) {
	b.Column(&Rotas.Day).Type("date")
}

var Rotas = ant.Fields[Rota]()

type RotaDB struct {
	ant.Context
	Rotas ant.Table[Rota]
}

// The filter of a mixin names its column by text, and compares a date as a day too.
func TestLocalDayInAMixin(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[RotaDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		// In UTC, so that a write that moved the day could not hide a filter that did.
		day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
		_, err = db.Rotas.InsertMany(t.Context(), []*Rota{
			{OnDay: OnDay{Day: day}},
			{OnDay: OnDay{Day: day.AddDate(0, 0, 1)}},
		})
		require.NoError(t, err)

		n, err := db.Rotas.Count(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}

// What a function gives from a date column is a day as well: an aggregate, one
// with a FILTER, and a window over the rows beside it.
func TestLocalDayFromAFunction(t *testing.T) {
	type result struct {
		Rows  int64
		Match sql.Null[int64]
	}

	results := ant.Fields[result]()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openTrips(t, target)

		first := time.Date(2026, 1, 2, 0, 0, 0, 0, east)
		second := first.AddDate(0, 0, 1)

		// In UTC, so that a write that moved the days could not hide a condition that
		// did.
		day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
		rows := []*Trip{newTrip(1, day), newTrip(2, day)}
		rows[1].Day = day.AddDate(0, 0, 1)
		_, err := db.Trips.InsertMany(ctx, rows)
		require.NoError(t, err)

		all := ant.Gt(&Trips.ID, 0)

		null := func(day time.Time) sql.Null[time.Time] {
			return sql.Null[time.Time]{V: day, Valid: true}
		}

		for name, cond := range map[string]ant.Cond{
			"Min":      ant.Min(&Trips.Day).Eq(first),
			"Max":      ant.Max(&Trips.Day).Eq(second),
			"Filter":   ant.Max(&Trips.Day).Filter(all).Eq(second),
			"Nullable": ant.Nullable(ant.Max(&Trips.Day)).Eq(null(second)),
		} {
			got, err := ant.Project[result](
				db.Trips.GroupBy(&Trips.Maybe).Having(cond),
				ant.IntoExpr(&results.Rows, ant.Count()),
			).All(ctx)
			require.NoError(t, err, name)
			require.Equal(t, []result{{Rows: 2}}, got, name)
		}

		// The row whose window gives the day answers with its ID, the other with NULL.
		byID := ant.OrderedBy(ant.Col(&Trips.ID).Asc())

		for name, tt := range map[string]struct {
			cond ant.Cond
			want int64
		}{
			"Lag":  {ant.Lag(&Trips.Day).Over(byID).Eq(null(first)), 2},
			"Lead": {ant.Lead(&Trips.Day).Over(byID).Eq(null(second)), 1},
			"Max":  {ant.Max(&Trips.Day).Over(byID).Eq(first), 1},
		} {
			got, err := ant.Project[result](
				db.Trips.OrderBy(&Trips.ID),
				ant.IntoExpr(
					&results.Match,
					ant.Case[int64]().WhenExpr(tt.cond, ant.Col(&Trips.ID)).End(),
				),
			).All(ctx)
			require.NoError(t, err, name)

			matched := make([]int64, 0, len(got))

			for _, row := range got {
				if row.Match.Valid {
					matched = append(matched, row.Match.V)
				}
			}

			require.Equal(t, []int64{tt.want}, matched, name)
		}
	})
}
