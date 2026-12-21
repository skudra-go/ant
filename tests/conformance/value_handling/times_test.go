package value_handling

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceTimes(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		before := time.Now().Add(-time.Minute)
		u := &fixture.User{Name: "t", Email: "t@x"}
		require.NoError(t, app.Users.Insert(ctx, u))
		stored, err := app.Users.Find(ctx, u.ID)
		require.NoError(t, err)
		require.WithinDuration(t, time.Now(), stored.CreatedAt, 2*time.Minute)

		found, err := app.Users.Where(ant.Gt(&fixture.Users.CreatedAt, before)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, found, "a time compares as a time")
	})
}

// Moment holds a time in every shape a model can, to see each bound the same way.
type Moment struct {
	ID        int64
	At        time.Time
	Maybe     *time.Time
	Opt       sql.Null[time.Time]
	Legacy    sql.NullTime
	DeletedAt ant.DeletedAt
}

func (Moment) Configure(b *ant.ModelBuilder[Moment]) { b.Table("moments") }

var Moments = ant.Fields[Moment]()

type MomentDB struct {
	ant.Context
	Moments ant.Table[Moment]
}

// A time is one instant, whatever zone it was made in and whatever holds it: a
// pointer, sql.Null, sql.NullTime, ant.DeletedAt, or an argument of a raw query.
// SQL Server and SQLite keep no zone, so ant stores them all in UTC there.
func TestConformanceTimeShapes(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		ts := fixture.Timestamps[target.Name]
		_, err := target.DB.ExecContext(ctx, fmt.Sprintf(
			`CREATE TABLE moments (
			id BIGINT PRIMARY KEY,
			at %[1]s NOT NULL,
			maybe %[1]s NULL,
			opt %[1]s NULL,
			legacy %[1]s NULL,
			deleted_at %[1]s NULL)`,
			ts,
		))
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE moments")
		})

		db, err := ant.Open[MomentDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		east := time.FixedZone("UTC+3", 3*60*60)
		at := time.Date(2026, 1, 2, 15, 4, 5, 0, east) // 12:04:05 UTC
		later := at.Add(time.Hour)

		full := &Moment{
			ID:        1,
			At:        at,
			Maybe:     &at,
			Opt:       sql.Null[time.Time]{V: at, Valid: true},
			Legacy:    sql.NullTime{Time: at, Valid: true},
			DeletedAt: ant.DeletedAt{Null: sql.Null[time.Time]{V: at, Valid: true}},
		}

		empty := &Moment{ID: 2, At: at}
		require.NoError(t, db.Moments.Insert(ctx, full, empty))

		read := func(id int64) *Moment {
			t.Helper()

			m, err := db.Moments.WithDeleted().Where(ant.Eq(&Moments.ID, id)).First(ctx)
			require.NoError(t, err)

			return m
		}

		t.Run("each shape reads back as the same instant", func(t *testing.T) {
			m := read(1)
			require.True(t, at.Equal(m.At), "time.Time: %v", m.At)
			require.NotNil(t, m.Maybe)
			require.True(t, at.Equal(*m.Maybe), "*time.Time: %v", *m.Maybe)
			require.True(t, at.Equal(m.Opt.V), "sql.Null: %v", m.Opt.V)
			require.True(t, at.Equal(m.Legacy.Time), "sql.NullTime: %v", m.Legacy.Time)
			require.True(t, at.Equal(m.DeletedAt.V), "ant.DeletedAt: %v", m.DeletedAt.V)

			m = read(2)
			require.Nil(t, m.Maybe)
			require.False(t, m.Opt.Valid)
			require.False(t, m.Legacy.Valid)
			require.False(t, m.DeletedAt.Valid)
		})

		t.Run("each shape finds its row", func(t *testing.T) {
			conds := map[string]ant.Cond{
				"time.Time":    ant.Eq(&Moments.At, at),
				"*time.Time":   ant.Eq(&Moments.Maybe, &at),
				"sql.Null":     ant.Eq(&Moments.Opt, sql.Null[time.Time]{V: at, Valid: true}),
				"sql.NullTime": ant.Eq(&Moments.Legacy, sql.NullTime{Time: at, Valid: true}),
				"ant.DeletedAt": ant.Eq(
					&Moments.DeletedAt,
					ant.DeletedAt{Null: sql.Null[time.Time]{V: at, Valid: true}},
				),
			}

			for name, cond := range conds {
				n, err := db.Moments.WithDeleted().
					Where(cond).
					Where(ant.Eq(&Moments.ID, int64(1))).
					Count(ctx)
				require.NoError(t, err, name)
				require.EqualValues(t, 1, n, name)
			}
		})

		t.Run("an update stores the same instant", func(t *testing.T) {
			_, err := db.Moments.WithDeleted().Where(ant.Eq(&Moments.ID, int64(2))).Update(ctx,
				ant.Set(&Moments.Maybe, &later),
				ant.Set(&Moments.Opt, sql.Null[time.Time]{V: later, Valid: true}),
				ant.Set(&Moments.Legacy, sql.NullTime{Time: later, Valid: true}))
			require.NoError(t, err)

			m := read(2)
			require.True(t, later.Equal(*m.Maybe), "*time.Time: %v", *m.Maybe)
			require.True(t, later.Equal(m.Opt.V), "sql.Null: %v", m.Opt.V)
			require.True(t, later.Equal(m.Legacy.Time), "sql.NullTime: %v", m.Legacy.Time)
		})

		t.Run("a raw query's argument is the same instant", func(t *testing.T) {
			n, err := ant.Raw[int64](db, "SELECT COUNT(*) FROM moments WHERE at = ?", at).First(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, *n)

			n, err = ant.Raw[int64](
				db,
				"SELECT COUNT(*) FROM moments WHERE maybe = @when",
				sql.Named("when", &at),
			).First(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, *n)
		})

		// database/sql reads an sql.Null of a pointer, or of an interface, as
		// what it holds, so those are times too, stored raw or by an update ant
		// renders, and read back past ant.
		t.Run("an sql.Null that holds a time stores the same instant", func(t *testing.T) {
			args := map[string]any{
				"sql.Null[*time.Time]":  sql.Null[*time.Time]{V: &at, Valid: true},
				"sql.Null[any]":         sql.Null[any]{V: at, Valid: true},
				"sql.Null[any] pointer": sql.Null[any]{V: &at, Valid: true},
				"sql.Null[sql.NullTime]": sql.Null[sql.NullTime]{
					V:     sql.NullTime{Time: at, Valid: true},
					Valid: true,
				},
			}

			storedAt := func(t *testing.T) time.Time {
				t.Helper()

				var stored time.Time
				require.NoError(t, target.DB.QueryRowContext(ctx,
					"SELECT legacy FROM moments WHERE id = 2").Scan(&stored))

				return stored
			}

			for name, arg := range args {
				_, err := ant.Raw[int64](
					db,
					"UPDATE moments SET legacy = ? WHERE id = 2",
					arg,
				).Exec(ctx)
				require.NoError(t, err, name)
				require.True(t, at.Equal(storedAt(t)), "%s, raw: stored %v", name, storedAt(t))

				_, err = ant.Raw[int64](
					db,
					"UPDATE moments SET legacy = NULL WHERE id = 2",
				).Exec(ctx)
				require.NoError(t, err)

				_, err = db.Moments.WithDeleted().
					Where(ant.Eq(&Moments.ID, int64(2))).
					Update(ctx, ant.SetExpr(&Moments.Legacy, ant.SQL[sql.NullTime]("?", arg)))
				require.NoError(t, err, name)
				require.True(t, at.Equal(storedAt(t)), "%s, rendered: stored %v", name, storedAt(t))
			}
		})

		t.Run("the stored clock is the same, past ant", func(t *testing.T) {
			var stored time.Time
			require.NoError(t, target.DB.QueryRowContext(ctx,
				"SELECT maybe FROM moments WHERE id = 1").Scan(&stored))

			require.True(t, at.Equal(stored), "stored %v", stored)
		})
	})
}

