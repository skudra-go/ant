package writing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/validate"
)

type tenantKey struct{}

// WholeAccount has a field of each kind that a write of the whole entity treats in
// its own way.
type WholeAccount struct {
	ant.Base
	Name      string
	Age       int
	Hash      string `ant:"writeonly"`
	Region    string `ant:"immutable"`
	Version   int64  `ant:"version"`
	Tenant    int64
	DeletedAt ant.DeletedAt
	Orders    []WholeOrder

	hooks []string
}

var WholeAccounts = ant.Fields[WholeAccount]()

func (WholeAccount) Configure(b *ant.ModelBuilder[WholeAccount]) {
	b.Table("conf_whole_accounts")
	b.Validate(&WholeAccounts.Hash, validate.Required[string]())
	b.Validate(&WholeAccounts.Name, validate.Required[string]())

	b.Filter("tenant", func(ctx context.Context) ant.Cond {
		tenant, _ := ctx.Value(tenantKey{}).(int64)

		return ant.Eq(&WholeAccounts.Tenant, tenant)
	})
}

func (a *WholeAccount) BeforeUpdate(context.Context) error {
	a.hooks = append(a.hooks, "before")

	return nil
}

func (a *WholeAccount) AfterUpdate(context.Context) error {
	a.hooks = append(a.hooks, "after")

	if a.Name == "refused" {
		return errors.New("refused")
	}

	return nil
}

type WholeOrder struct {
	ID             int64
	WholeAccountID int64
	Title          string
	WholeAccount   *WholeAccount
}

func (WholeOrder) Configure(b *ant.ModelBuilder[WholeOrder]) { b.Table("conf_whole_orders") }

// WholeSeat has a key of two columns, and nothing else to write.
type WholeSeat struct {
	Aisle  int64
	Number int64
}

func (WholeSeat) Configure(b *ant.ModelBuilder[WholeSeat]) {
	s := ant.Fields[WholeSeat]()

	b.Table("conf_whole_seats")
	b.CompositeKey(ant.F(&s.Aisle), ant.F(&s.Number))
}

// WholeStep has a key of two columns, and a label.
type WholeStep struct {
	Plan  int64
	Place int64
	Label string
}

func (WholeStep) Configure(b *ant.ModelBuilder[WholeStep]) {
	s := ant.Fields[WholeStep]()

	b.Table("conf_whole_steps")
	b.CompositeKey(ant.F(&s.Plan), ant.F(&s.Place))
}

// WholeSheet is checked by the time it was last written, and by a token of its own.
type WholeSheet struct {
	ID        int64
	Title     string
	State     string    `ant:"token"`
	UpdatedAt time.Time `ant:"token"`
}

func (WholeSheet) Configure(b *ant.ModelBuilder[WholeSheet]) { b.Table("conf_whole_sheets") }

type WholeReading struct {
	Celsius int64
}

func (WholeReading) Configure(b *ant.ModelBuilder[WholeReading]) {
	b.Table("conf_whole_readings")
	b.NoKey()
}

type wholeDB struct {
	ant.Context
	Accounts ant.Table[WholeAccount]
	Orders   ant.Table[WholeOrder]
	Seats    ant.Table[WholeSeat]
	Steps    ant.Table[WholeStep]
	Sheets   ant.Table[WholeSheet]
	Readings ant.Table[WholeReading]
}

// wholeUpdates runs f on every database, with one account of tenant 1.
func wholeUpdates(
	t *testing.T,
	f func(ctx context.Context, t *testing.T, db *wholeDB, ann *WholeAccount, hash func() string),
) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := context.WithValue(t.Context(), tenantKey{}, int64(1))
		target.Connect(t)

		db, err := ant.Wrap[wholeDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		ann := &WholeAccount{
			Name:   "Ann",
			Age:    30,
			Hash:   "secret",
			Region: "eu",
			Tenant: 1,
		}
		require.NoError(t, db.Accounts.Insert(ctx, ann))

		f(ctx, t, db, ann, func() string {
			var hash string

			row := target.DB.QueryRowContext(ctx, "SELECT hash FROM conf_whole_accounts")
			require.NoError(t, row.Scan(&hash))

			return hash
		})
	})
}

