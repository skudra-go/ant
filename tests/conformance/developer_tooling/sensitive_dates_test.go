package developer_tooling

import (
	"bytes"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Birthday is keyed by a day that is a secret. The columns that refer to it are not
// marked.
type Birthday struct {
	Day   time.Time
	Gifts []Gift
}

func (Birthday) Configure(b *ant.ModelBuilder[Birthday]) {
	b.Key(&Birthdays.Day).NotGenerated()
	b.Column(&Birthdays.Day).Type("date").Sensitive()
	b.HasMany(&Birthdays.Gifts).ForeignKey(&Gifts.BirthdayDay)
}

type Gift struct {
	ID          int64
	Name        string
	BirthdayDay time.Time
	Birthday    *Birthday
}

func (Gift) Configure(b *ant.ModelBuilder[Gift]) {
	b.Column(&Gifts.BirthdayDay).Type("date")
	b.BelongsTo(&Gifts.Birthday).ForeignKey(&Gifts.BirthdayDay)
}

var (
	Birthdays = ant.Fields[Birthday]()
	Gifts     = ant.Fields[Gift]()
)

type BirthdayDB struct {
	ant.Context
	Birthdays ant.Table[Birthday]
	Gifts     ant.Table[Gift]
}

// A sensitive date keeps its day where ant hides it, as a date that is not
// sensitive does: hiding it does not drop the mark that says it is a day (#638).
func TestSensitiveDateKeepsItsDay(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		db, err := ant.Open[BirthdayDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithLogger(logger, ant.LogValues()),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		// One in the morning here is the day before in UTC.
		zone := time.FixedZone("east", 12*3600)
		tenth := time.Date(2026, 3, 10, 1, 0, 0, 0, zone)
		twelfth := time.Date(2026, 3, 12, 1, 0, 0, 0, zone)

		gifts := func(day string, names ...string) {
			t.Helper()

			rows, err := db.Gifts.OrderBy(&Gifts.Name).All(ctx)
			require.NoError(t, err)

			var got []string

			for _, row := range rows {
				if row.BirthdayDay.Format(time.DateOnly) == day {
					got = append(got, row.Name)
				}
			}

			require.Equal(t, names, got)
		}

		one := &Birthday{Day: tenth, Gifts: []Gift{{Name: "a"}, {Name: "b"}}}
		require.NoError(t, db.Birthdays.Insert(ctx, one))
		require.NoError(t, db.Birthdays.Insert(ctx, &Birthday{Day: twelfth}))
		gifts("2026-03-10", "a", "b")

		parent := &Birthday{Day: time.Date(2026, 3, 14, 1, 0, 0, 0, zone)}
		require.NoError(t, db.Gifts.Insert(ctx, &Gift{Name: "c", Birthday: parent}))
		gifts("2026-03-14", "c")

		_, err = db.Birthdays.Find(ctx, tenth)
		require.NoError(t, err)

		found, err := db.Birthdays.Include(&Birthdays.Gifts).Find(ctx, tenth)
		require.NoError(t, err)
		require.Len(t, found.Gifts, 2)

		related, err := ant.Related(db, one, &Birthdays.Gifts).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, related)

		session := ant.Session(db)

		gift, err := session.Gifts.Where(ant.Eq(&Gifts.Name, "a")).Single(ctx)
		require.NoError(t, err)

		gift.Birthday, err = session.Birthdays.Find(ctx, twelfth)
		require.NoError(t, err)
		require.NoError(t, session.SaveChanges(ctx))
		gifts("2026-03-10", "b")
		gifts("2026-03-12", "a")

		require.NotContains(t, logs.String(), "2026-03-")
		require.Contains(t, logs.String(), "[redacted]")
	})
}