// Event keeps its times as Unix milliseconds.
type Event struct {
	ID        int64
	Name      string
	CreatedAt ant.UnixMilli
	UpdatedAt ant.UnixMilli
}

// EventDB holds Event.
type EventDB struct {
	ant.Context
	Events ant.Table[Event]
}

var Events = ant.Fields[Event]()

// UnixMilli stores a time as milliseconds since 1970 in an integer column, and
// CreatedAt and UpdatedAt of that type are maintained like a time.Time: events
// within one second keep their order, which UnixTime's seconds lose (#366).
// What the struct holds after a write is what the column holds.
func TestConformanceUnixMilli(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[EventDB](ctx, target.Dialect, target.DSN, ant.WithTracking(true))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		first := &Event{Name: "a"}
		require.NoError(t, db.Events.Insert(ctx, first))
		require.False(t, first.CreatedAt.IsZero())

		require.Equal(
			t,
			first.CreatedAt.Truncate(time.Millisecond),
			first.CreatedAt.Time,
			"held as stored",
		)

		stored, err := ant.Raw[int64](
			db,
			"SELECT created_at FROM events WHERE id = ?",
			first.ID,
		).First(ctx)
		require.NoError(t, err)
		require.Equal(t, first.CreatedAt.UnixMilli(), *stored)

		time.Sleep(3 * time.Millisecond)

		second := &Event{Name: "b"}
		require.NoError(t, db.Events.Insert(ctx, second))

		require.True(
			t,
			second.CreatedAt.After(first.CreatedAt.Time),
			"milliseconds apart, in order",
		)

		found, err := db.Events.Find(ctx, first.ID)
		require.NoError(t, err)
		require.True(t, first.CreatedAt.Equal(found.CreatedAt.Time))
		require.Equal(t, time.UTC, found.CreatedAt.Location())

		time.Sleep(3 * time.Millisecond)

		found.Name = "renamed"

		require.NoError(t, db.SaveChanges(ctx))
		require.True(t, found.UpdatedAt.After(found.CreatedAt.Time), "UpdatedAt moved on")

		at := time.Date(2026, 1, 2, 3, 4, 5, 678_000_000, time.UTC)
		imported := &Event{Name: "c", CreatedAt: ant.UnixMilli{Time: at}}
		require.NoError(t, db.Events.Insert(ctx, imported))

		back, err := db.Events.Find(ctx, imported.ID)
		require.NoError(t, err)
		require.True(t, at.Equal(back.CreatedAt.Time), "a time you set is kept to the millisecond")

		older, err := db.Events.Where(ant.Lt(&Events.CreatedAt, second.CreatedAt)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, older, "compares as an integer")
	})
}

