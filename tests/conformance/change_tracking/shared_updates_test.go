package change_tracking

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Parcel is seen through a filter that binds as many values as its context says.
type Parcel struct {
	ID    int64
	Name  string
	Depot int
}

// Parcels is Parcel's probe.
var Parcels = ant.Fields[Parcel]()

type depotsKey struct{}

func (Parcel) Configure(b *ant.ModelBuilder[Parcel]) {
	b.Filter("depots", func(ctx context.Context) ant.Cond {
		n, _ := ctx.Value(depotsKey{}).(int)
		depots := make([]int, n+1)

		for i := range depots {
			depots[i] = i
		}

		return ant.In(&Parcels.Depot, depots...)
	})
}

// updateCount counts the UPDATE statements a context runs, and refuses the one with
// the number refuse.
type updateCount struct{ n, refuse int }

var errRefused = errors.New("refused")

func (c *updateCount) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if strings.HasPrefix(s.SQL, "UPDATE") {
		c.n++

		if c.n == c.refuse {
			return ctx, errRefused
		}
	}

	return ctx, nil
}

func (*updateCount) After(context.Context, *ant.Statement, ant.Outcome) {}

// Shift is the only one updated at its time.
type Shift struct {
	ID        int64
	Name      string
	UpdatedAt time.Time
}

// Shifts is Shift's probe.
var Shifts = ant.Fields[Shift]()

func (Shift) Configure(b *ant.ModelBuilder[Shift]) { b.Index(&Shifts.UpdatedAt).Unique() }

// Crate is kept in a table with the name a shared UPDATE gives its new values.
type Crate struct {
	ID   int64
	Name string
}

// Crates is Crate's probe.
var Crates = ant.Fields[Crate]()

func (Crate) Configure(b *ant.ModelBuilder[Crate]) { b.Table("ant_rows") }

type sharedDB struct {
	ant.Context
	Parcels ant.Table[Parcel]
	Shifts  ant.Table[Shift]
	Crates  ant.Table[Crate]
}

func openShared(t *testing.T, target testdb.Target, opts ...ant.Option) *sharedDB {
	t.Helper()

	db, err := ant.Open[sharedDB](t.Context(), target.Dialect, target.DSN, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

// A shared UPDATE is split when the values its filters bind leave too little room
// for its rows, and only then (#698).
func TestSharedUpdateLeavesRoomForFilters(t *testing.T) {
	// Each of the 200 rows binds its key and its name. SQLite takes 32,766 values,
	// and PostgreSQL gets a list that would pass its limit as one array.
	cases := map[string][]struct{ depots, updates int }{
		"sqlite":   {{1, 1}, {32500, 2}, {32752, 29}},
		"postgres": {{1, 1}, {65000, 1}, {65535, 1}, {70000, 1}},
	}

	testdb.ForOnly(
		t,
		[]string{"postgres", "sqlite"},
		func(t *testing.T, target testdb.Target) {
			seen := &updateCount{}
			db := openShared(t, target, ant.WithInterceptor(seen))

			parcels := make([]*Parcel, 200)
			for i := range parcels {
				parcels[i] = &Parcel{Name: "new"}
			}

			require.NoError(t, db.Parcels.Insert(t.Context(), parcels...))

			stored := func(name string) {
				t.Helper()

				n, err := db.Parcels.Where(ant.Eq(&Parcels.Name, name)).Count(t.Context())
				require.NoError(t, err)
				require.EqualValues(t, 200, n)
			}

			for _, c := range cases[target.Name] {
				// The filter has one value more than its context says.
				ctx := context.WithValue(t.Context(), depotsKey{}, c.depots-1)
				name := strconv.Itoa(c.depots)

				s := ant.Session(db)
				loaded, err := s.Parcels.All(t.Context())
				require.NoError(t, err)

				for _, p := range loaded {
					p.Name = "saved" + name
				}

				seen.n = 0

				require.NoError(t, s.SaveChanges(ctx), name)
				require.Equal(t, c.updates, seen.n, "SaveChanges under %s values", name)
				stored("saved" + name)

				for _, p := range parcels {
					p.Name = "updated" + name
				}

				seen.n = 0

				n, err := db.Parcels.UpdateMany(ctx, parcels, ant.F(&Parcels.Name))
				require.NoError(t, err, name)
				require.EqualValues(t, 200, n)
				require.Equal(t, c.updates, seen.n, "UpdateMany under %s values", name)
				stored("updated" + name)
			}
		},
	)
}

// A shared UPDATE that is split is still one write: if its second part fails, the
// first does not stay, and a save can be tried again (#698).
func TestSplitUpdateIsWrittenWholeOrNotAtAll(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlite"}, func(t *testing.T, target testdb.Target) {
		seen := &updateCount{}
		db := openShared(t, target, ant.WithInterceptor(seen))
		ctx := context.WithValue(t.Context(), depotsKey{}, 32499)

		parcels := make([]*Parcel, 200)
		for i := range parcels {
			parcels[i] = &Parcel{Name: "new"}
		}

		require.NoError(t, db.Parcels.Insert(t.Context(), parcels...))

		named := func(t *testing.T, on *sharedDB, name string) {
			t.Helper()

			n, err := on.Parcels.Where(ant.Eq(&Parcels.Name, name)).Count(t.Context())
			require.NoError(t, err)
			require.EqualValues(t, 200, n)
		}

		// fails runs write with its second UPDATE refused, then with none.
		fails := func(t *testing.T, on *sharedDB, before, after string, write func() error) {
			t.Helper()

			seen.n, seen.refuse = 0, 2

			require.ErrorIs(t, write(), errRefused)
			require.Equal(t, 2, seen.n)
			named(t, on, before)

			seen.n, seen.refuse = 0, 0

			require.NoError(t, write())
			require.Equal(t, 2, seen.n)
			named(t, on, after)
		}

		edited := func(t *testing.T, name string) *sharedDB {
			t.Helper()

			s := ant.Session(db)
			loaded, err := s.Parcels.All(t.Context())
			require.NoError(t, err)

			for _, p := range loaded {
				p.Name = name
			}

			return s
		}

		updateMany := func(on *sharedDB, name string) func() error {
			return func() error {
				for _, p := range parcels {
					p.Name = name
				}

				_, err := on.Parcels.UpdateMany(ctx, parcels, ant.F(&Parcels.Name))

				return err
			}
		}

		t.Run("SaveChanges", func(t *testing.T) {
			s := edited(t, "saved")

			fails(t, db, "new", "saved", func() error { return s.SaveChanges(ctx) })
		})

		t.Run("SaveChanges in a transaction", func(t *testing.T) {
			s := edited(t, "saved in tx")

			require.NoError(t, s.Tx(t.Context(), func(tx *sharedDB) error {
				fails(t, tx, "saved", "saved in tx", func() error { return tx.SaveChanges(ctx) })

				return nil
			}))

			named(t, db, "saved in tx")
		})

		t.Run("UpdateMany", func(t *testing.T) {
			fails(t, db, "saved in tx", "updated", updateMany(db, "updated"))
		})

		t.Run("UpdateMany in a transaction", func(t *testing.T) {
			require.NoError(t, db.Tx(t.Context(), func(tx *sharedDB) error {
				fails(t, tx, "updated", "updated in tx", updateMany(tx, "updated in tx"))

				return nil
			}))

			named(t, db, "updated in tx")
		})
	})
}

