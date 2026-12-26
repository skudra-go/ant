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

// Drawer's key holds the key of its Vault, and its State is filled by the database.
type Drawer struct {
	VaultToken string
	Number     int64
	Name       string
	State      string
}

func (Drawer) Configure(b *ant.ModelBuilder[Drawer]) {
	b.CompositeKey(ant.F(&Drawers.VaultToken), ant.F(&Drawers.Number))
	b.Column(&Drawers.State).Default("'free'")
}

type Vault struct {
	Token   string
	Drawers []Drawer
}

func (Vault) Configure(b *ant.ModelBuilder[Vault]) {
	b.Key(&Vaults.Token)
	b.Column(&Vaults.Token).Sensitive()
	b.HasMany(&Vaults.Drawers).ForeignKey(&Drawers.VaultToken)
}

// Loan is checked against the Vault it was loaded with.
type Loan struct {
	ID         int64
	VaultToken string `ant:"token"`
	Vault      *Vault
}

func (Loan) Configure(b *ant.ModelBuilder[Loan]) {
	b.BelongsTo(&Loans.Vault).ForeignKey(&Loans.VaultToken)
}

var (
	Vaults  = ant.Fields[Vault]()
	Drawers = ant.Fields[Drawer]()
	Loans   = ant.Fields[Loan]()
)

type VaultDB struct {
	ant.Context
	Vaults  ant.Table[Vault]
	Drawers ant.Table[Drawer]
	Loans   ant.Table[Loan]
}

// A save that copies a sensitive key into a child hides it in every statement it
// writes for the child, those that find the child's row included, and in the error if
// the row is gone (#638).
func TestSensitiveKeyThatFindsAChild(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		db, err := ant.Open[VaultDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithLogger(logger, ant.LogValues()),
		)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		hidden := func(t *testing.T, run func() error) {
			t.Helper()

			logs.Reset()
			require.NoError(t, run())
			require.NotContains(t, logs.String(), "secret-")
			require.Contains(t, logs.String(), "[redacted]")
		}

		stored := func(t *testing.T, want ...*Drawer) {
			t.Helper()

			rows, err := db.Drawers.OrderBy(&Drawers.Number).All(ctx)
			require.NoError(t, err)
			require.Equal(t, want, rows)
		}

		vault := &Vault{Token: "secret-1", Drawers: []Drawer{{Number: 1, Name: "a"}}}

		t.Run("Insert reads a default back", func(t *testing.T) {
			hidden(t, func() error { return db.Vaults.Insert(ctx, vault) })

			want := Drawer{
				VaultToken: "secret-1",
				Number:     1,
				Name:       "a",
				State:      "free",
			}
			require.Equal(t, []Drawer{want}, vault.Drawers)
			stored(t, &want)
		})

		save := func(d Drawer) error {
			session := ant.Session(db)
			sent := &Vault{Token: d.VaultToken, Drawers: []Drawer{d}}

			err := ant.TrackGraph(ctx, session, sent, func(n ant.GraphNode) ant.State {
				if n.Parent == nil {
					return ant.Unchanged
				}

				return ant.Modified
			})
			if err != nil {
				return err
			}

			return session.SaveChanges(ctx)
		}

		used := Drawer{
			VaultToken: "secret-1",
			Number:     1,
			Name:       "b",
			State:      "used",
		}

		t.Run("SaveChanges of a graph from outside", func(t *testing.T) {
			hidden(t, func() error { return save(used) })
			stored(t, &used)
		})

		t.Run("SaveChanges of a child that is gone", func(t *testing.T) {
			gone := used
			gone.Number = 9

			err := save(gone)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.NotContains(t, err.Error(), "secret-")
			require.Contains(t, err.Error(), "[redacted]")
		})

		t.Run("SaveChanges that checks the key it replaces", func(t *testing.T) {
			other := &Vault{Token: "secret-2"}
			require.NoError(t, db.Vaults.Insert(ctx, other))

			loan := &Loan{VaultToken: "secret-1"}
			require.NoError(t, db.Loans.Insert(ctx, loan))

			hidden(t, func() error {
				session := ant.Session(db)

				loaded, err := session.Loans.Find(ctx, loan.ID)
				if err != nil {
					return err
				}

				loaded.Vault, err = session.Vaults.Find(ctx, other.Token)
				if err != nil {
					return err
				}

				return session.SaveChanges(ctx)
			})

			moved, err := db.Loans.Find(ctx, loan.ID)
			require.NoError(t, err)
			require.Equal(t, "secret-2", moved.VaultToken)
		})
	})
}
