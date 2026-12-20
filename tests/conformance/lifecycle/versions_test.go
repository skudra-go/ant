package lifecycle

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Ledger is a versioned model with a unique code, for upserts.
type Ledger struct {
	ID      int64
	Code    string
	Total   int
	Version int64 `ant:"version"`
}

func (Ledger) Configure(b *ant.ModelBuilder[Ledger]) {
	b.Table("ledgers")
	b.Index(&Ledgers.Code).Unique()
}

var Ledgers = ant.Fields[Ledger]()

type LedgerDB struct {
	ant.Context
	Ledgers ant.Table[Ledger]
}

// Stamp is checked by a token the application keeps, which a save carries in
// its WHERE but need not change.
type Stamp struct {
	ID    int64
	Code  string
	Token string `ant:"token"`
}

func (Stamp) Configure(b *ant.ModelBuilder[Stamp]) {
	b.Table("stamps")
}

var Stamps = ant.Fields[Stamp]()

type StampDB struct {
	ant.Context
	Stamps ant.Table[Stamp]
}

// Two requests that make the same edit both save, as on every database: the
// second matches the row and changes nothing, which MySQL counts as zero (#215).
// A copy whose token is stale is still a conflict, though its values are the
// row's, since the check that the row is there carries the token too.
func TestConformanceSameEditAndStaleToken(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		_, err := target.DB.ExecContext(ctx, `CREATE TABLE stamps (
			id BIGINT PRIMARY KEY,
			code VARCHAR(20) NOT NULL,
			token VARCHAR(20) NOT NULL)`)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE stamps")
		})

		db, err := ant.Open[StampDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)

		t.Cleanup(func() { _ = db.Close() })

		require.NoError(
			t,
			ant.Session(db).Stamps.Insert(ctx, &Stamp{ID: 1, Code: "a", Token: "t1"}),
		)

		session := ant.Session(db)
		mine, err := session.Stamps.Find(ctx, int64(1))
		require.NoError(t, err)

		// Someone else makes the same edit first.
		_, err = db.Stamps.Where(ant.Eq(&Stamps.ID, int64(1))).
			Update(ctx, ant.Set(&Stamps.Code, "b"))
		require.NoError(t, err)

		mine.Code = "b"

		require.NoError(t, session.SaveChanges(ctx), "the same edit twice")

		stale := ant.Session(db)
		copied, err := stale.Stamps.Find(ctx, int64(1))
		require.NoError(t, err)

		// Someone else moves the token on, and leaves the values as they were.
		_, err = db.Stamps.Where(ant.Eq(&Stamps.ID, int64(1))).
			Update(ctx, ant.Set(&Stamps.Token, "t2"))
		require.NoError(t, err)

		require.NoError(t, ant.MarkModified(ctx, stale, copied))

		var conflict *ant.ConcurrencyError
		require.ErrorAs(
			t,
			stale.SaveChanges(ctx),
			&conflict,
			"a stale token over the row's own values",
		)
	})
}

// A version the application copies into a loaded entity, as a PUT handler does
// with the one its client sent, is the version it says it saw, so the save
// checks that one: a stale copy is refused, on update and delete alike, and the
// version moves on from it, never back (#143).
func TestConformanceEditedVersion(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		_, err := target.DB.ExecContext(ctx, `CREATE TABLE ledgers (
			id BIGINT PRIMARY KEY,
			code VARCHAR(20) NOT NULL UNIQUE,
			total INT NOT NULL,
			version BIGINT NOT NULL)`)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE ledgers")
		})

		db, err := ant.Open[LedgerDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		stored := func(id int64) *Ledger {
			row, err := db.Ledgers.NoTracking().Find(ctx, id)
			require.NoError(t, err)

			return row
		}

		// Each row is at version 2, so a client that holds 1 is stale.
		for id := int64(1); id <= 4; id++ {
			row := &Ledger{ID: id, Code: fmt.Sprint("c", id), Total: 1}
			require.NoError(t, db.Ledgers.Insert(ctx, row))

			_, err := db.Ledgers.Where(ant.Eq(&Ledgers.ID, id)).
				Update(ctx, ant.Inc(&Ledgers.Total, 1))
			require.NoError(t, err)
		}

		t.Run("a stale version is refused", func(t *testing.T) {
			s := ant.Session(db, ant.WithTracking(true))
			row, err := s.Ledgers.Find(ctx, int64(1))
			require.NoError(t, err)

			row.Total, row.Version = 9, 1

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrConcurrency)
			require.EqualValues(t, 1, row.Version, "a failed save leaves it as the client sent it")
			require.Equal(t, 2, stored(1).Total)
			require.EqualValues(t, 2, stored(1).Version)
		})

		t.Run("a version edited alone is refused", func(t *testing.T) {
			s := ant.Session(db, ant.WithTracking(true))
			row, err := s.Ledgers.Find(ctx, int64(2))
			require.NoError(t, err)

			row.Version = 1

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrConcurrency)
			require.EqualValues(t, 2, stored(2).Version, "it never moves back")
		})

		t.Run("the current version saves", func(t *testing.T) {
			s := ant.Session(db, ant.WithTracking(true))
			row, err := s.Ledgers.Find(ctx, int64(3))
			require.NoError(t, err)

			row.Total, row.Version = 9, 2

			require.NoError(t, s.SaveChanges(ctx))
			require.EqualValues(t, 3, row.Version)
			require.Equal(t, 9, stored(3).Total)
			require.EqualValues(t, 3, stored(3).Version)
		})

		t.Run("a version ahead of the row is refused", func(t *testing.T) {
			s := ant.Session(db, ant.WithTracking(true))
			row, err := s.Ledgers.Find(ctx, int64(3))
			require.NoError(t, err)

			row.Total, row.Version = 10, 7

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrConcurrency)
			require.EqualValues(t, 3, stored(3).Version)
		})

		t.Run("a delete checks it too", func(t *testing.T) {
			s := ant.Session(db, ant.WithTracking(true))
			row, err := s.Ledgers.Find(ctx, int64(4))
			require.NoError(t, err)

			row.Version = 1
			require.NoError(t, ant.Remove(ctx, s, row))

			require.ErrorIs(t, s.SaveChanges(ctx), ant.ErrConcurrency)
			require.Equal(t, 2, stored(4).Total, "the row is still there")
		})
	})
}