// A row may take the update time that the row saved before it gives up (#699).
func TestSaveHandsOverUniqueUpdateTime(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		at := func(second int) time.Time { return time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC) }

		var clock []time.Time

		db := openShared(t, target, ant.WithNow(func() time.Time {
			now := clock[0]
			clock = clock[1:]

			return now
		}))

		// The clock serves the rows in the order they are saved, the last first.
		clock = []time.Time{at(9), at(9), at(9), at(9)}

		require.NoError(t, db.Shifts.Insert(
			t.Context(),
			&Shift{Name: "early", UpdatedAt: at(1)},
			&Shift{Name: "late", UpdatedAt: at(2)},
		))

		s := ant.Session(db)
		shifts, err := s.Shifts.OrderByDesc(&Shifts.ID).All(t.Context())
		require.NoError(t, err)
		require.Len(t, shifts, 2)

		for _, shift := range shifts {
			shift.Name += "r"
		}

		clock = []time.Time{at(5), at(2)}

		require.NoError(t, s.SaveChanges(t.Context()))

		stored, err := db.Shifts.OrderBy(&Shifts.ID).All(t.Context())
		require.NoError(t, err)
		require.True(t, stored[0].UpdatedAt.Equal(at(2)), stored[0].UpdatedAt)
		require.True(t, stored[1].UpdatedAt.Equal(at(5)), stored[1].UpdatedAt)
	})
}

// The new values of a shared UPDATE never have the name of the table it writes
// (#700).
func TestSharedUpdateOfTableNamedLikeItsValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openShared(t, target)
		crates := []*Crate{{Name: "a"}, {Name: "b"}}
		require.NoError(t, db.Crates.Insert(t.Context(), crates...))

		names := func() []string {
			out, err := ant.Pluck(t.Context(), db.Crates.OrderBy(&Crates.ID), &Crates.Name)
			require.NoError(t, err)

			return out
		}

		s := ant.Session(db)
		loaded, err := s.Crates.OrderBy(&Crates.ID).All(t.Context())
		require.NoError(t, err)

		for _, c := range loaded {
			c.Name += "1"
		}

		require.NoError(t, s.SaveChanges(t.Context()))
		require.Equal(t, []string{"a1", "b1"}, names())

		for _, c := range crates {
			c.Name += "2"
		}

		_, err = db.Crates.UpdateMany(t.Context(), crates, ant.F(&Crates.Name))
		require.NoError(t, err)
		require.Equal(t, []string{"a2", "b2"}, names())
	})
}
