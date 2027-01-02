package querying

import (
	"context"
	"errors"
	"testing"
	"time"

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

// seedNodes opens a context on two trees: node 1 with its child 2, and node 3.
func seedNodes(t *testing.T, target testdb.Target, options ...ant.Option) *fixture.NodeDB {
	t.Helper()

	ctx := t.Context()

	_, err := target.DB.ExecContext(ctx, `CREATE TABLE conf_nodes (
		id BIGINT PRIMARY KEY,
		parent_id BIGINT NULL,
		name VARCHAR(20) NOT NULL)`)
	require.NoError(t, err)

	db, err := ant.Open[fixture.NodeDB](ctx, target.Dialect, target.DSN, options...)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	_, err = db.Nodes.InsertMany(ctx, []*fixture.Node{
		{ID: 1, Name: "root"},
		{ID: 2, ParentID: new(int64(1)), Name: "child"},
		{ID: 3, Name: "other"},
	})
	require.NoError(t, err)

	return db
}

// heldNodes returns the nodes that another transaction holds a lock on.
func heldNodes(t *testing.T, db *fixture.NodeDB) []int64 {
	t.Helper()

	var held []int64

	for _, id := range []int64{1, 2, 3} {
		_, err := db.Nodes.Where(ant.Eq(&fixture.Nodes.ID, id)).
			ForUpdate().
			NoWait().
			All(t.Context())
		if err == nil {
			continue
		}

		require.Equal(t, "55P03", ant.SQLState(err), "%v", err)

		held = append(held, id)
	}

	return held
}

// sentQueries counts the statements a context sends that return rows or write
// them, so without those that begin and end a transaction.
type sentQueries struct{ n int }

func (s *sentQueries) Before(ctx context.Context, st *ant.Statement) (context.Context, error) {
	switch st.SQL {
	case "BEGIN", "COMMIT", "ROLLBACK":
	default:
		s.n++
	}

	return ctx, nil
}

func (*sentQueries) After(context.Context, *ant.Statement, ant.Outcome) {}

// A row lock holds the rows its query reads, or the query is refused before it
// is sent. FOR UPDATE outside a CTE or a set operation locks nothing, without an
// error, and only PostgreSQL carries it into a derived table. A lock on the
// query inside holds its rows on every database (#855).
func TestConformanceLocksHoldOrAreRefused(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.RowLocks) {
			t.Skip("no row locks on " + target.Name)
		}

		sent := &sentQueries{}
		db := seedNodes(t, target, ant.WithInterceptor(sent))
		ctx := t.Context()
		id := &fixture.Nodes.ID
		children := &fixture.Nodes.Children
		parent := &fixture.Nodes.Parent
		two := ant.Eq(id, 2)

		type query = *ant.Query[fixture.Node]

		var derived []int64

		if target.Name == "postgres" {
			derived = []int64{1}
		}

		// held is the rows each lock must hold. With none, the query is refused.
		for _, c := range []struct {
			name  string
			build func(all, one query) query
			held  []int64
		}{
			{
				"a table",
				func(_, one query) query {
					return one.ForUpdate()
				},
				[]int64{1},
			},
			{
				"Recursive",
				func(_, one query) query {
					return one.Recursive(children).ForUpdate()
				},
				nil,
			},
			{
				"Recursive, ForShare",
				func(_, one query) query {
					return one.Recursive(children).ForShare()
				},
				nil,
			},
			{
				"Recursive, NoWait",
				func(_, one query) query {
					return one.Recursive(children).NoWait()
				},
				nil,
			},
			{
				"Recursive, SkipLocked",
				func(_, one query) query {
					return one.Recursive(children).SkipLocked()
				},
				nil,
			},
			{
				"RecursiveOne",
				func(_, one query) query {
					return one.RecursiveOne(parent).ForUpdate()
				},
				nil,
			},
			{
				"Recursive from a locked query",
				func(_, one query) query {
					return one.ForUpdate().Recursive(children)
				},
				nil,
			},
			{
				"FromCTE",
				func(all, one query) query {
					return all.FromCTE("free", one).ForUpdate()
				},
				nil,
			},
			{
				"FromCTE after ForUpdate",
				func(all, one query) query {
					return all.ForUpdate().FromCTE("free", one)
				},
				nil,
			},
			{
				"FromCTE of a locked query",
				func(all, one query) query {
					return all.FromCTE("free", one.ForUpdate().SkipLocked())
				},
				[]int64{1},
			},
			{
				"From",
				func(all, one query) query {
					return all.From(one).ForUpdate()
				},
				derived,
			},
			{
				"From twice",
				func(all, one query) query {
					return all.From(all.From(one)).ForUpdate()
				},
				derived,
			},
			{
				"From a paged query",
				func(all, _ query) query {
					return all.From(all.OrderBy(id).Limit(1)).ForUpdate()
				},
				derived,
			},
			{
				"From a CTE",
				func(all, one query) query {
					return all.From(all.FromCTE("free", one)).ForUpdate()
				},
				nil,
			},
			{
				"From a locked query",
				func(all, one query) query {
					return all.From(one.ForUpdate())
				},
				[]int64{1},
			},
			{
				"From a locked query, locked",
				func(all, one query) query {
					return all.From(one.ForUpdate()).ForUpdate()
				},
				[]int64{1},
			},
			{
				"From twice a locked query, locked",
				func(all, one query) query {
					return all.From(all.From(one.ForUpdate())).ForUpdate()
				},
				derived,
			},
			{
				"From a query with a weaker lock",
				func(all, one query) query {
					return all.From(one.ForShare()).ForUpdate()
				},
				derived,
			},
			{
				"Union",
				func(all, one query) query {
					return one.Union(all.Where(ant.Eq(id, 2))).ForUpdate()
				},
				nil,
			},
			{
				"Union of a locked query",
				func(all, one query) query {
					return one.ForUpdate().Union(all.Where(ant.Eq(id, 2)))
				},
				nil,
			},
			{
				"Recursive from a paged locked query",
				func(all, one query) query {
					return one.OrderBy(id).Limit(1).ForUpdate().Recursive(children)
				},
				nil,
			},
			{
				"RecursiveOne from a paged locked query",
				func(all, one query) query {
					return all.Where(two).OrderBy(id).Limit(1).ForUpdate().RecursiveOne(parent)
				},
				nil,
			},
			{
				"Recursive from a derived locked query",
				func(all, one query) query {
					return all.From(one.ForUpdate()).Recursive(children)
				},
				[]int64{1},
			},
			{
				"From a recursive query",
				func(all, one query) query {
					return all.From(one.Recursive(children)).ForUpdate()
				},
				nil,
			},
			{
				"UnionAll",
				func(all, one query) query {
					return one.UnionAll(all.Where(two)).ForUpdate()
				},
				nil,
			},
			{
				"Intersect",
				func(all, one query) query {
					return one.Intersect(all).ForUpdate()
				},
				nil,
			},
			{
				"Except",
				func(all, one query) query {
					return one.Except(all.Where(two)).ForUpdate()
				},
				nil,
			},
			{
				"Union of a paged locked query",
				func(all, one query) query {
					return one.OrderBy(id).Limit(1).ForUpdate().Union(all.Where(two))
				},
				[]int64{1},
			},
			{
				"Union with a paged locked query",
				func(all, one query) query {
					return one.Union(all.Where(two).OrderBy(id).Limit(1).ForUpdate())
				},
				[]int64{2},
			},
			{
				"Union of two paged locked queries",
				func(all, one query) query {
					return one.OrderBy(id).Limit(1).ForUpdate().
						Union(all.Where(two).OrderBy(id).Limit(1).ForUpdate())
				},
				[]int64{1, 2},
			},
			{
				"a locked query in InSub",
				func(all, one query) query {
					return all.Where(ant.InSub(id, ant.SubOf(one.ForUpdate(), id)))
				},
				[]int64{1},
			},
		} {
			t.Run(c.name, func(t *testing.T) {
				require.NoError(t, db.Tx(ctx, func(tx *fixture.NodeDB) error {
					q := c.build(tx.Nodes.Query(), tx.Nodes.Where(ant.Eq(id, 1)))
					before := sent.n
					rows, err := q.All(ctx)

					if c.held == nil {
						require.ErrorIs(t, err, ant.ErrUnsupported)

						_, _, err = q.ToSQL(ctx)
						require.ErrorIs(t, err, ant.ErrUnsupported)
						require.Equal(t, before, sent.n, "sent to the database")

						return nil
					}

					require.NoError(t, err)
					require.NotEmpty(t, rows)
					require.Equal(t, before+1, sent.n)
					require.Equal(t, c.held, heldNodes(t, db))

					return nil
				}))
			})
		}

		t.Run("the paged seeds reach their trees without a lock", func(t *testing.T) {
			one, last := db.Nodes.Where(ant.Eq(id, 1)), db.Nodes.Where(two)

			down, err := one.OrderBy(id).Limit(1).Recursive(children).OrderBy(id).All(ctx)
			require.NoError(t, err)
			require.Len(t, down, 2)

			up, err := last.OrderBy(id).Limit(1).RecursiveOne(parent).OrderBy(id).All(ctx)
			require.NoError(t, err)
			require.Len(t, up, 2)
		})

		t.Run("Update, Delete and Page refuse it too", func(t *testing.T) {
			tree := db.Nodes.Where(ant.Eq(id, 1)).Recursive(children).ForUpdate()
			before := sent.n

			_, err := tree.Update(ctx, ant.Set(&fixture.Nodes.Name, "changed"))
			require.ErrorIs(t, err, ant.ErrUnsupported)

			_, err = tree.Delete(ctx)
			require.ErrorIs(t, err, ant.ErrUnsupported)

			_, err = tree.OrderBy(id).Page(ctx, 1, 1)
			require.ErrorIs(t, err, ant.ErrUnsupported)
			require.Equal(t, before, sent.n, "sent to the database")

			n, err := db.Nodes.Where(ant.Ne(&fixture.Nodes.Name, "changed")).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 3, n)
		})

		// PostgreSQL refuses a lock on a count, and MySQL and MariaDB would hold
		// the row it reads.
		t.Run("Count takes no lock", func(t *testing.T) {
			require.NoError(t, db.Tx(ctx, func(tx *fixture.NodeDB) error {
				one := tx.Nodes.Where(ant.Eq(id, 1))

				n, err := one.ForUpdate().Count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)

				n, err = one.Recursive(children).ForUpdate().Count(ctx)
				require.NoError(t, err)
				require.EqualValues(t, 2, n)
				require.Empty(t, heldNodes(t, db))

				_, err = one.ForUpdate().Union(one).Count(ctx)
				require.ErrorIs(t, err, ant.ErrUnsupported, "the lock is inside the query")

				return nil
			}))
		})
	})
}

