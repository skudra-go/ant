package lifecycle

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
	"github.com/skudra-go/ant/validate"
)

var errMinor = errors.New("minors need a guardian")

// Patron has rules on single fields, one rule across fields, and a hook beside
// them. Its fields cover the shapes a value reaches a rule in: plain, pointer,
// sensitive, with a default, and of a declared width.
type Patron struct {
	ID       int64
	Code     string `ant:"unique"`
	Age      int
	Nick     *string
	Secret   string
	Level    string `ant:"default='basic'"`
	Visits   int
	Guardian bool
	Stamped  string
}

func (Patron) Configure(b *ant.ModelBuilder[Patron]) {
	// SQL Server and MySQL index and default text only of a length.
	b.Column(&Patrons.Code).Length(40)
	b.Column(&Patrons.Level).Length(40)
	b.Column(&Patrons.Secret).Sensitive()
	b.Column(&Patrons.Visits).Type("smallint")

	b.Validate(&Patrons.Age, validate.Range(0, 150))

	b.Validate(&Patrons.Nick, func(nick *string) error {
		if nick != nil && *nick == "" {
			return errors.New("must not be empty")
		}

		return nil
	})

	b.Validate(&Patrons.Secret, validate.MaxLength(8))
	b.Validate(&Patrons.Level, validate.OneOf("basic", "gold"))
}

// Validate is the rule across fields.
func (p *Patron) Validate(ctx context.Context) error {
	if p.Age < 18 && !p.Guardian {
		return errMinor
	}

	return ctx.Err()
}

// BeforeInsert marks the rows whose hooks ran.
func (p *Patron) BeforeInsert(context.Context) error {
	p.Stamped = "hooked"

	return nil
}

// Patrons is Patron's probe.
var Patrons = ant.Fields[Patron]()

// PatronDB holds it.
type PatronDB struct {
	ant.Context
	Patrons ant.Table[Patron]
}

// sentCounter counts the statements that reach the database.
type sentCounter struct{ n int }

func (c *sentCounter) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	c.n++

	return ctx, nil
}

func (c *sentCounter) After(context.Context, *ant.Statement, ant.Outcome) {}

// invalidFields returns the fields err reports, in order.
func invalidFields(err error) []string {
	var out []string

	switch e := err.(type) {
	case *ant.ValidationError:
		return []string{e.Field}
	case interface{ Unwrap() []error }:
		for _, inner := range e.Unwrap() {
			out = append(out, invalidFields(inner)...)
		}
	case interface{ Unwrap() error }:
		return invalidFields(e.Unwrap())
	}

	return out
}