// The hash is never read, so a loaded account holds none. Update leaves it, and the
// rule on it, alone, and writes one that is given.
func TestConformanceUpdateKeepsWhatItCannotKnow(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		hash func() string,
	) {
		loaded, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Empty(t, loaded.Hash)

		loaded.Age, loaded.Region = 31, "us"
		require.NoError(t, db.Accounts.Update(ctx, loaded))
		require.Equal(t, []string{"before", "after"}, loaded.hooks)
		require.Equal(t, "secret", hash())

		got, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, 31, got.Age)
		require.Equal(t, "eu", got.Region, "immutable")
		require.WithinDuration(t, ann.CreatedAt, got.CreatedAt, time.Millisecond)

		got.Hash = "changed"
		require.NoError(t, db.Accounts.Update(ctx, got))
		require.Equal(t, "changed", hash())

		got.Name = ""
		require.Error(t, db.Accounts.Update(ctx, got), "the other rules still hold")
	})
}

// SaveChanges leaves the hash of a loaded account alone too, so the rule on it must
// not refuse the save. One that is cleared, or written by MarkModified, is checked.
func TestConformanceSaveSkipsTheRuleOfAnUnreadField(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		hash func() string,
	) {
		s := ant.Session(db)

		loaded, err := s.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)

		loaded.Age = 31

		require.NoError(t, s.SaveChanges(ctx))
		require.Equal(t, "secret", hash())

		loaded.Hash = "changed"

		require.NoError(t, s.SaveChanges(ctx))
		require.Equal(t, "changed", hash())

		loaded.Hash = ""

		require.ErrorContains(t, s.SaveChanges(ctx), "Hash")

		require.NoError(t, ant.MarkModified(ctx, s, loaded))
		require.ErrorContains(t, s.SaveChanges(ctx), "Hash")
		require.Equal(t, "changed", hash())
	})
}

// A version is checked if the entity carries one, and moved on either way.
func TestConformanceUpdateChecksTheVersion(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		_ func() string,
	) {
		stale, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)

		fresh, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)

		require.NoError(t, db.Accounts.Update(ctx, fresh))
		require.EqualValues(t, 2, fresh.Version)
		require.NoError(t, db.Accounts.Update(ctx, fresh), "the entity can be saved again")

		err = db.Accounts.Update(ctx, stale)
		require.ErrorIs(t, err, ant.ErrConcurrency)
		require.NotErrorIs(t, err, ant.ErrNotFound)
		require.EqualValues(t, 1, stale.Version, "a failed update puts the version back")

		blind := &WholeAccount{Base: ant.Base{ID: ann.ID}, Name: "Blind", Tenant: 1}
		require.NoError(t, db.Accounts.Update(ctx, blind))
		require.EqualValues(t, 4, blind.Version, "read from the row")
		require.Equal(t, "eu", blind.Region)
		require.WithinDuration(t, ann.CreatedAt, blind.CreatedAt, time.Millisecond)

		got, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Blind", got.Name)
		require.EqualValues(t, 4, got.Version, "holders of a loaded copy see a conflict")

		got.ID = 999
		require.ErrorIs(t, db.Accounts.Update(ctx, got), ant.ErrNotFound)
	})
}

// Two entities of one row in one call are written in order, the second over the first.
func TestConformanceUpdateOneRowTwice(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		_ func() string,
	) {
		first, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)

		second := *first
		first.Name, second.Name = "First", "Second"

		require.NoError(t, db.Accounts.Update(ctx, first, &second, first))

		got, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Second", got.Name)
		require.EqualValues(t, 3, got.Version)
	})
}

