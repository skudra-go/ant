package querying

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceLocks(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		err := app.Tx(t.Context(), func(tx *fixture.AppDB) error {
			_, err := tx.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).
				ForUpdate().
				First(t.Context())

			return err
		})

		// The SQLite target's DSN has _txlock=immediate, so its transaction holds
		// the write lock and the row lock is left out (decision 167).
		// tests/sqlite_locks_test.go covers where SQLite still refuses it.
		if fixture.Has(target, dialect.RowLocks) || target.Dialect.Name() == "sqlite" {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
		}
	})
}

// A count or an aggregate reads no row to lock, and PostgreSQL refuses a lock
// on one, so a query that locks its rows counts without the lock.
func TestConformanceLockedQueryCounts(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		require.NoError(t, app.Tx(ctx, func(tx *fixture.AppDB) error {
			q := tx.Users.Where(ant.Gte(&fixture.Users.Age, 30)).ForUpdate()

			if fixture.Has(target, dialect.RowLocks) {
				q = q.SkipLocked()
			}

			n, err := q.Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)

			n, err = q.OrderBy(&fixture.Users.Name).Limit(1).Count(ctx)
			require.NoError(t, err, "over a subquery")
			require.EqualValues(t, 1, n)

			found, err := q.Exists(ctx)
			require.NoError(t, err)
			require.True(t, found)

			sum, err := ant.SumOf(ctx, q, &fixture.Users.Age)
			require.NoError(t, err)
			require.Equal(t, 65, sum)

			oldest, err := ant.MaxOf(
				ctx,
				q.OrderBy(&fixture.Users.Age).Limit(1),
				&fixture.Users.Age,
			)
			require.NoError(t, err, "over a subquery")
			require.Equal(t, 30, oldest)

			if !fixture.Has(target, dialect.RowLocks) {
				return nil
			}

			page, err := q.OrderBy(&fixture.Users.Name).Page(ctx, 1, 1)
			require.NoError(t, err)
			require.EqualValues(t, 2, page.Total)
			require.Equal(t, []string{"alice"}, fixture.Names(page.Items))

			return nil
		}))
	})
}

