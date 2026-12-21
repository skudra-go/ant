package transactions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// TestCancelledRollbackDoesNotShareAnotherTrackersClaim verifies that the
// cancellation watcher cannot reuse another session's tracker claim (#580).
func TestCancelledRollbackDoesNotShareAnotherTrackersClaim(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := fixture.OpenApp(t, target)

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		var (
			owner     *fixture.AppDB
			accessErr error
		)

		rollbackAccess := make(chan error, 1)
		other := ant.Session(db, ant.WithInterceptor(beforeStatement(
			func(ctx context.Context, stmt *ant.Statement) error {
				if stmt.SQL == "ROLLBACK" {
					_, err := owner.HasChanges(ctx)
					rollbackAccess <- err
				}

				return nil
			},
		)))

		owner = ant.Session(db, ant.WithInterceptor(beforeStatement(
			func(ctx context.Context, _ *ant.Statement) error {
				txCtx, cancelTx := context.WithCancel(ctx)
				defer cancelTx()

				tx, err := ant.Begin(txCtx, other)
				if err != nil {
					return err
				}

				cancelTx()

				select {
				case accessErr = <-rollbackAccess:
				case <-ctx.Done():
					return ctx.Err()
				}

				return tx.Rollback()
			},
		)))

		_, err := owner.Users.All(ctx)
		require.NoError(t, err)
		require.ErrorIs(t, accessErr, ant.ErrConcurrentUse)
	})
}

type beforeStatement func(context.Context, *ant.Statement) error

func (f beforeStatement) Before(ctx context.Context, stmt *ant.Statement) (context.Context, error) {
	return ctx, f(ctx, stmt)
}

func (beforeStatement) After(context.Context, *ant.Statement, ant.Outcome) {}

func TestTxCommits(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		err := app.Tx(t.Context(), func(tx *fixture.AppDB) error {
			bob := &fixture.User{Name: "Bob", Email: "bob@example.com"}
			if err := tx.Users.Insert(t.Context(), bob); err != nil {
				return err
			}

			return tx.Posts.Insert(t.Context(), &fixture.Post{UserID: bob.ID, Title: "First!"})
		})
		require.NoError(t, err)
		require.Equal(t, 1, fixture.CountRows(t, target.DB, "users"))
		require.Equal(t, 1, fixture.CountRows(t, target.DB, "posts"))
	})
}

func TestTxRollsBack(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		boom := errors.New("boom")
		err := app.Tx(t.Context(), func(tx *fixture.AppDB) error {
			if err := tx.Users.Insert(
				t.Context(),
				&fixture.User{Name: "Bob", Email: "bob@example.com"},
			); err != nil {
				return err
			}

			return boom
		})
		require.ErrorIs(t, err, boom)
		require.Zero(t, fixture.CountRows(t, target.DB, "users"))
	})
}

// A Tx whose callback fails with a rollback that succeeds returns the
// callback's error unchanged, as the transactions page says (#426).
func TestTxReturnsCallbackErrorUnchanged(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		boom := errors.New("boom")
		err := app.Tx(t.Context(), func(tx *fixture.AppDB) error {
			return boom
		})
		require.Equal(t, boom, err)
	})
}

// A nested Tx is a savepoint whose rollback succeeds, so the outer Tx returns
// the inner callback's error unchanged, and so does the caller.
func TestTxNestedReturnsCallbackErrorUnchanged(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		boom := errors.New("boom")
		err := app.Tx(t.Context(), func(tx *fixture.AppDB) error {
			return tx.Tx(t.Context(), func(inner *fixture.AppDB) error {
				return boom
			})
		})
		require.Equal(t, boom, err)
	})
}

// A multi-row insert that hits a unique violation returns that error alone: the
// rollback succeeds, so the error is not joined to it.
func TestTxMultiRowUniqueViolationIsNotJoined(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)

		var insertErr error

		err := app.Tx(t.Context(), func(tx *fixture.AppDB) error {
			a := &fixture.User{Name: "Ann", Email: "same@example.com"}
			b := &fixture.User{Name: "Ben", Email: "same@example.com"}

			insertErr = tx.Users.Insert(t.Context(), a, b)

			return insertErr
		})
		require.Error(t, err)
		require.True(t, ant.IsUniqueViolation(err), "got %v", err)

		require.Equal(
			t,
			insertErr,
			err,
			"a succeeded rollback must return the insert error unchanged",
		)

		require.Zero(t, fixture.CountRows(t, target.DB, "users"))
	})
}

// touchingPost is a post whose writes touch its user's UpdatedAt.
type touchingPost struct {
	ant.Base
	UserID    int64
	Title     string
	Published bool
	User      *fixture.User
}