// An entity from a request reaches only the rows the model's queries see. A
// soft-deleted one stays deleted, though the entity holds no DeletedAt.
func TestConformanceUpdateSeesOnlyVisibleRows(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		_ func() string,
	) {
		put := func() *WholeAccount {
			return &WholeAccount{Base: ant.Base{ID: ann.ID}, Name: "Put", Tenant: 1}
		}

		other := context.WithValue(ctx, tenantKey{}, int64(2))
		require.ErrorIs(t, db.Accounts.Update(other, put()), ant.ErrNotFound)

		require.NoError(t, db.Accounts.DeleteByID(ctx, ann.ID))
		require.ErrorIs(t, db.Accounts.Update(ctx, put()), ant.ErrNotFound)

		versioned := put()
		versioned.Version = 1
		require.ErrorIs(t, db.Accounts.Update(ctx, versioned), ant.ErrNotFound)

		_, err := db.Accounts.Find(ctx, ann.ID)
		require.ErrorIs(t, err, ant.ErrNotFound)

		got, err := db.Accounts.WithDeleted().Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Ann", got.Name)
	})
}

// A write that changes nothing finds its row: MySQL counts none for it.
func TestConformanceUpdateWithTheSameValues(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		_ *WholeAccount,
		_ func() string,
	) {
		step := &WholeStep{Plan: 1, Place: 2, Label: "a"}
		require.NoError(t, db.Steps.Insert(ctx, step, &WholeStep{Plan: 1, Place: 3, Label: "b"}))
		require.NoError(t, db.Steps.Update(ctx, step))

		step.Label = ""
		require.NoError(t, db.Steps.Update(ctx, step))

		steps, err := db.Steps.OrderBy(&ant.Fields[WholeStep]().Place).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"", "b"}, []string{steps[0].Label, steps[1].Label})

		require.ErrorIs(t, db.Steps.Update(ctx, &WholeStep{Plan: 9, Place: 2}), ant.ErrNotFound)

		seat := &WholeSeat{Aisle: 1, Number: 2}
		require.ErrorIs(t, db.Seats.Update(ctx, seat), ant.ErrNotFound)
		require.NoError(t, db.Seats.Insert(ctx, seat))
		require.NoError(t, db.Seats.Update(ctx, seat), "there is nothing to write")
	})
}

// A time the row was last written is checked if the entity holds it. A token the
// application writes is not: the entity holds the new one.
func TestConformanceUpdateChecksATimeToken(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		_ *WholeAccount,
		_ func() string,
	) {
		long := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
		sheet := &WholeSheet{Title: "a", State: "draft", UpdatedAt: long}
		require.NoError(t, db.Sheets.Insert(ctx, sheet))

		stale, err := db.Sheets.Find(ctx, sheet.ID)
		require.NoError(t, err)

		fresh, err := db.Sheets.Find(ctx, sheet.ID)
		require.NoError(t, err)

		fresh.State = "done"
		require.NoError(t, db.Sheets.Update(ctx, fresh))
		require.ErrorIs(t, db.Sheets.Update(ctx, stale), ant.ErrConcurrency)
		require.True(t, stale.UpdatedAt.Equal(long), "a failed update puts the time back")

		require.NoError(t, db.Sheets.Update(ctx, &WholeSheet{ID: sheet.ID, Title: "blind"}))
	})
}