// A locking read returns each row as it stands under the lock, also when the
// context already tracks it, so a read-modify-write under the lock starts from
// what the database holds (#223). The context keeps one instance per row: the
// tracked one takes the row's values. One with unsaved changes keeps them while
// its row is as it was loaded, and is a ConcurrencyError once the row moved. A
// read without a lock hands back the tracked instance as it is.
func TestConformanceLockedReadRefreshes(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.RowLocks) {
			t.Skip("no row locks")
		}

		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		named := func(name string) ant.Cond { return ant.Eq(&fixture.Users.Name, name) }

		setAge := func(name string, age int) {
			_, err := app.Users.Where(named(name)).Update(ctx, ant.Set(&fixture.Users.Age, age))
			require.NoError(t, err)
		}

		storedAge := func(name string) int {
			u, err := app.Users.NoTracking().Where(named(name)).First(ctx)
			require.NoError(t, err)

			return u.Age
		}

		pending := func(s *fixture.AppDB) bool {
			changed, err := s.HasChanges(ctx)
			require.NoError(t, err)

			return changed
		}

		t.Run("the row under the lock", func(t *testing.T) {
			worker := ant.Session(app, ant.WithTracking(true))
			first, err := worker.Users.Where(named("alice")).First(ctx)
			require.NoError(t, err)
			require.Equal(t, 30, first.Age)

			setAge("alice", 100) // another worker moves the checkpoint

			unlocked, err := worker.Users.Where(named("alice")).First(ctx)
			require.NoError(t, err)
			require.Same(t, first, unlocked)
			require.Equal(t, 30, unlocked.Age, "a read without a lock keeps the instance")

			var (
				locked  *fixture.User
				seen    int
				changed bool
			)

			require.NoError(t, worker.Tx(ctx, func(tx *fixture.AppDB) error {
				var err error
				if locked, err = tx.Users.Where(named("alice")).ForUpdate().First(ctx); err != nil {
					return err
				}

				seen, changed = locked.Age, pending(tx)
				locked.Age += 10

				return tx.SaveChanges(ctx)
			}))

			require.Same(t, first, locked, "still one instance per row")
			require.Equal(t, 100, seen)
			require.False(t, changed, "the read is no change")
			require.Equal(t, 110, storedAge("alice"))
		})

		t.Run("unsaved changes on a row that did not move are kept", func(t *testing.T) {
			worker := ant.Session(app, ant.WithTracking(true))
			bob, err := worker.Users.Where(named("bob")).First(ctx)
			require.NoError(t, err)

			bob.Age = 26

			var locked *fixture.User

			require.NoError(t, worker.Tx(ctx, func(tx *fixture.AppDB) error {
				var err error
				if locked, err = tx.Users.Where(named("bob")).ForUpdate().First(ctx); err != nil {
					return err
				}

				return tx.SaveChanges(ctx)
			}))

			require.Same(t, bob, locked)
			require.Equal(t, 26, locked.Age)
			require.Equal(t, 26, storedAge("bob"))
		})

		t.Run("unsaved changes on a row that moved are a conflict", func(t *testing.T) {
			worker := ant.Session(app, ant.WithTracking(true))
			carol, err := worker.Users.Where(named("carol")).First(ctx)
			require.NoError(t, err)

			carol.Age = 36

			setAge("carol", 50)

			err = worker.Tx(ctx, func(tx *fixture.AppDB) error {
				_, err := tx.Users.Where(named("carol")).ForUpdate().All(ctx)

				return err
			})

			var conflict *ant.ConcurrencyError
			require.ErrorAs(t, err, &conflict)
			require.Equal(t, "User", conflict.Model)
			require.Equal(t, carol.ID, conflict.Key)
			require.Equal(t, 36, carol.Age, "the edit is the application's to drop")
			require.Equal(t, 50, storedAge("carol"))
		})

		t.Run("a removal asked for before the row moved is a conflict", func(t *testing.T) {
			worker := ant.Session(app, ant.WithTracking(true))
			doomed := &fixture.User{Name: "doomed", Email: "doomed@x", Age: 1}
			require.NoError(t, app.Users.Insert(ctx, doomed))

			loaded, err := worker.Users.Find(ctx, doomed.ID)
			require.NoError(t, err)
			require.NoError(t, ant.Remove(ctx, worker, loaded))

			setAge("doomed", 2)

			err = worker.Tx(ctx, func(tx *fixture.AppDB) error {
				_, err := tx.Users.Where(named("doomed")).ForUpdate().All(ctx)

				return err
			})
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.Equal(t, 2, storedAge("doomed"))
		})

		t.Run("an entity marked modified keeps what it was given", func(t *testing.T) {
			worker := ant.Session(app, ant.WithTracking(true))
			stored, err := app.Users.NoTracking().Where(named("bob")).First(ctx)
			require.NoError(t, err)

			given := *stored
			given.Age = 60
			require.NoError(t, ant.MarkModified(ctx, worker, &given))

			setAge("bob", 70)

			var locked *fixture.User

			require.NoError(t, worker.Tx(ctx, func(tx *fixture.AppDB) error {
				var err error
				if locked, err = tx.Users.Where(named("bob")).ForUpdate().First(ctx); err != nil {
					return err
				}

				return tx.SaveChanges(ctx)
			}))

			require.Same(t, &given, locked)
			require.Equal(t, 60, locked.Age)
			require.Equal(t, 60, storedAge("bob"))
		})

		t.Run("a rollback takes the read back", func(t *testing.T) {
			worker := ant.Session(app, ant.WithTracking(true))
			alice, err := worker.Users.Where(named("alice")).First(ctx)
			require.NoError(t, err)

			before := alice.Age

			rollBack := errors.New("roll back")
			seen := 0

			err = worker.Tx(ctx, func(tx *fixture.AppDB) error {
				_, err := tx.Users.Where(named("alice")).
					Update(ctx, ant.Set(&fixture.Users.Age, 200))
				if err != nil {
					return err
				}

				locked, err := tx.Users.Where(named("alice")).ForUpdate().First(ctx)
				if err != nil {
					return err
				}

				seen = locked.Age

				return rollBack
			})
			require.ErrorIs(t, err, rollBack)
			require.Equal(t, 200, seen)
			require.Equal(t, before, alice.Age, "the row it read went with the rollback")
			require.False(t, pending(worker))
		})

		t.Run("with a joined include", func(t *testing.T) {
			alice, err := app.Users.NoTracking().Where(named("alice")).First(ctx)
			require.NoError(t, err)

			post := &fixture.Post{UserID: alice.ID, Title: "draft"}
			require.NoError(t, app.Posts.Insert(ctx, post))

			worker := ant.Session(app, ant.WithTracking(true))
			first, err := worker.Posts.Find(ctx, post.ID)
			require.NoError(t, err)

			_, err = app.Posts.Where(ant.Eq(&fixture.Posts.ID, post.ID)).
				Update(ctx, ant.Set(&fixture.Posts.Title, "published"))
			require.NoError(t, err)

			var locked []*fixture.Post

			require.NoError(t, worker.Tx(ctx, func(tx *fixture.AppDB) error {
				var err error

				locked, err = tx.Posts.Where(ant.Eq(&fixture.Posts.ID, post.ID)).
					IncludeJoined(&fixture.Posts.User).
					ForUpdate().
					All(ctx)

				return err
			}))

			require.Len(t, locked, 1)
			require.Same(t, first, locked[0])
			require.Equal(t, "published", locked[0].Title)
			require.Equal(t, "alice", locked[0].User.Name)
		})
	})
}