func (touchingPost) Configure(b *ant.ModelBuilder[touchingPost]) {
	b.Table("posts")
	b.BelongsTo(&touchingPosts.User).Touch()
}

var touchingPosts = ant.Fields[touchingPost]()

type touchDB struct {
	ant.Context
	Users ant.Table[fixture.User]
	Posts ant.Table[touchingPost]
}

// failTouch fails the UPDATE of users that Touch runs, while armed.
type failTouch struct {
	armed atomic.Bool
}

var errTouch = errors.New("touch failed")

func (f *failTouch) Before(
	ctx context.Context,
	s *ant.Statement,
) (context.Context, error) {
	if f.armed.Load() && strings.HasPrefix(s.SQL, "UPDATE") && strings.Contains(s.SQL, "users") {
		return ctx, errTouch
	}

	return ctx, nil
}

func (f *failTouch) After(context.Context, *ant.Statement, ant.Outcome) {}

// A single write to a model with a Touch relation is two statements, the write
// and the parent's UPDATE, so a failed touch undoes the write.
func TestTxTouchFailureUndoesWrite(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		f := &failTouch{}
		db, err := ant.Open[touchDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithInterceptor(f),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		user := &fixture.User{Name: "Bob", Email: "bob@example.com"}
		require.NoError(t, db.Users.Insert(ctx, user))

		// Insert: the row is not left behind, and a retry stores it once.
		post := &touchingPost{UserID: user.ID, Title: "old"}

		f.armed.Store(true)
		require.ErrorIs(t, db.Posts.Insert(ctx, post), errTouch)
		require.Zero(t, post.ID)
		require.Zero(t, fixture.CountRows(t, target.DB, "posts"))

		f.armed.Store(false)
		require.NoError(t, db.Posts.Insert(ctx, post))
		require.Equal(t, 1, fixture.CountRows(t, target.DB, "posts"))

		// SaveChanges on an update: the stored title stays, and a retry saves it.
		post.Title = "new"

		f.armed.Store(true)
		require.ErrorIs(t, db.SaveChanges(ctx), errTouch)

		stored, err := db.Posts.NoTracking().Find(ctx, post.ID)
		require.NoError(t, err)
		require.Equal(t, "old", stored.Title)

		f.armed.Store(false)
		require.NoError(t, db.SaveChanges(ctx))

		stored, err = db.Posts.NoTracking().Find(ctx, post.ID)
		require.NoError(t, err)
		require.Equal(t, "new", stored.Title)

		// SaveChanges on a delete: the row stays.
		require.NoError(t, ant.Remove(ctx, db, post))
		f.armed.Store(true)
		require.ErrorIs(t, db.SaveChanges(ctx), errTouch)
		require.Equal(t, 1, fixture.CountRows(t, target.DB, "posts"))

		f.armed.Store(false)
		require.NoError(t, db.SaveChanges(ctx))
		require.Zero(t, fixture.CountRows(t, target.DB, "posts"))
	})
}

// Begin inside a transaction opens a savepoint, so the inner Commit and
// Rollback end only the inner part, as a nested Tx does.
func TestTxNestedBegin(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		stop := errors.New("stop")

		insert := func(db *fixture.AppDB, name string) {
			t.Helper()
			require.NoError(t, db.Users.Insert(ctx, &fixture.User{Name: name, Email: name + "@x"}))
		}

		// The inner Commit keeps the inner work in the outer transaction, whose
		// rollback still undoes it.
		err := app.Tx(ctx, func(tx *fixture.AppDB) error {
			inner, err := ant.Begin(ctx, tx)
			require.NoError(t, err)
			insert(inner, "inner")
			require.NoError(t, inner.Commit())
			require.ErrorIs(t, inner.Commit(), ant.ErrTxDone)
			require.ErrorIs(t, inner.Rollback(), ant.ErrTxDone)

			// Ended, the inner context no longer runs statements.
			_, err = inner.Users.Count(ctx)
			require.ErrorIs(t, err, ant.ErrTxDone)
			insert(tx, "outer")

			return stop
		})
		require.ErrorIs(t, err, stop)
		require.Zero(t, fixture.CountRows(t, target.DB, "users"))

		// The inner Rollback undoes the inner work alone.
		err = app.Tx(ctx, func(tx *fixture.AppDB) error {
			insert(tx, "before")

			inner, err := ant.Begin(ctx, tx)
			require.NoError(t, err)

			undone := &fixture.User{Name: "undone", Email: "undone@x"}
			require.NoError(t, inner.Users.Insert(ctx, undone))
			require.NoError(t, inner.Rollback())
			require.Zero(t, undone.ID, "the rollback takes back the generated key")
			require.ErrorIs(t, inner.Commit(), ant.ErrTxDone)
			insert(tx, "after")

			return nil
		})
		require.NoError(t, err)

		found, err := app.Users.OrderBy(&fixture.Users.Name).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"after", "before"}, fixture.Names(found))

		// From Begin inside Begin, and the outer transaction then commits both.
		outer, err := ant.Begin(ctx, app)
		require.NoError(t, err)

		inner, err := ant.Begin(ctx, outer)
		require.NoError(t, err)
		insert(inner, "nested")
		require.NoError(t, inner.Commit())
		require.NoError(t, outer.Commit())
		require.Equal(t, 3, fixture.CountRows(t, target.DB, "users"))
	})
}