// In a session, Update writes the entity's columns and leaves its relations, which
// SaveChanges still saves.
func TestConformanceUpdateInASession(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		_ func() string,
	) {
		require.NoError(t, db.Orders.Insert(ctx, &WholeOrder{WholeAccountID: ann.ID, Title: "one"}))

		s := ant.Session(db)

		tracked, err := s.Accounts.Where().Include(&WholeAccounts.Orders).First(ctx)
		require.NoError(t, err)

		tracked.Age = 40
		tracked.Orders = append(tracked.Orders, WholeOrder{Title: "two"})
		require.NoError(t, s.Accounts.Update(ctx, tracked))

		n, err := db.Orders.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		entry, err := ant.Entry(ctx, s, tracked)
		require.NoError(t, err)
		require.Empty(t, entry.Changed(), "what was written is saved")

		require.NoError(t, s.SaveChanges(ctx))

		n, err = db.Orders.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		tracked.ID = 999
		require.ErrorIs(t, s.Accounts.Update(ctx, tracked), ant.ErrKeyChanged)
		tracked.ID = ann.ID

		// One that was not tracked is, from then on, as after Insert.
		own := ant.Session(db)
		put := &WholeAccount{Base: ant.Base{ID: ann.ID}, Name: "Put", Tenant: 1}
		require.NoError(t, own.Accounts.Update(ctx, put))

		put.Name = "Again"

		require.NoError(t, own.SaveChanges(ctx))

		got, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Again", got.Name)
	})
}

// A failed hook and a rolled back transaction take the write back, in the row and in
// what Update set in the entity.
func TestConformanceUpdateRollsBack(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		_ func() string,
	) {
		loaded, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)

		loaded.Name = "refused"
		require.ErrorContains(t, db.Accounts.Update(ctx, loaded), "refused")
		require.EqualValues(t, 1, loaded.Version)

		loaded.Name = "Kept out"
		undo := errors.New("undo")

		require.ErrorIs(
			t,
			db.Tx(ctx, func(tx *wholeDB) error {
				require.NoError(t, tx.Accounts.Update(ctx, loaded))

				missing := &WholeAccount{Base: ant.Base{ID: 999}, Name: "Nobody"}
				require.ErrorIs(t, tx.Accounts.Update(ctx, missing), ant.ErrNotFound)

				_, err := tx.Accounts.Find(ctx, ann.ID)
				require.NoError(t, err, "the transaction is still usable")

				return undo
			}),
			undo,
		)

		require.EqualValues(t, 1, loaded.Version)

		got, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Equal(t, "Ann", got.Name)
		require.NoError(t, db.Accounts.Update(ctx, loaded))
	})
}

// What Update can't take is refused before anything is written.
func TestConformanceUpdateRefusals(t *testing.T) {
	wholeUpdates(t, func(
		ctx context.Context,
		t *testing.T,
		db *wholeDB,
		ann *WholeAccount,
		_ func() string,
	) {
		require.NoError(t, db.Accounts.Update(ctx))
		require.ErrorIs(t, db.Accounts.Update(ctx, ann, nil), ant.ErrNilEntity)
		require.ErrorIs(t, db.Accounts.Update(ctx, ann, &WholeAccount{}), ant.ErrZeroKey)
		require.ErrorIs(t, db.Readings.Update(ctx, &WholeReading{}), ant.ErrNoKey)

		var closed ant.Table[WholeAccount]
		require.ErrorIs(t, closed.Update(ctx, ann), ant.ErrNotOpen)

		got, err := db.Accounts.Find(ctx, ann.ID)
		require.NoError(t, err)
		require.EqualValues(t, 1, got.Version)
	})
}

// An observer is told of an update, and an entity of a shared table keeps its kind.
func TestConformanceUpdateOfASharedTable(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openAnimals(t, target)

		rex := &ShareDog{Name: "Rex"}
		require.NoError(t, db.Dogs.Insert(ctx, rex))

		var seen []string

		require.NoError(t, ant.Observe(db, ant.Observer[ShareDog]{
			Updated: func(_ context.Context, d *ShareDog) { seen = append(seen, d.Name) },
		}))

		require.NoError(t, db.Dogs.Update(ctx, &ShareDog{ID: rex.ID, Name: "Max"}))
		require.Equal(t, []string{"Max"}, seen)

		dog, err := db.Dogs.Find(ctx, rex.ID)
		require.NoError(t, err)
		require.Equal(t, "dog", dog.Kind)

		err = db.Cats.Update(ctx, &ShareCat{ID: rex.ID, Name: "Tom"})
		require.ErrorIs(t, err, ant.ErrNotFound)
	})
}