// A worker claims a job in one statement: the subquery locks the next free row,
// and on PostgreSQL passes over the ones other workers hold. On MySQL and
// MariaDB the UPDATE itself waits for a held row it scans, whatever the subquery
// passes over.
func TestConformanceClaimInOneStatement(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.RowLocks) {
			t.Skip("no row locks on " + target.Name)
		}

		db := seedNodes(t, target)
		ctx := t.Context()
		id := &fixture.Nodes.ID

		claim := func(ctx context.Context, name string) int64 {
			free := db.Nodes.OrderBy(id).Limit(1).ForUpdate().SkipLocked()
			n, err := db.Nodes.Where(ant.InSub(id, ant.SubOf(free, id))).
				Update(ctx, ant.Set(&fixture.Nodes.Name, name))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			claimed, err := db.Nodes.Where(ant.Eq(&fixture.Nodes.Name, name)).Single(ctx)
			require.NoError(t, err)

			return claimed.ID
		}

		require.EqualValues(t, 1, claim(ctx, "first"))

		if target.Name != "postgres" {
			return
		}

		require.NoError(t, db.Tx(ctx, func(tx *fixture.NodeDB) error {
			_, err := tx.Nodes.Where(ant.Eq(id, 1)).ForUpdate().All(ctx)
			require.NoError(t, err)

			// Without SkipLocked the claim would wait for this transaction.
			claiming, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			require.EqualValues(t, 2, claim(claiming, "second"))

			return nil
		}))
	})
}