// With WithoutAutoTx, the rows a failed save wrote before the failure stay, and
// the tracker records them, so a retry writes only the rest.
func TestWithoutAutoTxRetrySavesTheRest(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		app, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithoutAutoTx(),
		)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })

		taken := &fixture.User{Name: "taken", Email: "taken@x"}
		require.NoError(t, app.Users.Insert(ctx, taken))

		first := &fixture.User{Name: "first", Email: "first@x"}
		clash := &fixture.User{Name: "clash", Email: "taken@x"}

		require.NoError(t, ant.Add(ctx, app, first))
		require.NoError(t, ant.Add(ctx, app, clash))

		require.Error(t, app.SaveChanges(ctx))
		require.Equal(t, 2, fixture.CountRows(t, target.DB, "users"), "the first insert stays")
		require.NotZero(t, first.ID, "and keeps its key")

		entry, err := ant.Entry(ctx, app, first)
		require.NoError(t, err)
		require.Equal(t, ant.Unchanged, entry.State(), "the tracker knows it was saved")

		clash.Email = "clash@x"

		require.NoError(t, app.SaveChanges(ctx))

		require.Equal(
			t,
			3,
			fixture.CountRows(t, target.DB, "users"),
			"the retry inserts only the rest",
		)
	})
}

// endsTx ends the transaction on the server, as a deadlock does on MySQL and SQL
// Server, just before the INSERT that writes match, and fails that INSERT.
type endsTx struct {
	match string
	tx    atomic.Pointer[sql.Tx]
}

var errDeadlock = errors.New("deadlock")

func (e *endsTx) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	tx := e.tx.Load()
	if tx == nil || !strings.HasPrefix(s.SQL, "INSERT") || !slices.Contains(s.Args, any(e.match)) {
		return ctx, nil
	}

	e.tx.Store(nil)

	if _, err := tx.ExecContext(ctx, "ROLLBACK"); err != nil {
		return ctx, err
	}

	return ctx, errDeadlock
}

func (*endsTx) After(context.Context, *ant.Statement, ant.Outcome) {}

// When the database ends the whole transaction under a save's savepoint, as a
// deadlock does on MySQL and SQL Server, the transaction is over: ant refuses
// to run anything more in it, rather than running it outside any transaction,
// and the saves made in it before are undone in the tracker.
func TestSavepointLostEndsTx(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		ends := &endsTx{match: "Second"}

		app, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithInterceptor(ends),
		)
		require.NoError(t, err)
		t.Cleanup(func() { app.Close() })

		first := &fixture.User{Name: "First", Email: "first@x"}
		second := &fixture.User{Name: "Second", Email: "second@x"}

		var retried error

		err = app.Tx(ctx, func(tx *fixture.AppDB) error {
			if err := tx.Users.Insert(ctx, first); err != nil {
				return err
			}

			ends.tx.Store(ant.CurrentTx(tx))

			require.NoError(t, ant.Add(ctx, tx, second))
			require.ErrorIs(t, tx.SaveChanges(ctx), errDeadlock)

			// The caller retries, as decision 31 allows, and moves on.
			retried = tx.SaveChanges(ctx)

			return nil
		})

		require.ErrorIs(t, retried, ant.ErrTxDone, "the retry ran outside the transaction")
		require.ErrorIs(t, err, ant.ErrTxDone, "the lost transaction committed")
		require.Zero(t, fixture.CountRows(t, target.DB, "users"))
		require.Zero(t, first.ID, "the lost insert keeps no key")
	})
}

