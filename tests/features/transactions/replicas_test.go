package transactions

import (
	"context"
	"database/sql"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/postgres/pgxext"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// counter counts statements by where they ran.
type counter struct {
	mu                sync.Mutex
	primary, replicas int
}

func (c *counter) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if s.Replica {
		c.replicas++
	} else {
		c.primary++
	}

	return ctx, nil
}

func (c *counter) After(context.Context, *ant.Statement, ant.Outcome) {}

func (c *counter) take() (primary, replicas int) {
	c.mu.Lock()
	defer c.mu.Unlock()

	primary, replicas = c.primary, c.replicas
	c.primary, c.replicas = 0, 0

	return primary, replicas
}

// A session can add replicas, and its interceptors see the reads it sends there.
func TestSessionReplicas(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		replica, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { replica.Close() })

		db := fixture.Open[AppDB](t, target)
		fixture.Seed(t, db)

		seen := &counter{}
		session := ant.Session(db, ant.WithReplicas(replica), ant.WithInterceptor(seen))

		_, err = session.Users.All(ctx)
		require.NoError(t, err)

		primary, replicas := seen.take()
		require.Zero(t, primary)
		require.Equal(t, 1, replicas)

		_, err = db.Users.All(ctx)
		require.NoError(t, err)

		primary, replicas = seen.take()
		require.Zero(t, primary+replicas, "the context it came from has none")
	})
}

// Reads go to replicas, and anything that must see the latest data does not.
func TestReplicas(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		replica, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		require.NoError(t, err)

		seen := &counter{}
		db := fixture.Open[AppDB](t, target, ant.WithReplicas(replica), ant.WithInterceptor(seen))
		fixture.Seed(t, db)
		seen.take()

		t.Run("a read uses a replica", func(t *testing.T) {
			_, err := db.Users.All(ctx)
			require.NoError(t, err)

			primary, replicas := seen.take()
			require.Zero(t, primary)
			require.Equal(t, 1, replicas)
		})

		t.Run("writes use the primary", func(t *testing.T) {
			require.NoError(t, db.Users.Insert(ctx, user("write")))

			_, err := db.Users.Where(ant.Eq(&Users.Name, "write")).
				Update(ctx, ant.Set(&Users.Age, 1))
			require.NoError(t, err)

			_, replicas := seen.take()
			require.Zero(t, replicas)
		})

		t.Run("a lock uses the primary", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.RowLocks)

			_, err := db.Users.Where().ForUpdate().All(ctx)
			require.NoError(t, err)

			_, replicas := seen.take()
			require.Zero(t, replicas)
		})

		t.Run("a transaction uses the primary", func(t *testing.T) {
			require.NoError(t, db.Tx(ctx, func(tx *AppDB) error {
				_, err := tx.Users.All(ctx)

				return err
			}))

			_, replicas := seen.take()
			require.Zero(t, replicas)
		})

		t.Run("OnPrimary asks for it", func(t *testing.T) {
			_, err := db.Users.All(ant.OnPrimary(ctx))
			require.NoError(t, err)

			_, replicas := seen.take()
			require.Zero(t, replicas)
		})
	})
}

// With WithStickyWrites, a context reads its own writes.
func TestStickyWrites(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		replica, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		require.NoError(t, err)

		seen := &counter{}
		db := fixture.Open[AppDB](
			t,
			target,
			ant.WithReplicas(replica),
			ant.WithInterceptor(seen),
			ant.WithStickyWrites(time.Hour),
		)

		seen.take()

		t.Run("before any write, reads use the replica", func(t *testing.T) {
			_, err := db.Users.All(ctx)
			require.NoError(t, err)

			_, replicas := seen.take()
			require.Equal(t, 1, replicas)
		})

		t.Run("after a write, they use the primary", func(t *testing.T) {
			require.NoError(t, db.Users.Insert(ctx, user("sticky")))
			seen.take()

			_, err := db.Users.All(ctx)
			require.NoError(t, err)

			_, replicas := seen.take()
			require.Zero(t, replicas)
		})

		t.Run("another session has not written", func(t *testing.T) {
			_, err := ant.Session(db).Users.All(ctx)
			require.NoError(t, err)

			_, replicas := seen.take()
			require.Equal(t, 1, replicas)
		})
	})
}

// delayedWrite makes the last statement outlast the sticky window.
type delayedWrite struct {
	counter
	delay time.Duration
	last  time.Time // when the last statement's delay was over
}

func (d *delayedWrite) After(_ context.Context, stmt *ant.Statement, _ ant.Outcome) {
	if !stmt.Replica {
		time.Sleep(d.delay)
		d.last = time.Now()
	}
}

