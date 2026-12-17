package transactions

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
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
}

func (d *delayedWrite) After(_ context.Context, stmt *ant.Statement, _ ant.Outcome) {
	if !stmt.Replica {
		time.Sleep(d.delay)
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

		check := func(t *testing.T, session *AppDB, want int) {
			t.Helper()
			seen.take()

			_, err := session.Users.All(ctx)
			require.NoError(t, err)

			_, replicas := seen.take()
			require.Equal(t, want, replicas)
		}

		t.Run("raw writes with and without rows", func(t *testing.T) {
			session := ant.Session(db)
			_, err := ant.Raw[int](session, "SELECT 1").All(ctx)
			require.NoError(t, err)
			check(t, session, 1)
			_, err = ant.Raw[int](session, "UPDATE users SET age = 5").Exec(ctx)
			require.NoError(t, err)
			check(t, session, 0)
			session = ant.Session(db)
			_, err = ant.Raw[int](session, "UPDATE users SET age = 6 RETURNING age").All(ctx)
			require.NoError(t, err)
			check(t, session, 0)
		})

		t.Run("commit starts a fresh window", func(t *testing.T) {
			session := ant.Session(db)
			require.NoError(t, session.Tx(ctx, func(tx *AppDB) error {
				if err := tx.Users.Insert(ctx, user("ann")); err != nil {
					return err
				}

				time.Sleep(2 * window)

				return nil
			}))

			check(t, session, 0)
			time.Sleep(2 * window)
			check(t, session, 1)
		})

		t.Run("truncate", func(t *testing.T) {
			session := ant.Session(db)
			require.NoError(t, session.Posts.Truncate(ctx))
			check(t, session, 0)
		})

		t.Run("automatic commit after a slow save", func(t *testing.T) {
			session := ant.Session(db, ant.WithInterceptor(&delayedWrite{delay: 2 * window}))
			require.NoError(t, ant.Add(ctx, session, user("carl")))
			require.NoError(t, ant.Add(ctx, session, user("dina")))
			require.NoError(t, session.SaveChanges(ctx))
			check(t, session, 0)
		})

		t.Run("manual commit", func(t *testing.T) {
			session := ant.Session(db)
			tx, err := ant.Begin(ctx, session)
			require.NoError(t, err)
			require.NoError(t, tx.Users.Insert(ctx, user("bob")))
			time.Sleep(2 * window)
			require.NoError(t, tx.Commit())
			check(t, session, 0)
		})

		t.Run("read only transaction", func(t *testing.T) {
			session := ant.Session(db)
			require.NoError(t, session.Tx(ctx, func(tx *AppDB) error {
				_, err := tx.Users.All(ctx)

				return err
			}))

			check(t, session, 1)
		})
	})
}