// A lock on the second side of a set operation is on that side's rows. MySQL and
// MariaDB take it, and PostgreSQL returns an error of its own (#855).
func TestConformanceLockOnTheSecondSideOfAUnion(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.RowLocks) {
			t.Skip("no row locks on " + target.Name)
		}

		db := seedNodes(t, target)
		ctx := t.Context()
		id := &fixture.Nodes.ID

		tx, err := ant.Begin(ctx, db)
		require.NoError(t, err)

		defer tx.Rollback()

		_, err = tx.Nodes.Where(ant.Eq(id, 1)).
			Union(tx.Nodes.Where(ant.Eq(id, 2)).ForUpdate()).
			All(ctx)

		if target.Name == "postgres" {
			require.Equal(t, "0A000", ant.SQLState(err), "%v", err)

			return
		}

		require.NoError(t, err)
		require.Equal(t, []int64{2}, heldNodes(t, db))
	})
}

type lockedDoc struct {
	ID        int64
	DeletedAt ant.DeletedAt
}

type lockedNote struct {
	ID    int64
	DocID int64
}

type lockedDocDB struct {
	ant.Context
	Docs  ant.Table[lockedDoc]
	Notes ant.Table[lockedNote]
}

// A RIGHT JOIN reads a model with a filter from a derived table, whose rows
// MySQL and MariaDB left unlocked while they locked the joined ones. PostgreSQL
// refuses a lock on the side that can be NULL (#855).
func TestConformanceLockOnAFilteredRightJoin(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !fixture.Has(target, dialect.RowLocks) {
			t.Skip("no row locks on " + target.Name)
		}

		ctx := t.Context()
		docs, notes := ant.Fields[lockedDoc](), ant.Fields[lockedNote]()

		db, err := ant.Open[lockedDocDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		_, err = db.Docs.Query().
			ForUpdate().
			RightJoinOn[lockedNote](ant.EqCol(&docs.ID, &notes.DocID)).
			Select(func(_ *lockedDoc, n *lockedNote) lockedNote { return lockedNote{ID: n.ID} }).
			All(ctx)

		if target.Name == "postgres" {
			require.Equal(t, "0A000", ant.SQLState(err), "%v", err)

			return
		}

		require.ErrorIs(t, err, ant.ErrUnsupported)

		// The filtered model on the joined side is a derived table as well, and
		// its rows are the ones that are always returned.
		_, err = db.Notes.Query().
			ForUpdate().
			RightJoinOn[lockedDoc](ant.EqCol(&notes.DocID, &docs.ID)).
			Select(func(_ *lockedNote, d *lockedDoc) lockedDoc { return lockedDoc{ID: d.ID} }).
			All(ctx)
		require.ErrorIs(t, err, ant.ErrUnsupported)
	})
}
