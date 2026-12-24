package developer_tooling

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// DryRun runs real code in a transaction, shows every statement, and leaves
// nothing behind.
func TestDryRun(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.Open[fixture.AppDB](t, target, ant.WithTracking(true))
		ctx := t.Context()
		statements, err := ant.DryRun(ctx, db, func(tx *fixture.AppDB) error {
			return tx.Users.Insert(ctx, &fixture.User{Name: "Temp", Email: "temp@example.com"})
		})
		require.NoError(t, err)

		// A save inside a transaction goes in a savepoint, so that a failed one
		// leaves the transaction usable.
		// SQL Server has no RELEASE: its savepoint just ends with the transaction.
		if target.Name == "sqlserver" {
			require.Len(t, statements, 2)
			require.Equal(t, "SAVE TRANSACTION ant_sp_1", statements[0].SQL)
		} else {
			require.Len(t, statements, 3)
			require.Equal(t, "SAVEPOINT ant_sp_1", statements[0].SQL)
			require.Equal(t, "RELEASE SAVEPOINT ant_sp_1", statements[2].SQL)
		}

		require.Contains(
			t,
			statements[1].SQL,
			"INSERT INTO "+target.Dialect.Quote("users"),
		)

		count, err := db.Users.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, count)

		t.Run("an error comes back, with the statements so far", func(t *testing.T) {
			wrong := errors.New("wrong")
			statements, err := ant.DryRun(ctx, db, func(tx *fixture.AppDB) error {
				_, err := tx.Users.Count(ctx)
				require.NoError(t, err)

				return wrong
			})
			require.ErrorIs(t, err, wrong)
			require.Len(t, statements, 1)
		})
	})
}

type alerts struct {
	mu  sync.Mutex
	got []ant.Alert
}

func (a *alerts) add(_ context.Context, alert ant.Alert) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.got = append(a.got, alert)
}

func (a *alerts) kinds() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	out := []string{}

	for _, alert := range a.got {
		out = append(out, alert.Kind)
	}

	return out
}

// Repeating one statement in a request looks like N+1, and Diagnostics says so.
func TestDiagnostics(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		found := &alerts{}
		db := fixture.Open[fixture.AppDB](t, target, ant.WithDiagnostics(ant.Diagnostics{
			RepeatLimit: 3,
			Budget:      time.Hour,
			Alert:       found.add,
		}))
		alice, _, _ := fixture.Seed(t, db)

		t.Run("repeats alert once, inside a scope", func(t *testing.T) {
			scope := ant.Watch(ctx)

			for range 6 {
				_, err := db.Users.Where(ant.Eq(&Users.ID, alice.ID)).First(scope)
				require.NoError(t, err)
			}

			require.Equal(t, []string{"repeated"}, found.kinds())
		})

		t.Run("without a scope nothing counts", func(t *testing.T) {
			before := len(found.kinds())

			for range 6 {
				_, err := db.Users.Where(ant.Eq(&Users.ID, alice.ID)).First(ctx)
				require.NoError(t, err)
			}

			require.Len(t, found.kinds(), before)
		})
	})
}

// A budget alerts on total time, which no single slow query shows.
func TestQueryBudget(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		found := &alerts{}
		db := fixture.Open[fixture.AppDB](
			t,
			target,
			ant.WithDiagnostics(ant.Diagnostics{Budget: time.Nanosecond, Alert: found.add}),
		)

		scope := ant.Watch(ctx)

		// A statement can take no time at all on a clock as coarse as Windows'
		// is, so a few more run until some time has passed, and one after that.
		for i := 0; i < 5000 && len(found.kinds()) == 0; i++ {
			_, err := db.Users.Count(scope)
			require.NoError(t, err)
		}

		_, err := db.Users.Count(scope)
		require.NoError(t, err)
		require.Equal(t, []string{"budget"}, found.kinds(), "one alert for a scope")
	})
}

// Joining two to-many relations multiplies rows, which is rarely what was meant.
func TestCartesianWarning(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		found := &alerts{}
		db := fixture.Open[fixture.AppDB](
			t,
			target,
			ant.WithDiagnostics(ant.Diagnostics{Alert: found.add}),
		)
		_, err := db.Users.JoinMany(&Users.Posts).
			JoinMany(&Users.Posts).
			Select(func(*fixture.User, *fixture.Post, *fixture.Post) int { return 0 }).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"cartesian"}, found.kinds())
	})
}