// An upsert that updates moves the version on, as every write does, and a copy
// that carries a version updates only that version, on every database: ON
// DUPLICATE KEY takes no condition, so on MySQL and MariaDB each assignment
// checks it.
func TestConformanceUpsertVersion(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		_, err := target.DB.ExecContext(ctx, `CREATE TABLE ledgers (
			id BIGINT PRIMARY KEY,
			code VARCHAR(20) NOT NULL UNIQUE,
			total INT NOT NULL,
			version BIGINT NOT NULL)`)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE ledgers")
		})

		db, err := ant.Open[LedgerDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		onCode := ant.OnConflict(&Ledgers.Code)

		if !fixture.Has(target, dialect.OnConflict) {
			_, err := db.Ledgers.Upsert(ctx, &Ledger{ID: 1, Code: "a"}, onCode)
			require.ErrorIs(t, err, ant.ErrUnsupported)

			return
		}

		version := func() int64 {
			stored, err := db.Ledgers.NoTracking().Where(ant.Eq(&Ledgers.Code, "a")).First(ctx)
			require.NoError(t, err)

			return stored.Version
		}

		_, err = db.Ledgers.Upsert(ctx, &Ledger{ID: 1, Code: "a", Total: 1}, onCode)
		require.NoError(t, err)
		require.EqualValues(t, 1, version())

		for i, conflict := range []*ant.Conflict{
			onCode,
			onCode.DoUpdate(ant.F(&Ledgers.Total)),
			onCode.Set(ant.Inc(&Ledgers.Total, 1)),
		} {
			fresh := &Ledger{ID: 2, Code: "a", Total: 5}
			_, err = db.Ledgers.Upsert(ctx, fresh, conflict)
			require.NoError(t, err)
			require.EqualValues(t, i+2, version(), "the version moves on, not back to 1")
			require.EqualValues(t, i+2, fresh.Version)
		}

		total := func() int {
			stored, err := db.Ledgers.NoTracking().Where(ant.Eq(&Ledgers.Code, "a")).First(ctx)
			require.NoError(t, err)

			return stored.Total
		}

		// ON DUPLICATE KEY takes no condition, so there each assignment checks
		// the version itself.
		for _, conflict := range []*ant.Conflict{
			onCode,
			onCode.DoUpdate(ant.F(&Ledgers.Total)),
			onCode.Set(ant.Inc(&Ledgers.Total, 1)),
		} {
			stale := &Ledger{
				ID:      1,
				Code:    "a",
				Total:   9,
				Version: 1,
			}
			_, err = db.Ledgers.Upsert(ctx, stale, conflict)
			require.ErrorIs(t, err, ant.ErrConcurrency, "a stale copy is refused")
			require.EqualValues(t, 4, version())
			require.Equal(t, 6, total(), "and writes nothing")
		}

		current := &Ledger{
			ID:      1,
			Code:    "a",
			Total:   7,
			Version: 4,
		}
		_, err = db.Ledgers.Upsert(ctx, current, onCode)
		require.NoError(t, err, "a copy of the stored version saves")
		require.EqualValues(t, 5, version())
		require.EqualValues(t, 5, current.Version)
		require.Equal(t, 7, total())

		n, err := db.Ledgers.InsertMany(ctx,
			[]*Ledger{{ID: 3, Code: "a", Total: 1}, {ID: 4, Code: "b", Total: 1}},
			ant.WithConflict(onCode))
		require.NoError(t, err)
		require.Positive(t, n)

		stored, err := db.Ledgers.NoTracking().OrderBy(&Ledgers.Code).All(ctx)
		require.NoError(t, err)
		require.Equal(t, version(), stored[0].Version)
		require.Greater(t, stored[0].Version, int64(1), "InsertMany moved it on too")
		require.EqualValues(t, 1, stored[1].Version)
	})
}
