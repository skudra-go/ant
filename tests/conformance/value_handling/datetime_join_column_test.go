package value_handling

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type (
	// DatetimeShow is keyed by a datetime, which columns of other types refer to.
	DatetimeShow struct {
		At        time.Time
		Name      string
		Bookings  []DatetimeBooking
		ByDay     []DatetimeGuest
		ByTime    []DatetimeGuest
		ByPrecise []DatetimeGuest
	}

	// DatetimeBooking refers to the day of a show.
	DatetimeBooking struct {
		ID  int64
		Day time.Time
	}

	// DatetimeGuest is linked to shows through a join table of each type.
	DatetimeGuest struct {
		ID   int64
		Name string
	}

	// DatetimeDayPass is the join table that keeps the day of a show.
	DatetimeDayPass struct {
		ID      int64
		ShowDay time.Time
		GuestID int64
	}

	// DatetimeTimePass is the join table that keeps a show's datetime.
	DatetimeTimePass struct {
		ID      int64
		ShowAt  time.Time
		GuestID int64
	}

	// DatetimePrecisePass is the join table that keeps a show's time as ant
	// declares one.
	DatetimePrecisePass struct {
		ID      int64
		ShowAt  time.Time
		GuestID int64
	}

	// DatetimeDay is keyed by a date, which a datetime refers to.
	DatetimeDay struct {
		Day   time.Time
		Name  string
		Slots []DatetimeSlot
	}

	// DatetimeSlot refers to a day from a datetime.
	DatetimeSlot struct {
		ID int64
		At time.Time
	}
)

var (
	DatetimeShows         = ant.Fields[DatetimeShow]()
	DatetimeBookings      = ant.Fields[DatetimeBooking]()
	DatetimeGuests        = ant.Fields[DatetimeGuest]()
	DatetimeDayPasses     = ant.Fields[DatetimeDayPass]()
	DatetimeTimePasses    = ant.Fields[DatetimeTimePass]()
	DatetimePrecisePasses = ant.Fields[DatetimePrecisePass]()
	DatetimeDays          = ant.Fields[DatetimeDay]()
	DatetimeSlots         = ant.Fields[DatetimeSlot]()
)

func (DatetimeShow) Configure(b *ant.ModelBuilder[DatetimeShow]) {
	b.Table("conf_datetime_shows")
	b.Key(&DatetimeShows.At).NotGenerated()
	b.Column(&DatetimeShows.At).Type("datetime")
	b.HasMany(&DatetimeShows.Bookings).ForeignKey(&DatetimeBookings.Day).NoForeignKey()

	b.ManyToMany(&DatetimeShows.ByDay).
		Through("conf_datetime_day_passes").
		PivotColumns("show_day", "guest_id")

	b.ManyToMany(&DatetimeShows.ByTime).
		Through("conf_datetime_time_passes").
		PivotColumns("show_at", "guest_id")

	b.ManyToMany(&DatetimeShows.ByPrecise).
		Through("conf_datetime_precise_passes").
		PivotColumns("show_at", "guest_id")
}

func (DatetimeBooking) Configure(b *ant.ModelBuilder[DatetimeBooking]) {
	b.Table("conf_datetime_bookings")
	b.Key(&DatetimeBookings.ID).NotGenerated()
	b.Column(&DatetimeBookings.Day).Type("date")
}

func (DatetimeGuest) Configure(b *ant.ModelBuilder[DatetimeGuest]) {
	b.Table("conf_datetime_guests")
	b.Key(&DatetimeGuests.ID).NotGenerated()
}

func (DatetimeDayPass) Configure(b *ant.ModelBuilder[DatetimeDayPass]) {
	b.Table("conf_datetime_day_passes")
	b.Column(&DatetimeDayPasses.ShowDay).Type("date")
}

func (DatetimeTimePass) Configure(b *ant.ModelBuilder[DatetimeTimePass]) {
	b.Table("conf_datetime_time_passes")
	b.Column(&DatetimeTimePasses.ShowAt).Type("datetime")
}

func (DatetimePrecisePass) Configure(b *ant.ModelBuilder[DatetimePrecisePass]) {
	b.Table("conf_datetime_precise_passes")
}

func (DatetimeDay) Configure(b *ant.ModelBuilder[DatetimeDay]) {
	b.Table("conf_datetime_days")
	b.Key(&DatetimeDays.Day).NotGenerated()
	b.Column(&DatetimeDays.Day).Type("date")
	b.HasMany(&DatetimeDays.Slots).ForeignKey(&DatetimeSlots.At).NoForeignKey()
}

func (DatetimeSlot) Configure(b *ant.ModelBuilder[DatetimeSlot]) {
	b.Table("conf_datetime_slots")
	b.Key(&DatetimeSlots.ID).NotGenerated()
	b.Column(&DatetimeSlots.At).Type("datetime")
}

