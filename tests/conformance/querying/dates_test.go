package querying

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceDates(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		// An hour away, as CURRENT_TIMESTAMP has whole seconds on some databases.
		for _, shift := range []time.Duration{-time.Hour, time.Hour} {
			_, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 0)).
				Update(ctx, ant.Set(&fixture.Users.CreatedAt, time.Now().Add(shift)))
			require.NoError(t, err)
			past, err := app.Users.Where(ant.Past(&fixture.Users.CreatedAt)).Count(ctx)
			require.NoError(t, err)
			future, err := app.Users.Where(ant.Future(&fixture.Users.CreatedAt)).Count(ctx)
			require.NoError(t, err)

			if shift < 0 {
				require.EqualValues(t, []int64{3, 0}, []int64{past, future})
			} else {
				require.EqualValues(t, []int64{0, 3}, []int64{past, future})
			}
		}

		_, err := app.Users.Where(ant.Today(&fixture.Users.CreatedAt)).Count(ctx)

		if fixture.Has(target, dialect.DateCast) {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
		}

		type row struct{ Year float64 }

		R := ant.Fields[row]()

		years, err := ant.Project[row](
			app.Users.Limit(1),
			ant.IntoExpr(&R.Year, ant.DatePart(&fixture.Users.CreatedAt, "year")),
		).All(ctx)

		if fixture.Has(target, dialect.DatePart) {
			require.NoError(t, err)
			require.InDelta(t, time.Now().Year(), years[0].Year, 1)
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
		}
	})
}

func TestDatePredicatesWithMySQLSessionClock(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		clock := time.Unix(1893456000, 125000000).UTC()
		field := &fixture.Users.CreatedAt
		_, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 0)).
			Update(ctx, ant.Set(field, clock.Add(-time.Microsecond)))
		require.NoError(t, err)

		require.NoError(t, app.Tx(ctx, func(tx *fixture.AppDB) error {
			_, err := ant.Raw[int](
				tx,
				"SET time_zone = '-06:00', timestamp = 1893456000.125",
			).Exec(ctx)
			require.NoError(t, err)

			defer func() {
				_, err := ant.Raw[int](tx, "SET time_zone = DEFAULT, timestamp = DEFAULT").Exec(ctx)
				require.NoError(t, err)
			}()

			past, err := tx.Users.Where(ant.Past(field)).Count(ctx)
			require.NoError(t, err)
			future, err := tx.Users.Where(ant.Future(field)).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, []int64{3, 0}, []int64{past, future})

			return nil
		}))
	})
}

// Today is the UTC date, on the clock ant stores times in, whatever the time zone
// of the session: at midnight UTC it is still the day before in Chicago (#637).
func TestTodayWithMySQLSessionClock(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		midnight := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		field := &fixture.Users.CreatedAt

		for _, day := range []struct {
			at    time.Time
			today int64
		}{
			{midnight.Add(-time.Microsecond), 0},
			{midnight, 3},
			{midnight.Add(24*time.Hour - time.Microsecond), 3},
			{midnight.Add(24 * time.Hour), 0},
		} {
			_, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 0)).
				Update(ctx, ant.Set(field, day.at))
			require.NoError(t, err)

			require.NoError(t, app.Tx(ctx, func(tx *fixture.AppDB) error {
				_, err := ant.Raw[int](
					tx,
					"SET time_zone = '-06:00', timestamp = 1893456000.125",
				).Exec(ctx)
				require.NoError(t, err)

				defer func() {
					_, err := ant.Raw[int](
						tx,
						"SET time_zone = DEFAULT, timestamp = DEFAULT",
					).Exec(ctx)
					require.NoError(t, err)
				}()

				today, err := tx.Users.Where(ant.Today(field)).Count(ctx)
				require.NoError(t, err)
				require.Equal(t, day.today, today, day.at)

				return nil
			}))
		}
	})
}

type todayVisit struct {
	ID           int64
	WrittenDate  time.Time
	WrittenStamp time.Time
	MadeDate     time.Time `ant:"default=CURRENT_TIMESTAMP"`
	MadeStamp    time.Time `ant:"default=CURRENT_TIMESTAMP"`
}

