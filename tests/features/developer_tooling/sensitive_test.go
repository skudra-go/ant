package developer_tooling

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Account has a value that must never reach a log.
type Account struct {
	ID       int64
	Name     string
	Password string
	Hint     *string
}

func (Account) Configure(b *ant.ModelBuilder[Account]) {
	b.Column(&Accounts.Password).Sensitive()
	b.Column(&Accounts.Hint).Sensitive()
}

// Accounts is Account's probe.
var Accounts = ant.Fields[Account]()

// AccountDB holds it.
type AccountDB struct {
	ant.Context
	Accounts ant.Table[Account]
}

// LogValues puts values in logs, and Sensitive keeps chosen ones out regardless.
func TestSensitiveFields(t *testing.T) {
	const ddl = `CREATE TABLE accounts (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, password TEXT NOT NULL, hint TEXT NULL)`

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		db := fixture.OpenWith[AccountDB](t, target, ddl, ant.WithLogger(logger, ant.LogValues()))

		account := &Account{Name: "visible-name", Password: "hunter2"}
		require.NoError(t, db.Accounts.Insert(ctx, account))

		require.NoError(
			t,
			db.Accounts.Insert(
				ctx,
				&Account{Name: "other", Password: "hunter3"},
				&Account{Name: "third", Password: "hunter4"},
			),
		)

		_, err := db.Accounts.Where(ant.Eq(&Accounts.ID, account.ID)).
			Update(ctx, ant.Set(&Accounts.Password, "hunter5"))
		require.NoError(t, err)
		found, err := db.Accounts.Where(ant.Eq(&Accounts.Password, "hunter5")).First(ctx)
		require.NoError(t, err, "the real value reached the database")
		require.Equal(t, account.ID, found.ID)

		require.Contains(t, logs.String(), "visible-name", "other values still log")
		require.NotContains(t, logs.String(), "hunter")
		require.Contains(t, logs.String(), "[redacted]")
	})
}

// Slim has fewer fields than its table.
type Slim struct {
	ID   int64
	Name string
}

func (Slim) Configure(b *ant.ModelBuilder[Slim]) { b.Table("users") }

// SlimDB holds it.
type SlimDB struct {
	ant.Context
	Users ant.Table[Slim]
}

// WithStrict refuses a result column with no field, which catches a model that
// has fallen behind its table.
func TestStrictScan(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		seed := fixture.Open[fixture.AppDB](t, target)
		fixture.Seed(t, seed)

		loose := fixture.Open[SlimDB](t, target, ant.WithLooseScan())
		rows, err := ant.Raw[Slim](loose, "SELECT * FROM users").All(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 3)

		strict := fixture.Open[SlimDB](t, target, ant.WithStrict())
		_, err = ant.Raw[Slim](strict, "SELECT * FROM users").All(ctx)
		require.ErrorIs(t, err, ant.ErrUnknownColumn)
	})
}