// A query error names the statement on request, and keeps the driver's error.
func TestDetailedErrors(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		t.Run("FailedSQL reads it from any query error", func(t *testing.T) {
			db := fixture.Open[fixture.AppDB](t, target)
			alice, _, _ := fixture.Seed(t, db)
			err := db.Users.Insert(ctx, &fixture.User{Name: "Dup", Email: alice.Email})
			require.True(t, ant.IsUniqueViolation(err), "the driver's error is still there")

			require.Contains(
				t,
				ant.FailedSQL(err),
				"INSERT INTO "+target.Dialect.Quote("users"),
			)

			require.NotContains(t, err.Error(), "INSERT", "not in the message unless asked")
		})

		t.Run("WithDetailedErrors adds it to the message", func(t *testing.T) {
			db := fixture.Open[fixture.AppDB](t, target, ant.WithDetailedErrors())
			_, err := ant.Raw[int](db, "SELECT nothing_here").All(ctx)
			require.ErrorContains(t, err, "[sql: SELECT nothing_here]")
		})

		t.Run("a session can ask for it alone", func(t *testing.T) {
			db := fixture.Open[fixture.AppDB](t, target)
			session := ant.Session(db, ant.WithDetailedErrors())

			_, err := ant.Raw[int](session, "SELECT nothing_here").All(ctx)
			require.ErrorContains(t, err, "[sql: SELECT nothing_here]")

			_, err = ant.Raw[int](db, "SELECT nothing_here").All(ctx)
			require.NotContains(t, err.Error(), "[sql:", "the context it came from is as it was")
		})
	})
}

// Debug shows one query's SQL and values, for a moment at a desk.
func TestDebugQuery(t *testing.T) {
	fixture.Serial(t) // it swaps slog's default logger

	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		var logs bytes.Buffer

		previous := slog.Default()

		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(previous)

		_, err := db.Users.Where(ant.Eq(&Users.Name, "Alice")).Debug().All(t.Context())
		require.NoError(t, err)
		require.Contains(t, logs.String(), "SELECT")
		require.Contains(t, logs.String(), "Alice")
	})
}

// Events watch the unit of work as a whole.
func TestEvents(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		var (
			mu  sync.Mutex
			log []string
		)

		note := func(s string) {
			mu.Lock()
			defer mu.Unlock()

			log = append(log, s)
		}
		db := fixture.Open[fixture.AppDB](
			t,
			target,
			ant.WithTracking(true),
			ant.WithEvents(ant.Events{
				Saving:     func(_ context.Context, c []ant.Change) { note("saving") },
				Saved:      func(_ context.Context, c []ant.Change) { note("saved") },
				SaveFailed: func(context.Context, error) { note("failed") },
				Tracked:    func(model string, _ any) { note("tracked " + model) },
				StateChanged: func(_ string, _ any, from, to ant.State) {
					note(from.String() + " to " + to.String())
				},
			}),
		)
		alice, _, _ := fixture.Seed(t, db)
		require.Contains(t, log, "saving")
		require.Contains(t, log, "saved")
		log = nil

		loaded, err := db.Users.Find(ctx, alice.ID)
		require.NoError(t, err)
		require.Empty(t, log, "the same instance was already tracked")
		require.NoError(t, ant.Remove(ctx, db, loaded))
		require.Equal(t, []string{"Unchanged to Deleted"}, log)
		log = nil

		loaded.Email = ""

		require.NoError(t, db.SaveChanges(ctx))
		require.Equal(t, []string{"saving", "saved"}, log)

		t.Run("a failed save says so", func(t *testing.T) {
			log = nil

			require.NoError(
				t,
				ant.Add(ctx, db, &fixture.User{Name: "A", Email: "same@example.com"}),
			)

			require.NoError(
				t,
				ant.Add(ctx, db, &fixture.User{Name: "B", Email: "same@example.com"}),
			)

			require.Error(t, db.SaveChanges(ctx))
			require.Contains(t, log, "failed")
			require.NoError(t, db.ClearTracked(ctx))
		})
	})
}

