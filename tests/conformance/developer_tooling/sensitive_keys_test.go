package developer_tooling

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Locker's key is a secret. The columns that refer to it are not marked.
type Locker struct {
	Token  string
	Visits []Visit
	Rooms  []Room
}

func (Locker) Configure(b *ant.ModelBuilder[Locker]) {
	b.Key(&Lockers.Token)
	b.Column(&Lockers.Token).Sensitive()
	b.HasMany(&Lockers.Visits).ForeignKey(&Visits.LockerToken)
	b.ManyToMany(&Lockers.Rooms).Through("locker_rooms").PivotColumns("locker_token", "room_id")
}

type Visit struct {
	ID          int64
	Name        string
	LockerToken string
	Locker      *Locker
}

func (Visit) Configure(b *ant.ModelBuilder[Visit]) {
	b.BelongsTo(&Visits.Locker).ForeignKey(&Visits.LockerToken)
}

type Room struct {
	ID   int64
	Name string
}

// LockerRoom is the join table of Locker.Rooms, found by the pair it holds.
type LockerRoom struct {
	LockerToken string
	RoomID      int64
	DeletedAt   ant.DeletedAt
}

func (LockerRoom) Configure(b *ant.ModelBuilder[LockerRoom]) {
	b.CompositeKey(ant.F(&LockerRooms.LockerToken), ant.F(&LockerRooms.RoomID))
}

var (
	Lockers     = ant.Fields[Locker]()
	Visits      = ant.Fields[Visit]()
	Rooms       = ant.Fields[Room]()
	LockerRooms = ant.Fields[LockerRoom]()
)

type LockerDB struct {
	ant.Context
	Lockers     ant.Table[Locker]
	Visits      ant.Table[Visit]
	Rooms       ant.Table[Room]
	LockerRooms ant.Table[LockerRoom]
}

// A sensitive key stays out of logs where ant copies it into a column that is not
// marked: the foreign key of a child, and the model of a join table (#638).
func TestSensitiveKeyCopiedToUnmarkedColumns(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		db, err := ant.Open[LockerDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithLogger(logger, ant.LogValues()),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		one, two := &Locker{Token: "secret-1"}, &Locker{Token: "secret-2"}
		require.NoError(t, db.Lockers.Insert(ctx, one, two))

		hall, lab := &Room{Name: "hall"}, &Room{Name: "lab"}
		require.NoError(t, db.Rooms.Insert(ctx, hall, lab))

		hidden := func(name string, run func() error) {
			t.Helper()

			t.Run(name, func(t *testing.T) {
				logs.Reset()
				require.NoError(t, run())
				require.NotContains(t, logs.String(), "secret-")
				require.Contains(t, logs.String(), "[redacted]")
			})
		}

		linked := func(token string, rooms ...int64) {
			t.Helper()

			rows, err := db.LockerRooms.Where(ant.Eq(&LockerRooms.LockerToken, token)).
				OrderBy(&LockerRooms.RoomID).All(ctx)
			require.NoError(t, err)

			var got []int64

			for _, row := range rows {
				got = append(got, row.RoomID)
			}

			require.Equal(t, rooms, got)
		}

		visits := func(token string, names ...string) {
			t.Helper()

			rows, err := db.Visits.Where(ant.Eq(&Visits.LockerToken, token)).
				OrderBy(&Visits.Name).
				All(ctx)
			require.NoError(t, err)

			var got []string

			for _, row := range rows {
				got = append(got, row.Name)
			}

			require.Equal(t, names, got)
		}

		hidden("Link", func() error { return ant.Link(ctx, db, one, &Lockers.Rooms, hall, lab) })
		hidden("Link again", func() error { return ant.Link(ctx, db, one, &Lockers.Rooms, hall) })
		linked(one.Token, hall.ID, lab.ID)

		_, err = db.LockerRooms.Where(ant.Eq(&LockerRooms.RoomID, hall.ID)).Delete(ctx)
		require.NoError(t, err)
		linked(one.Token, lab.ID)

		hidden("Link of a deleted pair", func() error {
			return ant.Link(ctx, db, one, &Lockers.Rooms, hall)
		})

		linked(one.Token, hall.ID, lab.ID)

		hidden("SyncLinks", func() error {
			return ant.SyncLinks(ctx, db, two, &Lockers.Rooms, lab)
		})

		linked(two.Token, lab.ID)

		hidden("SaveChanges that links", func() error {
			session := ant.Session(db)

			locker, err := session.Lockers.Include(&Lockers.Rooms).
				Where(ant.Eq(&Lockers.Token, two.Token)).Single(ctx)
			if err != nil {
				return err
			}

			room, err := session.Rooms.Find(ctx, hall.ID)
			if err != nil {
				return err
			}

			locker.Rooms = append(locker.Rooms, *room)

			return session.SaveChanges(ctx)
		})

		linked(two.Token, hall.ID, lab.ID)

		hidden("Insert with one child", func() error {
			return db.Lockers.Insert(ctx, &Locker{Token: "secret-3", Visits: []Visit{{Name: "a"}}})
		})

		visits("secret-3", "a")

		hidden("Insert with children", func() error {
			return db.Lockers.Insert(
				ctx,
				&Locker{Token: "secret-4", Visits: []Visit{{Name: "b"}, {Name: "c"}}},
			)
		})

		visits("secret-4", "b", "c")

		hidden("Insert with a parent", func() error {
			return db.Visits.Insert(ctx, &Visit{Name: "d", Locker: &Locker{Token: "secret-5"}})
		})

		visits("secret-5", "d")

		hidden("Insert of a child that holds the key", func() error {
			return db.Visits.Insert(
				ctx,
				&Visit{Name: "e", LockerToken: "secret-6", Locker: &Locker{Token: "secret-6"}},
			)
		})

		visits("secret-6", "e")

		hidden("SaveChanges that moves a child", func() error {
			session := ant.Session(db)

			visit, err := session.Visits.Where(ant.Eq(&Visits.Name, "a")).Single(ctx)
			if err != nil {
				return err
			}

			visit.Locker, err = session.Lockers.Find(ctx, one.Token)
			if err != nil {
				return err
			}

			return session.SaveChanges(ctx)
		})

		visits(one.Token, "a")
		visits("secret-3")
	})
}
