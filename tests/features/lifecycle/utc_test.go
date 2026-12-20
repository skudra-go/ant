package lifecycle

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Moment holds a time in every shape a field can take.
type Moment struct {
	ID        int64
	At        time.Time
	Maybe     *time.Time
	NullAt    sql.Null[time.Time]
	Legacy    sql.NullTime
	Stamped   time.Time `ant:"default=(CURRENT_TIMESTAMP)"` // filled by the database, read back on insert
	DeletedAt ant.DeletedAt
}

// Moments is Moment's probe.
var Moments = ant.Fields[Moment]()

// MomentsDB holds it.
type MomentsDB struct {
	ant.Context
	Moments ant.Table[Moment]
}

const momentsDDL = `CREATE TABLE moments (
	id BIGSERIAL PRIMARY KEY,
	at TIMESTAMPTZ NOT NULL,
	maybe TIMESTAMPTZ,
	null_at TIMESTAMPTZ,
	legacy TIMESTAMPTZ,
	stamped TIMESTAMPTZ NOT NULL DEFAULT now(),
	deleted_at TIMESTAMPTZ)`

// A time comes back in UTC, whatever zone the driver decodes it in: pgx gives
// TIMESTAMPTZ in the process's zone, so a row read back would otherwise differ
// from the one written, and a JSON API would render a create as ...Z and a get
// as +02:00. The instant does not move.
func TestTimesReadBackInUTC(t *testing.T) {
	at := time.Date(2026, 11, 14, 23, 29, 49, 978013000, time.UTC)

	inUTC := func(t *testing.T, name string, got time.Time) {
		t.Helper()
		require.Equal(t, time.UTC, got.Location(), "%s is held in UTC", name)
	}

	fixture.RunWith(t, momentsDDL, func(t *testing.T, db *MomentsDB) {
		ctx := t.Context()

		row := &Moment{
			At:     at,
			Maybe:  &at,
			NullAt: sql.Null[time.Time]{V: at, Valid: true},
			Legacy: sql.NullTime{Time: at, Valid: true},
		}
		require.NoError(t, db.Moments.Insert(ctx, row))
		inUTC(t, "a time the insert read back", row.Stamped)

		back, err := db.Moments.NoTracking().Find(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, at, back.At, "identical, not merely the same instant")
		inUTC(t, "a pointer's time", *back.Maybe)
		inUTC(t, "an sql.Null's time", back.NullAt.V)
		inUTC(t, "an sql.NullTime's time", back.Legacy.Time)
		inUTC(t, "a time set by the database", back.Stamped)

		require.NoError(t, db.Moments.DeleteByID(ctx, row.ID))
		deleted, err := db.Moments.WithDeleted().NoTracking().Find(ctx, row.ID)
		require.NoError(t, err)
		require.True(t, deleted.DeletedAt.Valid)
		inUTC(t, "DeletedAt", deleted.DeletedAt.V)

		one, err := ant.Raw[time.Time](db, `SELECT at FROM moments`).First(ctx)
		require.NoError(t, err)
		inUTC(t, "a time read as a single value", *one)
	})

	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		ctx := t.Context()
		user := &fixture.User{Name: "zone", Email: "zone@example.com"}
		require.NoError(t, db.Users.Insert(ctx, user))
		require.NoError(t, db.Posts.Insert(ctx, &fixture.Post{UserID: user.ID, Title: "t"}))

		posts, err := db.Posts.IncludeJoined(&fixture.Posts.User).All(ctx)
		require.NoError(t, err)
		require.Len(t, posts, 1)
		inUTC(t, "a joined query's own time", posts[0].CreatedAt)
		inUTC(t, "a joined include's time", posts[0].User.CreatedAt)

		joined, err := db.Posts.Join(&fixture.Posts.User).
			Select(func(_ *fixture.Post, u *fixture.User) time.Time { return u.CreatedAt }).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, joined, 1)
		inUTC(t, "a time read through a join", joined[0])
	})
}

