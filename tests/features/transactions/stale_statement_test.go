package transactions

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Crate is a row of a table that a migration changes while the app runs.
type Crate struct {
	ID    int64
	Qty   int64
	State string
	Note  string
}

type CratesDB struct {
	ant.Context
	Crates ant.Table[Crate]
}

var Crates = ant.Fields[Crate]()

const cratesDDL = `CREATE TYPE crate_state AS ENUM ('open', 'packed', 'lost');
	CREATE TABLE crates (
		id BIGSERIAL PRIMARY KEY,
		qty INT NOT NULL,
		state crate_state NOT NULL,
		note TEXT NOT NULL
	)`

// What migrate diff writes for a field that becomes an int64, and for an enum that
// loses a value.
const (
	widenQty = `ALTER TABLE crates ALTER COLUMN qty TYPE bigint`

	loseState = `ALTER TYPE crate_state RENAME TO crate_state_old;
		CREATE TYPE crate_state AS ENUM ('open', 'packed');
		ALTER TABLE crates ALTER COLUMN state TYPE crate_state USING state::text::crate_state;
		DROP TYPE crate_state_old`
)

// pgx keeps the statements each connection prepared. After a migration that
// changes a column's type, PostgreSQL refuses each of them once, and a running app
// saw an error for every statement on every open connection (#693).
func TestAColumnChangesTypeWhileTheAppRuns(t *testing.T) {
	const reason = "only pgx keeps prepared statements"

	statements := []struct {
		name string
		run  func(ctx context.Context, db *CratesDB) error
	}{
		{"a read of the column", func(ctx context.Context, db *CratesDB) error {
			_, err := db.Crates.Where(ant.Gt(&Crates.ID, 0)).Limit(3).All(ctx)

			return err
		}},
		{"a read row by row", func(ctx context.Context, db *CratesDB) error {
			for _, err := range db.Crates.Where(ant.Gte(&Crates.ID, 0)).Limit(4).Each(ctx) {
				if err != nil {
					return err
				}
			}

			return nil
		}},
		{"a condition on the column", func(ctx context.Context, db *CratesDB) error {
			_, err := db.Crates.Where(ant.Eq(&Crates.State, "open")).Limit(5).All(ctx)

			return err
		}},
		{"an insert", func(ctx context.Context, db *CratesDB) error {
			return db.Crates.Insert(ctx, &Crate{Qty: 1, State: "open"})
		}},
		// It finds no row, since updates of the same rows at once can deadlock.
		{"an update", func(ctx context.Context, db *CratesDB) error {
			_, err := db.Crates.Where(ant.Eq(&Crates.State, "packed")).
				Update(ctx, ant.Set(&Crates.Note, "seen"))

			return err
		}},
	}

	for _, migration := range []struct{ name, sql string }{
		{"a wider number", widenQty},
		{"an enum made again", loseState},
	} {
		t.Run(migration.name, func(t *testing.T) {
			fixture.Postgres(t, reason, func(t *testing.T, target testdb.Target) {
				const conns = 6

				ctx := t.Context()

				var sent atomic.Int64

				db := fixture.OpenWith[CratesDB](
					t,
					target,
					cratesDDL,
					ant.WithInterceptor(counting{&sent}),
				)
				db.DB().SetMaxOpenConns(conns)
				db.DB().SetMaxIdleConns(conns)

				// Every connection prepares every statement.
				onEach(t, db, conns, func(on *CratesDB) {
					for _, s := range statements {
						require.NoError(t, s.run(ctx, on), s.name)
					}
				})

				before, err := db.Crates.Count(ctx)
				require.NoError(t, err)

				_, err = target.DB.ExecContext(ctx, migration.sql)
				require.NoError(t, err)

				sent.Store(0)

				var wait sync.WaitGroup

				errs := make(chan error, 4*conns*len(statements))

				for range 4 * conns {
					for _, s := range statements {
						wait.Go(func() { errs <- s.run(ctx, db) })
					}
				}

				wait.Wait()
				close(errs)

				for err := range errs {
					require.NoError(t, err)
				}

				require.EqualValues(
					t,
					4*conns*len(statements),
					sent.Load(),
					"interceptors see one statement each",
				)

				after, err := db.Crates.Count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, before+4*conns, after, "each insert ran once")
			})
		})
	}

	// A failure ends a transaction, so there the work runs again as a whole, if the
	// caller said that it may.
	t.Run("in a transaction", func(t *testing.T) {
		fixture.Postgres(t, reason, func(t *testing.T, target testdb.Target) {
			ctx := t.Context()
			db := fixture.OpenWith[CratesDB](t, target, cratesDDL)
			db.DB().SetMaxOpenConns(1)

			work := func(options ...ant.TxOption) (int, error) {
				runs := 0

				err := db.Tx(
					ctx,
					func(tx *CratesDB) error {
						runs++

						if err := tx.Crates.Insert(ctx, &Crate{Qty: 1, State: "open"}); err != nil {
							return err
						}

						_, err := tx.Crates.Where(ant.Gt(&Crates.ID, 0)).All(ctx)

						return err
					},
					options...,
				)

				return runs, err
			}

			migrate := func(to string) {
				_, err := work()
				require.NoError(t, err)

				_, err = target.DB.ExecContext(ctx, `ALTER TABLE crates ALTER COLUMN qty TYPE `+to)
				require.NoError(t, err)
			}

			migrate("bigint")

			runs, err := work()
			require.Error(t, err)
			require.Equal(t, 1, runs)
			require.Equal(t, "0A000", ant.SQLState(err))
			require.True(t, ant.IsRetryable(err))
			require.Equal(t, ant.KindRetry, ant.KindOf(err))

			migrate("numeric")

			runs, err = work(ant.Attempts(2))
			require.NoError(t, err)
			require.Equal(t, 2, runs)

			n, err := db.Crates.Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 3, n, "the failed runs left nothing")
		})
	})

	t.Run("in SaveChanges", func(t *testing.T) {
		fixture.Postgres(t, reason, func(t *testing.T, target testdb.Target) {
			ctx := t.Context()

			db := fixture.OpenWith[CratesDB](
				t,
				target,
				cratesDDL,
				ant.WithRetry(ant.Retry{Attempts: 2}),
			)
			db.DB().SetMaxOpenConns(1)

			save := func() error {
				session := ant.Session(db)

				for range 2 {
					if err := ant.Add(ctx, session, &Crate{Qty: 1, State: "open"}); err != nil {
						return err
					}
				}

				return session.SaveChanges(ctx)
			}

			require.NoError(t, save())

			_, err := target.DB.ExecContext(ctx, loseState)
			require.NoError(t, err)
			require.NoError(t, save())

			n, err := db.Crates.Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 4, n)
		})
	})
}

// counting is an interceptor that counts the statements it sees.
type counting struct {
	sent *atomic.Int64
}

func (c counting) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	c.sent.Add(1)

	return ctx, nil
}

func (counting) After(context.Context, *ant.Statement, ant.Outcome) {}

// onEach runs f on n connections of db's pool, all open at once.
func onEach(t *testing.T, db *CratesDB, n int, f func(on *CratesDB)) {
	t.Helper()

	held := make([]*sql.Conn, n)

	for i := range held {
		conn, err := db.DB().Conn(t.Context())
		require.NoError(t, err)

		held[i] = conn
	}

	for _, conn := range held {
		on, err := ant.UseConn(db, conn)
		require.NoError(t, err)
		f(on)
	}

	for _, conn := range held {
		require.NoError(t, conn.Close())
	}
}