// Update, UpdateMany and InsertMany stored values that the rules refuse, where
// Insert, Upsert and SaveChanges would not (#550).
func TestConformanceBulkWritesValidate(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		sent := new(sentCounter)
		db, err := ant.Open[PatronDB](ctx, target.Dialect, target.DSN, ant.WithInterceptor(sent))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		ada := &Patron{Code: "ada", Age: 30}
		require.NoError(t, db.Patrons.Insert(ctx, ada))

		byID := db.Patrons.NoTracking().Where(ant.Eq(&Patrons.ID, ada.ID))
		empty, long := "", "much too long"

		// refused runs write, which must fail on fields and send nothing.
		refused := func(t *testing.T, fields []string, write func() error) {
			t.Helper()

			before := sent.n
			err := write()
			require.Error(t, err)
			require.Equal(t, fields, invalidFields(err), "%v", err)
			require.Equal(t, ant.KindInvalid, ant.KindOf(err))
			require.Equal(t, before, sent.n, "a refused write sends nothing")
		}

		t.Run("Update", func(t *testing.T) {
			refused(t, []string{"Age", "Nick", "Secret"}, func() error {
				_, err := byID.Update(
					ctx,
					ant.Set(&Patrons.Age, 999),
					ant.Set(&Patrons.Nick, &empty),
					ant.Set(&Patrons.Secret, long),
				)

				return err
			})

			refused(t, []string{"Level"}, func() error {
				_, err := byID.UpdateReturning(ctx, ant.Set(&Patrons.Level, "lead"))

				return err
			})

			refused(t, []string{"Age"}, func() error {
				_, _, err := byID.UpdateSQL(ctx, ant.Set(&Patrons.Age, -1))

				return err
			})

			n, err := byID.Update(
				ctx,
				ant.Set(&Patrons.Age, 31),
				ant.Set(&Patrons.Nick, nil),
				ant.Set(&Patrons.Secret, "short"),
			)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			// What the database works out is not known before it runs.
			_, err = byID.Update(ctx, ant.Inc(&Patrons.Age, 1))
			require.NoError(t, err)

			_, err = byID.Update(ant.WithoutValidation(ctx), ant.Set(&Patrons.Age, 999))
			require.NoError(t, err)

			got, err := byID.First(ctx)
			require.NoError(t, err)
			require.Equal(t, 999, got.Age)
		})

		t.Run("UpdateMany", func(t *testing.T) {
			bad := &Patron{
				ID:       ada.ID,
				Age:      -5,
				Level:    "not checked",
				Guardian: true,
			}

			refused(t, []string{"Age"}, func() error {
				_, err := db.Patrons.UpdateMany(ctx, []*Patron{bad}, ant.F(&Patrons.Age))

				return err
			})

			wide := &Patron{ID: ada.ID, Age: 30, Visits: 1 << 20}

			refused(t, []string{"Visits"}, func() error {
				_, err := db.Patrons.UpdateMany(ctx, []*Patron{wide}, ant.F(&Patrons.Visits))

				return err
			})

			// The rule across fields runs once the columns' own have passed, and the
			// first good entity is not written without the second.
			good, minor := &Patron{ID: ada.ID, Age: 44}, &Patron{ID: ada.ID, Age: 10}
			before := sent.n
			_, err := db.Patrons.UpdateMany(ctx, []*Patron{good, minor}, ant.F(&Patrons.Age))
			require.ErrorIs(t, err, errMinor)
			require.ErrorContains(t, err, "entity 2 of 2")
			require.Equal(t, before, sent.n)

			n, err := db.Patrons.UpdateMany(
				ant.WithoutValidation(ctx),
				[]*Patron{minor},
				ant.F(&Patrons.Age),
			)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			n, err = db.Patrons.UpdateMany(ctx, []*Patron{good}, ant.F(&Patrons.Age))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("InsertMany", func(t *testing.T) {
			rows := []*Patron{{Code: "bob", Age: 40}, {Code: "eve", Age: 200, Nick: &empty}}

			refused(t, []string{"Age", "Nick"}, func() error {
				_, err := db.Patrons.InsertMany(ctx, rows)

				return err
			})

			require.Zero(t, rows[0].ID, "a refused row is left as it was")

			_, err := db.Patrons.InsertMany(ctx, []*Patron{{Code: "kid", Age: 5}})
			require.ErrorIs(t, err, errMinor)

			// A zero left to the column's default is the database's to fill, and
			// other hooks still do not run.
			n, err := db.Patrons.InsertMany(ctx, rows[:1])
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
			require.Equal(t, "basic", rows[0].Level)
			require.Empty(t, rows[0].Stamped)

			n, err = db.Patrons.InsertMany(ant.WithoutValidation(ctx), rows[1:])
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("a value given to a conflict", func(t *testing.T) {
			conflict := ant.OnConflict(&Patrons.Code).Set(ant.Set(&Patrons.Age, 999))

			refused(t, []string{"Age"}, func() error {
				_, err := db.Patrons.Upsert(ctx, &Patron{Code: "ada", Age: 30}, conflict)

				return err
			})

			refused(t, []string{"Age"}, func() error {
				_, err := db.Patrons.InsertMany(
					ctx,
					[]*Patron{{Code: "ada", Age: 30, Level: "gold"}},
					ant.WithConflict(conflict),
				)

				return err
			})

			if target.Name == "sqlserver" {
				return // InsertFrom takes no conflict there
			}

			refused(t, []string{"Age"}, func() error {
				_, err := db.Patrons.InsertFrom(
					ctx,
					ant.Project[Patron](byID, ant.Into(&Patrons.Code, &Patrons.Code)),
					ant.WithConflict(conflict),
				)

				return err
			})
		})

		t.Run("a value given to a merge", func(t *testing.T) {
			if !fixture.Has(target, dialect.Merge) {
				return
			}

			refused(t, []string{"Level"}, func() error {
				_, err := ant.Merge(
					&db.Patrons,
					ant.Values(db, fixture.Wanted{Name: "ada"}),
					ant.EqCol(&Patrons.Code, &fixture.Wanteds.Name),
				).WhenMatched(ant.Set(&Patrons.Level, "lead")).Exec(ctx)

				return err
			})
		})

		t.Run("WithoutValidation keeps the hooks", func(t *testing.T) {
			zed := &Patron{Code: "zed", Age: 999}
			require.NoError(t, db.Patrons.Insert(ant.WithoutValidation(ctx), zed))
			require.Equal(t, "hooked", zed.Stamped)

			s := ant.Session(db)
			held, err := s.Patrons.Find(ctx, zed.ID)
			require.NoError(t, err)

			held.Secret = strings.Repeat("x", 20)

			require.Error(t, s.SaveChanges(ctx))
			require.NoError(t, s.SaveChanges(ant.WithoutValidation(ctx)))
		})
	})
}

// Registered has a Validate method that reads through the root context, as a
// check against other rows does.
type Registered struct {
	ID   int64
	Name string

	Root *RegisteredDB `ant:"-"`
}

// Validate refuses a name no row has.
func (r *Registered) Validate(ctx context.Context) error {
	found, err := r.Root.Registered.Where(ant.Eq(&Registereds.Name, "seed")).Exists(ctx)
	if err == nil && !found {
		return errors.New("no seed row")
	}

	return err
}

// Registereds is Registered's probe.
var Registereds = ant.Fields[Registered]()

// RegisteredDB holds it.
type RegisteredDB struct {
	ant.Context
	Registered ant.Table[Registered]
}

// In a transaction, the ctx of a Validate method that a bulk write runs is bound
// to it, so what it reads through another context sees the transaction's rows,
// as from Insert (#144, #550).
func TestConformanceBulkValidateReadsItsTransaction(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[RegisteredDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(t, db.Tx(ctx, func(tx *RegisteredDB) error {
			seed := &Registered{Name: "seed", Root: db}
			if err := tx.Registered.Insert(ant.WithoutValidation(ctx), seed); err != nil {
				return err
			}

			// A plain ctx, with the transaction known only by tx.
			if _, err := tx.Registered.InsertMany(
				ctx,
				[]*Registered{{Name: "next", Root: db}},
			); err != nil {
				return err
			}

			_, err := tx.Registered.UpdateMany(
				ctx,
				[]*Registered{seed},
				ant.F(&Registereds.Name),
			)

			return err
		}))
	})
}