// A joined include is a left join, whose far side PostgreSQL refuses to lock.
// The lock is for the query's own rows.
func TestConformanceLockWithJoinedInclude(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.RowLocks) {
			t.Skip("no row locks")
		}

		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		alice, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "alice")).First(ctx)
		require.NoError(t, err)
		require.NoError(t, app.Posts.Insert(ctx, &fixture.Post{UserID: alice.ID, Title: "locked"}))

		require.NoError(t, app.Tx(ctx, func(tx *fixture.AppDB) error {
			posts, err := tx.Posts.IncludeJoined(&fixture.Posts.User).ForUpdate().All(ctx)
			require.NoError(t, err)
			require.Len(t, posts, 1)
			require.Equal(t, "alice", posts[0].User.Name)

			_, err = app.Posts.Where().ForUpdate().NoWait().All(ctx)
			require.Error(t, err, "the post is locked")

			// "Row is busy" is one code on every database, so a job queue can
			// skip it: MySQL said 3572 and MariaDB 1205, with no SQLSTATE (#437).
			require.Equal(t, "55P03", ant.SQLState(err), "%v", err)
			require.Equal(t, ant.KindRetry, ant.KindOf(err))

			return nil
		}))
	})
}

// A job queue reads a busy row with NoWait, and tells it from a real failure by
// its SQLSTATE, the same one on every database that has NoWait (#437).
func TestConformanceNoWaitOnALockedRow(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.RowLocks) {
			t.Skip("no row locks on " + target.Name)
		}

		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		bob := app.Users.Where(ant.Eq(&fixture.Users.Name, "bob"))

		require.NoError(t, app.Tx(ctx, func(tx *fixture.AppDB) error {
			_, err := tx.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).ForUpdate().First(ctx)
			require.NoError(t, err)

			_, busy := bob.ForUpdate().NoWait().First(ctx)
			require.Error(t, busy)
			require.Equal(t, "55P03", ant.SQLState(busy), "%v", busy)
			require.Equal(t, ant.KindRetry, ant.KindOf(busy))

			return nil
		}))
	})
}