type datetimeJoinDB struct {
	ant.Context
	Shows         ant.Table[DatetimeShow]
	Bookings      ant.Table[DatetimeBooking]
	Guests        ant.Table[DatetimeGuest]
	DayPasses     ant.Table[DatetimeDayPass]
	TimePasses    ant.Table[DatetimeTimePass]
	PrecisePasses ant.Table[DatetimePrecisePass]
	Days          ant.Table[DatetimeDay]
	Slots         ant.Table[DatetimeSlot]
}

func openDatetimeJoins(t *testing.T, target testdb.Target) *datetimeJoinDB {
	t.Helper()

	db, err := ant.Open[datetimeJoinDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

// A datetime key is compared with a date column as the time it is. As text it would
// take the column's type and lose its clock, so a show would have the rows of its
// whole day, and Unlink would delete them (#842).
func TestADatetimeKeyIsNotTheDayItIsOn(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimeJoins(t, target)
		at := firstDatetime(target)
		day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)

		show := &DatetimeShow{At: at, Name: "evening"}
		guest := &DatetimeGuest{ID: 1, Name: "one"}

		require.NoError(t, db.Shows.Insert(ctx, show))
		require.NoError(t, db.Guests.Insert(ctx, guest))
		require.NoError(t, db.Bookings.Insert(ctx, &DatetimeBooking{ID: 1, Day: day}))
		require.NoError(t, db.DayPasses.Insert(ctx, &DatetimeDayPass{ShowDay: day, GuestID: 1}))

		bookings, err := ant.Related(db, show, &DatetimeShows.Bookings).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, bookings)

		guests, err := ant.Related(db, show, &DatetimeShows.ByDay).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, guests)

		read, err := db.Shows.Include(&DatetimeShows.Bookings).
			Include(&DatetimeShows.ByDay).
			First(ctx)
		require.NoError(t, err)
		require.Empty(t, read.Bookings)
		require.Empty(t, read.ByDay)

		require.NoError(t, ant.Unlink(ctx, db, show, &DatetimeShows.ByDay, guest))
		require.NoError(t, ant.SyncLinks(ctx, db, show, &DatetimeShows.ByDay))

		passes, err := db.DayPasses.Query().Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, passes, "the pass of the day was deleted")
	})
}

// A join table with a model finds a datetime key in the type its model declares
// (#842).
func TestAJoinModelFindsADatetimeKeyByItsOwnColumn(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimeJoins(t, target)
		at := firstDatetime(target)

		require.NoError(t, db.Shows.Insert(ctx, &DatetimeShow{At: at, Name: "evening"}))

		one, two := &DatetimeGuest{ID: 1, Name: "one"}, &DatetimeGuest{ID: 2, Name: "two"}
		_, err := db.Guests.InsertMany(ctx, []*DatetimeGuest{one, two})
		require.NoError(t, err)

		show, err := db.Shows.First(ctx)
		require.NoError(t, err)

		for name, rel := range map[string]*[]DatetimeGuest{
			"datetime":  &DatetimeShows.ByTime,
			"datetime2": &DatetimeShows.ByPrecise,
		} {
			linked := func(want ...int64) {
				t.Helper()

				guests, err := ant.Related(db, show, rel).OrderBy(&DatetimeGuests.ID).All(ctx)
				require.NoError(t, err, name)

				ids := make([]int64, len(guests))

				for i, guest := range guests {
					ids[i] = guest.ID
				}

				require.Equal(t, want, ids, name)

				read, err := db.Shows.Include(rel).First(ctx)
				require.NoError(t, err, name)
				require.Len(t, append(read.ByTime, read.ByPrecise...), len(want), name)
			}

			require.NoError(t, ant.Link(ctx, db, show, rel, one, two), name)
			require.NoError(t, ant.Link(ctx, db, show, rel, one), name)
			linked(1, 2)

			require.NoError(t, ant.SyncLinks(ctx, db, show, rel, two), name)
			linked(2)

			require.NoError(t, ant.Link(ctx, db, show, rel, one), name)
			require.NoError(t, ant.Unlink(ctx, db, show, rel, two), name)
			linked(1)
		}
	})
}

// A day in another zone is still the day it shows when a datetime refers to it.
func TestALocalDayFindsTheDatetimesOfItsKey(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openDatetimeJoins(t, target)

		require.NoError(t, db.Slots.Insert(ctx, &DatetimeSlot{
			ID: 1,
			At: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		}))

		local := time.Date(2026, 1, 2, 0, 0, 0, 0, time.FixedZone("UTC+3", 3*60*60))

		n, err := ant.Related(db, &DatetimeDay{Day: local}, &DatetimeDays.Slots).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}