func TestStickyWritesCoverRawAndCommits(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		replica, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { replica.Close() })

		const window = 200 * time.Millisecond

		seen := &counter{}
		db := fixture.Open[AppDB](
			t,
			target,
			ant.WithReplicas(replica),
			ant.WithInterceptor(seen),
			ant.WithStickyWrites(window),
		)

		replicaReads := func(t *testing.T, session *AppDB) int {
			t.Helper()
			seen.take()

			_, err := session.Users.All(ctx)
			require.NoError(t, err)

			_, replicas := seen.take()

			return replicas
		}

		// sticks requires a read right after write to go to the primary. write
		// returns its session and a time before the window it opened. A read that
		// a busy machine finished only after the window says nothing, so that is
		// tried again.
		sticks := func(t *testing.T, write func(attempt string) (*AppDB, time.Time)) *AppDB {
			t.Helper()

			for i := range 20 {
				session, before := write(strconv.Itoa(i))

				if replicaReads(t, session) == 0 {
					return session
				}

				require.Greater(t, time.Since(before), window, "a replica was read in the window")
			}

			t.Fatal("no read finished inside the window")

			return nil
		}

		t.Run("raw statements with and without rows", func(t *testing.T) {
			sticks(t, func(string) (*AppDB, time.Time) {
				session, before := ant.Session(db), time.Now()
				_, err := ant.Raw[int](session, "SELECT 1").All(ctx)
				require.NoError(t, err)

				return session, before
			})

			sticks(t, func(string) (*AppDB, time.Time) {
				session, before := ant.Session(db), time.Now()
				_, err := ant.Raw[int](session, "UPDATE users SET age = 5").Exec(ctx)
				require.NoError(t, err)

				return session, before
			})
		})

		t.Run("COPY and a batch of pgx", func(t *testing.T) {
			if target.Name != "postgres" {
				t.Skip("pgxext is for PostgreSQL")
			}

			sticks(t, func(attempt string) (*AppDB, time.Time) {
				session, before := ant.Session(db), time.Now()
				_, err := pgxext.Copy(ctx, session, []*User{user("copied" + attempt)})
				require.NoError(t, err)

				return session, before
			})

			sticks(t, func(string) (*AppDB, time.Time) {
				session, before := ant.Session(db), time.Now()
				batch := (&pgxext.Batch{}).Exec("UPDATE users SET age = $1", 7)
				_, err := batch.Send(ctx, session)
				require.NoError(t, err)

				return session, before
			})
		})

		t.Run("raw update returning rows", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.ReturningUpdate)
			require.NoError(t, db.Users.Insert(ctx, user("raw")))

			query := "UPDATE users SET age = 6 RETURNING age"

			if target.Name == "sqlserver" {
				query = "UPDATE users SET age = 6 OUTPUT INSERTED.age"
			}

			sticks(t, func(string) (*AppDB, time.Time) {
				session, before := ant.Session(db), time.Now()
				ages, err := ant.Raw[int](session, query).All(ctx)
				require.NoError(t, err)
				require.Contains(t, ages, 6)

				return session, before
			})
		})

		t.Run("commit starts a fresh window", func(t *testing.T) {
			session := sticks(t, func(attempt string) (*AppDB, time.Time) {
				var before time.Time

				session := ant.Session(db)
				require.NoError(t, session.Tx(ctx, func(tx *AppDB) error {
					if err := tx.Users.Insert(ctx, user("ann"+attempt)); err != nil {
						return err
					}

					time.Sleep(2 * window)

					before = time.Now()

					return nil
				}))

				return session, before
			})

			time.Sleep(2 * window)
			require.Equal(t, 1, replicaReads(t, session))
		})

		t.Run("truncate", func(t *testing.T) {
			sticks(t, func(string) (*AppDB, time.Time) {
				session, before := ant.Session(db), time.Now()
				require.NoError(t, session.Posts.Truncate(ctx))

				return session, before
			})
		})

		t.Run("automatic commit after a slow save", func(t *testing.T) {
			sticks(t, func(attempt string) (*AppDB, time.Time) {
				slow := &delayedWrite{delay: 2 * window}
				session := ant.Session(db, ant.WithInterceptor(slow))
				require.NoError(t, ant.Add(ctx, session, user("carl"+attempt)))
				require.NoError(t, ant.Add(ctx, session, user("dina"+attempt)))
				require.NoError(t, session.SaveChanges(ctx))

				return session, slow.last
			})
		})

		t.Run("manual commit", func(t *testing.T) {
			sticks(t, func(attempt string) (*AppDB, time.Time) {
				session := ant.Session(db)
				tx, err := ant.Begin(ctx, session)
				require.NoError(t, err)
				require.NoError(t, tx.Users.Insert(ctx, user("bob"+attempt)))
				time.Sleep(2 * window)

				before := time.Now()

				require.NoError(t, tx.Commit())

				return session, before
			})
		})

		t.Run("read only transaction", func(t *testing.T) {
			session := ant.Session(db)
			require.NoError(t, session.Tx(ctx, func(tx *AppDB) error {
				_, err := tx.Users.All(ctx)

				return err
			}))

			require.Equal(t, 1, replicaReads(t, session))
		})
	})
}