// The zero Diagnostics warns about N+1 reads past DefaultRepeatLimit, and a
// negative RepeatLimit turns that off. Writes in a loop are not N+1 and never
// count (#356).
func TestDiagnosticsDefaults(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()

		t.Run("the zero value warns past the default limit", func(t *testing.T) {
			found := &alerts{}
			db := fixture.Open[fixture.AppDB](
				t,
				target,
				ant.WithDiagnostics(ant.Diagnostics{Alert: found.add}),
			)
			alice, _, _ := fixture.Seed(t, db)
			scope := ant.Watch(ctx)

			for range ant.DefaultRepeatLimit {
				_, err := db.Users.Find(scope, alice.ID)
				require.NoError(t, err)
			}

			require.Empty(t, found.kinds(), "at the limit")

			_, err := db.Users.Find(scope, alice.ID)
			require.NoError(t, err)
			require.Equal(t, []string{"repeated"}, found.kinds(), "past it")
			require.Contains(t, found.got[0].Message, "over 10 times")
		})

		t.Run("a negative limit is off", func(t *testing.T) {
			found := &alerts{}
			db := fixture.Open[fixture.AppDB](
				t,
				target,
				ant.WithDiagnostics(ant.Diagnostics{RepeatLimit: -1, Alert: found.add}),
			)
			alice, err := db.Users.First(ctx)
			require.NoError(t, err)

			scope := ant.Watch(ctx)

			for range 3 * ant.DefaultRepeatLimit {
				_, err := db.Users.Find(scope, alice.ID)
				require.NoError(t, err)
			}

			require.Empty(t, found.kinds())
		})

		t.Run("writes in a loop are not N+1", func(t *testing.T) {
			found := &alerts{}
			db := fixture.Open[fixture.AppDB](
				t,
				target,
				ant.WithDiagnostics(ant.Diagnostics{RepeatLimit: 2, Alert: found.add}),
			)

			scope := ant.Watch(ctx)

			for i := range 5 {
				require.NoError(t, db.Users.Insert(scope, &fixture.User{
					Name:  "loop",
					Email: fmt.Sprintf("loop%d@example.com", i),
				}))
			}

			require.Empty(t, found.kinds())
		})
	})
}

// Diagnose makes every statement of a context one scope, without Watch, which
// suits a test: the whole test is the scope.
func TestDiagnose(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[fixture.AppDB](t, target)
		alice, _, _ := fixture.Seed(t, db)

		found := &alerts{}
		watched := ant.Diagnose(db, ant.Diagnostics{RepeatLimit: 2, Alert: found.add})

		for range 3 {
			_, err := watched.Users.Find(ctx, alice.ID)
			require.NoError(t, err)
		}

		require.Equal(t, []string{"repeated"}, found.kinds())

		for range 3 {
			_, err := db.Users.Find(ctx, alice.ID)
			require.NoError(t, err)
		}

		require.Len(t, found.kinds(), 1, "the context it came from does not count")

		_, err := watched.Users.JoinMany(&Users.Posts).
			JoinMany(&Users.Posts).
			Select(func(*fixture.User, *fixture.Post, *fixture.Post) int { return 0 }).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"repeated", "cartesian"}, found.kinds())
	})
}

// A session is a unit of work, such as a request, so each one of a Diagnose
// context is a scope of its own.
func TestDiagnoseSession(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[fixture.AppDB](t, target)
		alice, _, _ := fixture.Seed(t, db)

		found := &alerts{}
		watched := ant.Diagnose(db, ant.Diagnostics{RepeatLimit: 2, Alert: found.add})

		read := func(db *fixture.AppDB, times int) {
			t.Helper()

			for range times {
				_, err := db.Users.Where(ant.Eq(&Users.ID, alice.ID)).First(ctx)
				require.NoError(t, err)
			}
		}

		for range 5 {
			read(ant.Session(watched), 2)
		}

		read(watched, 2)
		require.Empty(t, found.kinds(), "no scope passed its limit")

		// A loop within one session is still N+1, in a transaction of it too.
		session := ant.Session(watched)
		read(session, 2)

		err := session.Tx(ctx, func(tx *fixture.AppDB) error {
			read(tx, 1)

			return nil
		})
		require.NoError(t, err)
		require.Equal(t, []string{"repeated"}, found.kinds())

		// The sessions took nothing from the context they came from.
		read(watched, 1)
		require.Equal(t, []string{"repeated", "repeated"}, found.kinds())
	})
}

// Cabinet's Label is filled by the database, which a write reads back.
type Cabinet struct {
	ID    int64
	Name  string
	Label string `ant:"default='new'"`
	Books []Book
}