// On SQLite a time is stored as text that SQLite's own date functions read, so
// raw SQL over it and Past, which compares with CURRENT_TIMESTAMP, find the row.
// Before, the driver wrote Go's time.String, and date() gave NULL (#216).
func TestConformanceSQLiteTimesReadBySQLite(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlite"}, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()

		u := &fixture.User{Name: "t", Email: "t@x"}
		require.NoError(t, app.Users.Insert(ctx, u))

		today, err := ant.Raw[int64](
			app,
			"SELECT COUNT(*) FROM users WHERE date(created_at) = date('now')",
		).First(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, *today)

		past, err := app.Users.Where(ant.Past(&fixture.Users.CreatedAt)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, past)

		stored, err := app.Users.Find(ctx, u.ID)
		require.NoError(t, err)
		require.WithinDuration(t, time.Now(), stored.CreatedAt, 2*time.Minute)

		n, err := app.Users.Where(ant.Eq(&fixture.Users.CreatedAt, stored.CreatedAt)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "a time read back matches itself")
	})
}

// A time that is not set yet is the zero time, which every database stores and
// reads back as such, in each shape that holds one, and which finds its row. The
// MySQL driver writes it as 0000-00-00, which the server refuses (#389).
func TestConformanceZeroTime(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, fmt.Sprintf(
			`CREATE TABLE moments (
			id BIGINT PRIMARY KEY,
			at %[1]s NOT NULL,
			maybe %[1]s NULL,
			opt %[1]s NULL,
			legacy %[1]s NULL,
			deleted_at %[1]s NULL)`,
			fixture.Timestamps[target.Name],
		))
		require.NoError(t, err)

		db, err := ant.Open[MomentDB](ctx, target.Dialect, target.DSN, ant.WithTracking(true))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		zero := time.Time{}
		full := &Moment{
			ID:     1,
			Maybe:  &zero,
			Opt:    sql.Null[time.Time]{Valid: true},
			Legacy: sql.NullTime{Valid: true},
		}
		require.NoError(t, db.Moments.Insert(ctx, full))

		_, err = db.Moments.InsertMany(ctx, []*Moment{{ID: 2}, {ID: 3}})
		require.NoError(t, err)

		read := func(id int64) *Moment {
			t.Helper()

			m, err := db.Moments.NoTracking().Where(ant.Eq(&Moments.ID, id)).Single(ctx)
			require.NoError(t, err)

			return m
		}

		m := read(1)
		require.True(t, m.At.IsZero(), "time.Time: %v", m.At)
		require.NotNil(t, m.Maybe)
		require.True(t, m.Maybe.IsZero(), "*time.Time: %v", *m.Maybe)
		require.True(t, m.Opt.Valid && m.Opt.V.IsZero(), "sql.Null: %v", m.Opt)
		require.True(t, m.Legacy.Valid && m.Legacy.Time.IsZero(), "sql.NullTime: %v", m.Legacy)
		require.True(t, read(2).At.IsZero())
		require.Nil(t, read(2).Maybe)

		n, err := db.Moments.Where(ant.Eq(&Moments.At, zero)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, n, "a condition")

		counted, err := ant.Raw[int64](
			db,
			"SELECT count(*) FROM moments WHERE at = ?",
			zero,
		).First(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, *counted, "an argument of a raw query")

		// Set, and unset again, by a save.
		tracked, err := db.Moments.Where(ant.Eq(&Moments.ID, int64(2))).Single(ctx)
		require.NoError(t, err)

		at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		tracked.At = at

		require.NoError(t, db.SaveChanges(ctx))
		require.True(t, at.Equal(read(2).At))

		tracked.At = time.Time{}

		require.NoError(t, db.SaveChanges(ctx))
		require.True(t, read(2).At.IsZero())
	})
}
