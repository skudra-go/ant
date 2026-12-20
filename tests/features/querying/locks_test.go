package querying

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Locks hold rows until the transaction ends.
func TestLocks(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.Open[fixture.AppDB](t, target)
		alice, bob, _ := fixture.Seed(t, db)
		ctx := t.Context()
		q := db.Users.OrderBy(&Users.Name)

		t.Run("NoWait fails at once on a locked row", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.RowLocks)

			tx, err := ant.Begin(ctx, db)
			require.NoError(t, err)

			defer tx.Rollback()

			_, err = tx.Users.Where(ant.Eq(&Users.ID, alice.ID)).ForUpdate().Single(ctx)
			require.NoError(t, err)

			_, err = q.Where(ant.Eq(&Users.ID, alice.ID)).ForUpdate().NoWait().All(ctx)
			requireLockUnavailable(t, err)
		})

		t.Run("SkipLocked leaves locked rows out", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.RowLocks)

			tx, err := ant.Begin(ctx, db)
			require.NoError(t, err)

			defer tx.Rollback()

			_, err = tx.Users.Where(ant.Eq(&Users.ID, alice.ID)).ForUpdate().Single(ctx)
			require.NoError(t, err)

			got, err := q.ForUpdate().SkipLocked().All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"Bob", "Carol"}, fixture.Names(got))
		})

		// A context keeps one instance per row, and a locking read puts the row
		// as it stands under the lock into it, so the change below starts from
		// what another worker saved, not from the earlier read.
		t.Run("a locking read sees the row under the lock", func(t *testing.T) {
			// SQLite refuses row locks except in a writable transaction from a context
			// opened with _txlock=immediate, as this one is (docs/databases.md,
			// "Row locks").
			if target.Name != "sqlite" {
				fixture.Lacks(t, target, dialect.RowLocks)
			}

			worker := ant.Session(db, ant.WithTracking(true))
			earlier, err := worker.Users.Find(ctx, bob.ID)
			require.NoError(t, err)

			_, err = db.Users.Where(ant.Eq(&Users.ID, bob.ID)).
				Update(ctx, ant.Set(&Users.Age, earlier.Age+5))
			require.NoError(t, err)

			require.NoError(t, worker.Tx(ctx, func(tx *fixture.AppDB) error {
				locked, err := tx.Users.Where(ant.Eq(&Users.ID, bob.ID)).ForUpdate().Single(ctx)
				if err != nil {
					return err
				}

				locked.Age++ // the same instance as earlier, with the saved age

				return tx.SaveChanges(ctx)
			}))

			stored, err := db.Users.NoTracking().Find(ctx, bob.ID)
			require.NoError(t, err)
			require.Equal(t, 23, stored.Age, "17, plus 5 by the other worker, plus 1")
			require.Equal(t, 23, earlier.Age)
		})

		t.Run("ForShare allows other readers", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.RowLocks, dialect.ShareLocks)

			tx, err := ant.Begin(ctx, db)
			require.NoError(t, err)

			defer tx.Rollback()

			_, err = tx.Users.Where(ant.Eq(&Users.ID, bob.ID)).ForShare().Single(ctx)
			require.NoError(t, err)

			_, err = q.Where(ant.Eq(&Users.ID, bob.ID)).ForShare().NoWait().All(ctx)
			require.NoError(t, err)
			_, err = q.Where(ant.Eq(&Users.ID, bob.ID)).ForUpdate().NoWait().All(ctx)
			require.Error(t, err, "but not writers")
		})

		// A queue shows how many jobs wait with the query it claims them with.
		t.Run("counts and aggregates leave the lock out", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.RowLocks)

			require.NoError(t, db.Tx(ctx, func(tx *fixture.AppDB) error {
				waiting := tx.Users.OrderBy(&Users.Name).ForUpdate().SkipLocked()

				n, err := waiting.Count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 3, n)

				found, err := waiting.Exists(ctx)
				require.NoError(t, err)
				require.True(t, found)

				page, err := waiting.Page(ctx, 1, 2)
				require.NoError(t, err)
				require.EqualValues(t, 3, page.Total)
				require.Len(t, page.Items, 2, "which are locked")

				_, err = q.Where(ant.Eq(&Users.ID, page.Items[0].ID)).ForUpdate().NoWait().All(ctx)
				requireLockUnavailable(t, err)

				return nil
			}))
		})

		t.Run("with IncludeJoined, the lock is on the query's own rows", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.RowLocks)

			require.NoError(t, db.Posts.Insert(ctx, &fixture.Post{UserID: alice.ID, Title: "p"}))

			require.NoError(t, db.Tx(ctx, func(tx *fixture.AppDB) error {
				posts, err := tx.Posts.IncludeJoined(&Posts.User).ForUpdate().All(ctx)
				require.NoError(t, err)
				require.Equal(t, "Alice", posts[0].User.Name)

				_, err = db.Posts.Where().ForUpdate().NoWait().All(ctx)
				requireLockUnavailable(t, err)

				_, err = q.Where(ant.Eq(&Users.ID, alice.ID)).ForUpdate().NoWait().All(ctx)

				// MariaDB has no FOR UPDATE OF, so it locks the related rows as well
				// (docs/databases.md, "Row locks").
				if target.Name == "mariadb" {
					requireLockUnavailable(t, err)

					return nil
				}

				require.NoError(t, err, "the user is not locked")

				return nil
			}))
		})

		// Each worker claims a row nobody else holds, so no job runs twice.
		t.Run("a job queue", func(t *testing.T) {
			fixture.Lacks(t, target, dialect.RowLocks)

			const workers = 3

			var (
				wg      sync.WaitGroup
				holding sync.WaitGroup // every worker keeps its lock until all have one
				mu      sync.Mutex
				claimed = map[int64]int{}
			)
			holding.Add(workers)

			for range workers {
				wg.Go(func() {
					_ = db.Tx(ctx, func(tx *fixture.AppDB) error {
						defer holding.Wait()
						defer holding.Done()

						job, err := tx.Users.OrderBy(&Users.ID).ForUpdate().SkipLocked().First(ctx)
						if err != nil {
							return err
						}

						mu.Lock()
						claimed[job.ID]++
						mu.Unlock()

						return nil
					})
				})
			}

			wg.Wait()
			require.Len(t, claimed, workers)
		})
	})
}

// Tag adds a comment to the SQL, so slow queries are easy to find.
func TestTag(t *testing.T) {
	fixture.Run(t, func(t *testing.T, db *fixture.AppDB) {
		_, err := db.Users.Where().Tag("dashboard */ users").All(t.Context())
		require.NoError(t, err, "a comment cannot end early")
		_, err = db.Users.Where().Tag("dashboard /* users").All(t.Context())
		require.NoError(t, err, "or nest and never end")
		_, err = db.Users.Where().Tag("dashboard /*/ users").All(t.Context())
		require.NoError(t, err, "or recombine into a closer")
	})
}