// A deadlock that ends the whole transaction, as on MySQL and SQL Server, ends
// it for ant too, even with no savepoint: what the caller runs next in it is
// refused rather than run outside any transaction.
func TestDeadlockEndsTx(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if !dialect.SyntaxOf(target.Dialect).RetryEndsTx {
			t.Skip("a deadlock ends only the statement on " + target.Name)
		}

		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		users := fixture.SeedUsers(t, app, "one", 1, "two", 2)

		update := fmt.Sprintf(
			"UPDATE users SET age = age + 1 WHERE id = %s",
			target.Dialect.Placeholder(1),
		)

		// The other transaction writes more, so the database picks this one as
		// the victim: MySQL undoes the smaller one, and SQL Server the one with
		// the lower priority.
		other, err := target.DB.BeginTx(ctx, nil)
		require.NoError(t, err)

		defer func() { _ = other.Rollback() }()

		if target.Name == "sqlserver" {
			_, err = other.ExecContext(ctx, "SET DEADLOCK_PRIORITY HIGH")
			require.NoError(t, err)
		}

		insert := fmt.Sprintf(
			"INSERT INTO posts (user_id, title, published, created_at, updated_at) VALUES (%s, %s, %s, %s, %s)",
			target.Dialect.Placeholder(1),
			target.Dialect.Placeholder(2),
			target.Dialect.Placeholder(3),
			target.Dialect.Placeholder(4),
			target.Dialect.Placeholder(5),
		)

		for range 20 {
			now := time.Now().UTC()
			_, err = other.ExecContext(ctx, insert, users[1].ID, "p", false, now, now)
			require.NoError(t, err)
		}

		var next error

		err = app.Tx(ctx, func(tx *fixture.AppDB) error {
			if _, err := ant.Raw[struct{}](tx, update, users[0].ID).Exec(ctx); err != nil {
				return err
			}

			_, err := other.ExecContext(ctx, update, users[1].ID)
			require.NoError(t, err)

			done := make(chan error, 1)

			go func() {
				_, err := other.ExecContext(ctx, update, users[0].ID)
				done <- err
			}()

			// Waits for the other transaction's lock, which waits for this one's.
			_, deadlock := ant.Raw[struct{}](tx, update, users[1].ID).Exec(ctx)
			require.True(t, ant.IsRetryable(deadlock), "want a deadlock, got %v", deadlock)
			require.NoError(t, <-done)
			require.NoError(t, other.Commit())

			// The caller ignores it and goes on.
			next = tx.Users.Insert(ctx, &fixture.User{Name: "after", Email: "after@x"})

			return nil
		})

		require.ErrorIs(t, next, ant.ErrTxDone, "a statement ran outside the transaction")
		require.ErrorIs(t, err, ant.ErrTxDone)
		require.Equal(t, 2, fixture.CountRows(t, target.DB, "users"))
	})
}

// A hook that holds the tracker can hand a nested Begin to another goroutine to
// end. The rollback there does not share the hook's claim: the tracker changes
// it takes back wait until the hook's operation releases the tracker (#576).
func TestTxNestedBeginRollbackHandedOff(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openHandoffs(t, target)
		child := &Handoff{Email: "child@x"}

		err := db.Tx(ctx, func(tx *HandoffDB) error {
			parent := &Handoff{
				Email: "parent@x",
				after: func(ctx context.Context) error {
					nested, err := ant.Begin(ctx, tx)
					if err != nil {
						return err
					}

					if err := nested.Handoffs.Insert(ctx, child); err != nil {
						return err
					}

					done := make(chan error)

					go func() { done <- nested.Rollback() }()

					if err := <-done; err != nil {
						return err
					}

					require.NotZero(t, child.ID, "the hook still holds the tracker")

					return nil
				},
			}

			if err := tx.Handoffs.Insert(ctx, parent); err != nil {
				return err
			}

			require.Zero(t, child.ID, "the release ran the rollback's undo")

			return nil
		})
		require.NoError(t, err)
		require.Equal(t, 1, fixture.CountRows(t, target.DB, "handoffs"))
	})
}

// Handoff is a model whose AfterInsert runs after, when it is set.
type Handoff struct {
	ID    int64
	Email string
	after func(context.Context) error
}

func (h *Handoff) AfterInsert(ctx context.Context) error {
	if h.after == nil {
		return nil
	}

	return h.after(ctx)
}

// HandoffDB is a context with the handoffs table.
type HandoffDB struct {
	ant.Context
	Handoffs ant.Table[Handoff]
}

func openHandoffs(t *testing.T, target testdb.Target) *HandoffDB {
	t.Helper()
	ctx := t.Context()

	_, err := target.DB.ExecContext(
		ctx,
		`CREATE TABLE handoffs (id `+fixture.Serials[target.Name]+`, email VARCHAR(40) NOT NULL)`,
	)
	require.NoError(t, err)

	t.Cleanup(func() { _, _ = target.DB.ExecContext(context.Background(), "DROP TABLE handoffs") })

	db, err := ant.Open[HandoffDB](ctx, target.Dialect, target.DSN, ant.WithTracking(true))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}