var todayVisits = ant.Fields[todayVisit]()

func (todayVisit) Configure(b *ant.ModelBuilder[todayVisit]) {
	b.Column(&todayVisits.WrittenStamp).Type("timestamp(6)")
	b.Column(&todayVisits.MadeStamp).Type("timestamp(6)")
}

type todayVisitDB struct {
	ant.Context
	Visits ant.Table[todayVisit]
}

// Today reads the column as UTC. A time the server makes itself is on the
// session's clock, so it is of today only when the session is in UTC, whether the
// column is a DATETIME or a TIMESTAMP. A time ant writes is of today in both: a
// TIMESTAMP gives it back unchanged to a session in the zone that wrote it (#637).
func TestTodayOfTimesTheServerMakes(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[todayVisitDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		now := time.Date(2030, 1, 1, 0, 10, 0, 0, time.UTC)

		for _, session := range []struct {
			zone string
			made int64
		}{
			{"+00:00", 1},
			{"-06:00", 0},
		} {
			require.NoError(t, db.Tx(ctx, func(tx *todayVisitDB) error {
				_, err := ant.Raw[int](
					tx,
					"SET time_zone = '"+session.zone+"', timestamp = 1893456600",
				).Exec(ctx)
				require.NoError(t, err)

				defer func() {
					_, err := ant.Raw[int](
						tx,
						"SET time_zone = DEFAULT, timestamp = DEFAULT",
					).Exec(ctx)
					require.NoError(t, err)
				}()

				row := &todayVisit{WrittenDate: now, WrittenStamp: now}
				require.NoError(t, tx.Visits.Insert(ctx, row))

				for _, column := range []struct {
					name  string
					field *time.Time
					today int64
				}{
					{"written DATETIME", &todayVisits.WrittenDate, 1},
					{"written TIMESTAMP", &todayVisits.WrittenStamp, 1},
					{"made DATETIME", &todayVisits.MadeDate, session.made},
					{"made TIMESTAMP", &todayVisits.MadeStamp, session.made},
				} {
					today, err := tx.Visits.Where(ant.Eq(&todayVisits.ID, row.ID), ant.Today(column.field)).
						Count(ctx)
					require.NoError(t, err)
					require.Equal(t, column.today, today, "%s in %s", column.name, session.zone)
				}

				return nil
			}))
		}
	})
}

func TestDatePredicatesRefuseUnixColumns(t *testing.T) {
	type voucher struct {
		ID        int64
		ExpiresAt ant.UnixMilli
		StartsAt  *ant.UnixTime
		RenewsAt  sql.Null[ant.UnixMilli]
	}

	type voucherDB struct {
		ant.Context
		Vouchers ant.Table[voucher]
	}

	vouchers := ant.Fields[voucher]()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[voucherDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		now := time.Now().UTC()
		cutoff := ant.UnixMilli{Time: now}
		expired := &voucher{ExpiresAt: ant.UnixMilli{Time: now.Add(-time.Hour)}}
		active := &voucher{ExpiresAt: ant.UnixMilli{Time: now.Add(time.Hour)}}
		require.NoError(t, db.Vouchers.Insert(ctx, expired, active))

		_, err = db.Vouchers.Where(ant.Past(&vouchers.ExpiresAt)).Delete(ctx)
		require.ErrorIs(t, err, ant.ErrUnsupported)
		require.ErrorContains(t, err, "ant.Lt")
		_, err = db.Vouchers.Where(ant.Future(&vouchers.StartsAt)).Count(ctx)
		require.ErrorIs(t, err, ant.ErrUnsupported)
		_, err = db.Vouchers.Where(ant.Today(&vouchers.RenewsAt)).Count(ctx)
		require.ErrorIs(t, err, ant.ErrUnsupported)
		require.ErrorContains(t, err, "ant.Gte")

		n, err := db.Vouchers.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)
		n, err = db.Vouchers.Where(ant.Lt(&vouchers.ExpiresAt, cutoff)).Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		remaining, err := db.Vouchers.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, active.ID, remaining.ID)
	})
}