type Book struct {
	ID        int64
	CabinetID int64
	Title     string
}

// Labelled counts its loads, and runs a read of its own in each.
type Labelled struct {
	ID   int64
	Name string
}

func (Labelled) Configure(b *ant.ModelBuilder[Labelled]) { b.Table("cabinets") }

// labelledReader is what the hook of Labelled reads with, taken from its context.
type labelledReader struct{}

func (l *Labelled) AfterLoad(ctx context.Context) error {
	read, ok := ctx.Value(labelledReader{}).(func(context.Context) error)
	if !ok {
		return nil
	}

	return read(ctx)
}

var Cabinets = ant.Fields[Cabinet]()

type CabinetDB struct {
	ant.Context
	Cabinets ant.Table[Cabinet]
	Books    ant.Table[Book]
	Labelled ant.Table[Labelled]
}

// The statements ant repeats itself are not N+1: the groups of one walk with what
// they include, and the reads that follow a write. Those the application repeats
// are, in the callback of a walk or a hook as anywhere (#639).
func TestDiagnosticsOfAntsOwnReads(t *testing.T) {
	const (
		ddl = `CREATE TABLE cabinets (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, label VARCHAR(10) NOT NULL DEFAULT 'new');
			CREATE TABLE books (id BIGSERIAL PRIMARY KEY, cabinet_id BIGINT NOT NULL, title TEXT NOT NULL)`
		limit = 3
	)

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.OpenWith[CabinetDB](t, target, ddl)

		for range 5 * limit {
			cabinet := &Cabinet{Name: "a", Books: []Book{{Title: "one"}}}
			require.NoError(t, db.Cabinets.Insert(ctx, cabinet))
		}

		for name, c := range map[string]struct {
			run  func(db *CabinetDB) error
			want []string
		}{
			"Chunk": {
				run: func(db *CabinetDB) error {
					return db.Cabinets.OrderBy(&Cabinets.ID).Include(&Cabinets.Books).
						Chunk(ctx, 1, func([]*Cabinet) error { return nil })
				},
			},
			"ChunkByKey": {
				run: func(db *CabinetDB) error {
					return db.Cabinets.Query().Include(&Cabinets.Books).
						ChunkByKey(ctx, 1, func([]*Cabinet) error { return nil })
				},
			},
			"Insert": {
				run: func(db *CabinetDB) error {
					for range 2 * limit {
						if err := db.Cabinets.Insert(ctx, &Cabinet{Name: "b"}); err != nil {
							return err
						}
					}

					return nil
				},
			},
			"SaveChanges": {
				run: func(db *CabinetDB) error {
					session := ant.Session(db)

					for range 2 * limit {
						if err := ant.Add(ctx, session, &Cabinet{Name: "c"}); err != nil {
							return err
						}
					}

					return session.SaveChanges(ctx)
				},
			},
			"a read in the callback of a walk": {
				run: func(db *CabinetDB) error {
					return db.Cabinets.Query().ChunkByKey(ctx, 1, func(cabinets []*Cabinet) error {
						_, err := db.Books.Where(ant.Eq(&Books.CabinetID, cabinets[0].ID)).All(ctx)

						return err
					})
				},
				want: []string{"repeated"},
			},
			"a walk in a loop": {
				run: func(db *CabinetDB) error {
					for range limit + 1 {
						err := db.Cabinets.Query().ChunkByKey(ctx, 100, func([]*Cabinet) error {
							return nil
						})
						if err != nil {
							return err
						}
					}

					return nil
				},
				want: []string{"repeated"},
			},
			"a read in a hook of a walk": {
				run: func(db *CabinetDB) error {
					ctx := context.WithValue(ctx, labelledReader{}, func(ctx context.Context) error {
						_, err := db.Books.Query().Count(ctx)

						return err
					})

					return db.Labelled.Query().ChunkByKey(ctx, 1, func([]*Labelled) error {
						return nil
					})
				},
				want: []string{"repeated"},
			},
		} {
			t.Run(name, func(t *testing.T) {
				found := &alerts{}
				watched := ant.Diagnose(db, ant.Diagnostics{RepeatLimit: limit, Alert: found.add})

				require.NoError(t, c.run(watched))
				require.ElementsMatch(t, c.want, found.kinds(), "%+v", found.got)
			})
		}
	})
}

var Books = ant.Fields[Book]()