// A value compared with a sensitive column stays out of logs whichever way the
// comparison is built, as does a sensitive value written in bulk.
func TestSensitiveValuesEverywhere(t *testing.T) {
	const ddl = `CREATE TABLE accounts (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, password TEXT NOT NULL, hint TEXT NULL)`

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		db := fixture.OpenWith[AccountDB](t, target, ddl, ant.WithLogger(logger, ant.LogValues()))

		a := &Account{Name: "a", Password: "secret-a"}
		require.NoError(
			t,
			db.Accounts.InsertOnly(ctx, a, &Account{Name: "b", Password: "secret-b"}),
		)

		shapes := map[string]func(secret string) error{
			"Col Eq": func(s string) error {
				_, err := db.Accounts.Where(ant.Col(&Accounts.Password).Eq(s)).All(ctx)

				return err
			},
			"Lower Eq": func(s string) error {
				_, err := db.Accounts.Where(ant.Lower(&Accounts.Password).Eq(s)).All(ctx)

				return err
			},
			"Func of the column": func(s string) error {
				_, err := db.Accounts.Where(
					ant.Func[string]("COALESCE", ant.Col(&Accounts.Password), s).Eq("x"),
				).All(ctx)

				return err
			},
			"Case on the column": func(s string) error {
				_, err := db.Accounts.Where(
					ant.Case[string]().When(ant.Col(&Accounts.Password).Eq("x"), s).
						Else("y").
						Eq("z"),
				).All(ctx)

				return err
			},
			"In with multiple passwords": func(s string) error {
				_, err := db.Accounts.Where(ant.In(&Accounts.Password, s, s+"2")).All(ctx)

				return err
			},
			"In with nil on a nullable column": func(s string) error {
				_, err := db.Accounts.Where(ant.In(&Accounts.Hint, nil, &s)).All(ctx)

				return err
			},
			"NotIn on a nullable column": func(s string) error {
				_, err := db.Accounts.Where(ant.NotIn(&Accounts.Hint, &s)).All(ctx)

				return err
			},
			"Ne on a nullable column": func(s string) error {
				_, err := db.Accounts.Where(ant.Ne(&Accounts.Hint, &s)).All(ctx)

				return err
			},
			"Not Eq on a nullable column": func(s string) error {
				_, err := db.Accounts.Where(ant.Not(ant.Eq(&Accounts.Hint, &s))).All(ctx)

				return err
			},
			"Col Ne on a nullable column": func(s string) error {
				_, err := db.Accounts.Where(ant.Col(&Accounts.Hint).Ne(&s)).All(ctx)

				return err
			},
			"InTuples": func(s string) error {
				_, err := db.Accounts.Where(ant.InTuples(
					[]ant.FieldRef{ant.F(&Accounts.Name), ant.F(&Accounts.Password)},
					[]any{"a", s},
				)).All(ctx)

				return err
			},
			"After on the column": func(s string) error {
				q := db.Accounts.NoTracking().OrderBy(&Accounts.Password).ThenBy(&Accounts.ID)

				first, err := q.After(ctx, "", 1)
				if err != nil {
					return err
				}

				_, err = q.After(ctx, first.Next, 1)

				return err
			},
			"UpdateMany": func(s string) error {
				_, err := db.Accounts.UpdateMany(
					ctx,
					[]*Account{{ID: a.ID, Password: s}, {ID: -1, Password: s}},
					ant.F(&Accounts.Password),
				)

				return err
			},
			"Values": func(s string) error {
				_, err := ant.Values(db, Account{ID: 99, Name: "v", Password: s}).All(ctx)

				return err
			},
		}

		for name, run := range shapes {
			logs.Reset()

			secret := "leak-" + strings.ReplaceAll(name, " ", "-")

			if name == "After on the column" {
				secret = "secret-a"
			}

			require.NoError(t, run(secret), name)
			require.NotContains(t, logs.String(), secret, name)
		}
	})
}

// Seat's key is a secret, such as a session token, and so is the key a Pass
// refers to it by.
type Seat struct {
	Token     string
	Aisle     string
	Passes    []Pass
	Clubs     []Club
	UpdatedAt time.Time
}

func (Seat) Configure(b *ant.ModelBuilder[Seat]) {
	b.Key(&Seats.Token)
	b.Column(&Seats.Token).Sensitive()
	b.HasMany(&Seats.Passes).ForeignKey(&Passes.SeatToken)
	b.ManyToMany(&Seats.Clubs).Through("seat_clubs").PivotColumns("seat_token", "club_id")
}

type Pass struct {
	ID        int64
	Name      string
	SeatToken string
	Seat      *Seat
}

func (Pass) Configure(b *ant.ModelBuilder[Pass]) {
	b.Column(&Passes.SeatToken).Sensitive()
	b.BelongsTo(&Passes.Seat).ForeignKey(&Passes.SeatToken).Touch()
}

type Club struct {
	ID   int64
	Name string
}

var (
	Seats  = ant.Fields[Seat]()
	Passes = ant.Fields[Pass]()
	Clubs  = ant.Fields[Club]()
)

type SeatDB struct {
	ant.Context
	Seats  ant.Table[Seat]
	Passes ant.Table[Pass]
	Clubs  ant.Table[Club]
}