// Span holds an array of times, which only PostgreSQL has a column for.
type Span struct {
	ID  int64
	Ats []time.Time
}

// SpansDB holds it.
type SpansDB struct {
	ant.Context
	Spans ant.Table[Span]
}

// A slice of times comes back in UTC too.
func TestTimeSliceReadsBackInUTC(t *testing.T) {
	fixture.Postgres(
		t,
		"a TIMESTAMPTZ[] column; the other databases take no slice of times (docs/databases.md, Values the drivers cannot take)",
		func(t *testing.T, target fixture.Target) {
			at := time.Date(2026, 11, 14, 23, 29, 49, 978013000, time.UTC)

			db := fixture.OpenWith[SpansDB](
				t,
				target,
				`CREATE TABLE spans (id BIGSERIAL PRIMARY KEY, ats TIMESTAMPTZ[] NOT NULL)`,
			)

			ctx := t.Context()

			row := &Span{Ats: []time.Time{at, at.Add(time.Hour)}}
			require.NoError(t, db.Spans.Insert(ctx, row))

			back, err := db.Spans.NoTracking().Find(ctx, row.ID)
			require.NoError(t, err)
			require.Equal(t, row.Ats, back.Ats)

			for _, one := range back.Ats {
				require.Equal(t, time.UTC, one.Location(), "each time of a slice is held in UTC")
			}
		},
	)
}

func TestNullableTimeAggregatesReadBackInUTC(t *testing.T) {
	at := time.Date(2026, 11, 14, 23, 29, 49, 978013000, time.UTC)

	fixture.RunWith(t, momentsDDL, func(t *testing.T, db *MomentsDB) {
		ctx := t.Context()
		row := &Moment{At: at, Maybe: &at}
		require.NoError(t, db.Moments.Insert(ctx, row))

		latest, err := ant.MaxOf(ctx, db.Moments.Query(), &Moments.Maybe)
		require.NoError(t, err)
		require.NotNil(t, latest)
		require.True(t, at.Equal(*latest))
		require.Same(t, time.UTC, latest.Location())

		earliest, err := ant.MinOf(ctx, db.Moments.Limit(1), &Moments.Maybe)
		require.NoError(t, err)
		require.NotNil(t, earliest)
		require.True(t, at.Equal(*earliest))
		require.Same(t, time.UTC, earliest.Location())

		empty, err := ant.MaxOf(
			ctx,
			db.Moments.Where(ant.Eq(&Moments.ID, row.ID+1)),
			&Moments.Maybe,
		)
		require.NoError(t, err)
		require.Nil(t, empty)
	})
}

// A NULL is not a time, and a time.Time field cannot hold one: database/sql
// says so in its own words, naming the column, rather than ant giving a zero
// time. A field that may be NULL is a pointer or an sql.Null.
func TestANullTimeIsStillRefused(t *testing.T) {
	const ddl = `CREATE TABLE stamps (id BIGSERIAL PRIMARY KEY, at TIMESTAMPTZ NULL)`

	fixture.RunWith(t, ddl, func(t *testing.T, db *StampsDB) {
		ctx := t.Context()

		_, err := db.DB().ExecContext(ctx, `INSERT INTO stamps (at) VALUES (NULL)`)
		require.NoError(t, err)

		_, err = db.Stamps.NoTracking().First(ctx)
		require.ErrorContains(
			t,
			err,
			`unsupported Scan, storing driver.Value type <nil> into type *time.Time`,
		)

		require.ErrorContains(t, err, `name "at"`)
	})
}

// Stamp has a time that cannot hold NULL.
type Stamp struct {
	ID int64
	At time.Time
}

// Configure lets the table hold the NULL the test writes, which the field's
// type cannot read.
func (Stamp) Configure(b *ant.ModelBuilder[Stamp]) { b.Column(&StampFields.At).Nullable() }

// StampFields is Stamp's probe.
var StampFields = ant.Fields[Stamp]()

// StampsDB holds it.
type StampsDB struct {
	ant.Context
	Stamps ant.Table[Stamp]
}
