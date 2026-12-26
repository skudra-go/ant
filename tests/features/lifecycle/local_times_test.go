package lifecycle

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Booking is in a table from another framework, whose times keep no zone.
type Booking struct {
	ID       int64
	StartsAt time.Time
	Day      time.Time
}

// Configure names the types the table has.
func (Booking) Configure(b *ant.ModelBuilder[Booking]) {
	b.Column(&Bookings.StartsAt).Type("timestamp")
	b.Column(&Bookings.Day).Type("date")
}

// Bookings is Booking's probe.
var Bookings = ant.Fields[Booking]()

// BookingsDB holds it.
type BookingsDB struct {
	ant.Context
	Bookings ant.Table[Booking]
}

// A local time in a timestamp column is stored in UTC, so the same instant comes
// back and is found in any zone. A date is the day the time shows (#721).
func TestLocalTimesInATimestampColumn(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db := fixture.OpenWith[BookingsDB](t, target, `CREATE TABLE bookings (
			id BIGSERIAL PRIMARY KEY,
			starts_at TIMESTAMP NOT NULL,
			day DATE NOT NULL)`)

		riga := time.FixedZone("Riga", 2*60*60)
		start := time.Date(2026, 1, 2, 0, 30, 0, 0, riga) // 22:30 the day before in UTC

		require.NoError(t, db.Bookings.Insert(ctx, &Booking{StartsAt: start, Day: start}))

		booking, err := db.Bookings.Where(ant.Eq(&Bookings.StartsAt, start.UTC())).First(ctx)
		require.NoError(t, err)
		require.True(t, start.Equal(booking.StartsAt), "the same instant: %v", booking.StartsAt)
		require.Equal(t, "2026-01-02", booking.Day.Format(time.DateOnly))

		found, err := db.Bookings.Where(ant.Eq(&Bookings.Day, start)).Exists(ctx)
		require.NoError(t, err)
		require.True(t, found, "the day is found by a local time as well")
	})
}