// A sensitive key stays out of logs wherever ant binds it: in a lookup, a save,
// an include, and the join table of a many-to-many (#638).
func TestSensitiveKeys(t *testing.T) {
	const ddl = `CREATE TABLE seats (token VARCHAR(40) PRIMARY KEY, aisle VARCHAR(40) NOT NULL, updated_at TIMESTAMPTZ NOT NULL);
		CREATE TABLE passes (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, seat_token VARCHAR(40) NOT NULL);
		CREATE TABLE clubs (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE seat_clubs (seat_token VARCHAR(40) NOT NULL, club_id BIGINT NOT NULL, PRIMARY KEY (seat_token, club_id))`

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		db := fixture.OpenWith[SeatDB](t, target, ddl, ant.WithLogger(logger, ant.LogValues()))

		one, two := &Seat{Token: "secret-1", Aisle: "a"}, &Seat{Token: "secret-2", Aisle: "b"}
		require.NoError(t, db.Seats.Insert(ctx, one, two, &Seat{Token: "secret-3", Aisle: "c"}))

		first := &Pass{Name: "visible-name", SeatToken: one.Token}
		require.NoError(t, db.Passes.Insert(ctx, first, &Pass{Name: "other", SeatToken: two.Token}))

		club, other := &Club{Name: "club"}, &Club{Name: "other"}
		require.NoError(t, db.Clubs.Insert(ctx, club, other))

		for _, step := range []struct {
			name string
			run  func() error
		}{
			{"Find", func() error {
				_, err := db.Seats.Find(ctx, one.Token)

				return err
			}},
			{"Find again", func() error {
				_, err := db.Seats.Find(ctx, two.Token)

				return err
			}},
			{"FindKey", func() error {
				_, err := db.Seats.FindKey(ctx, one.Token)

				return err
			}},
			{"Reload", func() error { return db.Seats.Reload(ctx, one) }},
			{"UpdateMany of one", func() error {
				_, err := db.Seats.UpdateMany(ctx, []*Seat{one}, ant.F(&Seats.Aisle))

				return err
			}},
			{"UpdateMany", func() error {
				_, err := db.Seats.UpdateMany(ctx, []*Seat{one, two}, ant.F(&Seats.Aisle))

				return err
			}},
			{"Include one key", func() error {
				seat, err := db.Seats.Where(ant.Eq(&Seats.Aisle, "a")).
					Include(&Seats.Passes).Include(&Seats.Clubs).First(ctx)
				if err == nil {
					require.Len(t, seat.Passes, 1)
				}

				return err
			}},
			{"Include", func() error {
				seats, err := db.Seats.OrderBy(&Seats.Aisle).Include(&Seats.Passes).Include(&Seats.Clubs).All(ctx)
				if err == nil {
					require.Len(t, seats[0].Passes, 1)
					require.Len(t, seats[1].Passes, 1)
				}

				return err
			}},
			{"IncludeOne", func() error {
				passes, err := db.Passes.Query().IncludeOne(&Passes.Seat).All(ctx)
				if err == nil {
					require.NotNil(t, passes[0].Seat)
					require.NotNil(t, passes[1].Seat)
				}

				return err
			}},
			{"Related", func() error {
				_, err := ant.Related(db, one, &Seats.Passes).All(ctx)

				return err
			}},
			{"Link", func() error { return ant.Link(ctx, db, one, &Seats.Clubs, club, other) }},
			{"Unlink", func() error { return ant.Unlink(ctx, db, one, &Seats.Clubs, other) }},
			{"SyncLinks", func() error {
				return ant.SyncLinks(ctx, db, one, &Seats.Clubs, other)
			}},
			{"SaveChanges", func() error {
				session := ant.Session(db)

				seats, err := session.Seats.OrderBy(&Seats.Aisle).All(ctx)
				if err != nil {
					return err
				}

				seats[0].Aisle, seats[1].Aisle = "a2", "b2"

				if err := session.SaveChanges(ctx); err != nil {
					return err
				}

				seats[0].Aisle = "a"

				return session.SaveChanges(ctx)
			}},
			{"SaveChanges that touches", func() error {
				session := ant.Session(db)

				pass, err := session.Passes.Find(ctx, first.ID)
				if err != nil {
					return err
				}

				pass.Name = "renamed"

				return session.SaveChanges(ctx)
			}},
			{"DeleteByID", func() error { return db.Seats.DeleteByID(ctx, "secret-3") }},
		} {
			logs.Reset()
			require.NoError(t, step.run(), step.name)
			require.NotEmpty(t, logs.String(), step.name)
			require.NotContains(t, logs.String(), "secret-", step.name)
			require.Contains(t, logs.String(), "[redacted]", step.name)
		}

		found, err := db.Passes.Find(ctx, first.ID)
		require.NoError(t, err)
		require.Equal(t, "renamed", found.Name)
	})
}
