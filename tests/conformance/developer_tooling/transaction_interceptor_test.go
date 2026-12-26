package developer_tooling

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type transactionLog struct {
	mu       sync.Mutex
	commands []string
	outcomes []ant.Outcome
}

type refuse struct {
	sql string
	err error
}

func (f refuse) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if s.SQL == f.sql {
		return ctx, f.err
	}

	return ctx, nil
}

func (refuse) After(context.Context, *ant.Statement, ant.Outcome) {}

type panicOn struct {
	sql   string
	after bool
}

func (p panicOn) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if s.SQL == p.sql && !p.after {
		panic("interceptor panic")
	}

	return ctx, nil
}

func (p panicOn) After(_ context.Context, s *ant.Statement, _ ant.Outcome) {
	if s.SQL == p.sql && p.after {
		panic("interceptor panic")
	}
}

// panicAfterInsert panics once the server has run an INSERT.
type panicAfterInsert struct{}

func (panicAfterInsert) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, nil
}

func (panicAfterInsert) After(_ context.Context, s *ant.Statement, _ ant.Outcome) {
	if strings.HasPrefix(s.SQL, "INSERT") {
		panic("interceptor panic")
	}
}

type cancelOn struct {
	sql    string
	cancel context.CancelFunc
}

func (c cancelOn) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if s.SQL == c.sql {
		c.cancel()
	}

	return ctx, nil
}

func (cancelOn) After(context.Context, *ant.Statement, ant.Outcome) {}

// finishes runs fn and fails the test if it does not return in time.
func finishes(t *testing.T, fn func()) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		defer close(done)
		defer func() { _ = recover() }()

		fn()
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("transaction control hung")
	}
}

type requestKey struct{}

type requestLog struct {
	mu       sync.Mutex
	requests map[string]any
}

func (l *requestLog) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.requests[s.SQL] = ctx.Value(requestKey{})

	return ctx, nil
}

func (*requestLog) After(context.Context, *ant.Statement, ant.Outcome) {}

func (l *transactionLog) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.commands = append(l.commands, s.SQL)

	return ctx, nil
}

func (l *transactionLog) After(_ context.Context, _ *ant.Statement, outcome ant.Outcome) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.outcomes = append(l.outcomes, outcome)
}

func (l *transactionLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.commands = nil
	l.outcomes = nil
}

func (l *transactionLog) statements() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.commands)
}

func (l *transactionLog) results() []ant.Outcome {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.outcomes)
}

var errTransaction = errors.New("transaction failed")

type retryableTransaction struct{}

func (retryableTransaction) Error() string    { return "retry transaction" }
func (retryableTransaction) SQLState() string { return "40001" }

// Interceptors see the transaction boundary around the statements it decides
// whether to keep, on every database (#401).
func TestTransactionInterceptors(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		log := &transactionLog{}
		db, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithInterceptor(log),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		t.Run("Tx commit", func(t *testing.T) {
			log.reset()
			require.NoError(t, db.Tx(ctx, func(*fixture.AppDB) error { return nil }))
			require.Equal(t, []string{"BEGIN", "COMMIT"}, log.statements())
		})

		t.Run("Tx rollback", func(t *testing.T) {
			log.reset()

			err := db.Tx(ctx, func(*fixture.AppDB) error { return errTransaction })
			require.ErrorIs(t, err, errTransaction)
			require.Equal(t, []string{"BEGIN", "ROLLBACK"}, log.statements())
		})

		t.Run("failed commit", func(t *testing.T) {
			failed := errors.New("commit refused")
			commitLog := &transactionLog{}
			commitDB, err := ant.Open[fixture.AppDB](
				ctx,
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(commitLog),
				ant.WithInterceptor(refuse{"COMMIT", failed}),
			)
			require.NoError(t, err)
			t.Cleanup(func() { commitDB.Close() })

			err = commitDB.Tx(ctx, func(*fixture.AppDB) error { return nil })
			require.ErrorIs(t, err, failed)
			require.Equal(t, []string{"BEGIN", "COMMIT"}, commitLog.statements())

			outcomes := commitLog.results()
			require.Len(t, outcomes, 2)
			require.NoError(t, outcomes[0].Err)
			require.ErrorIs(t, outcomes[1].Err, failed)
			require.Zero(t, commitDB.DB().Stats().InUse)
		})

		t.Run("refused rollback", func(t *testing.T) {
			refused := errors.New("rollback refused")
			rollbackLog := &transactionLog{}
			rollbackDB, err := ant.Open[fixture.AppDB](
				ctx,
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(rollbackLog),
				ant.WithInterceptor(refuse{"ROLLBACK", refused}),
			)
			require.NoError(t, err)
			t.Cleanup(func() { rollbackDB.Close() })

			err = rollbackDB.Tx(ctx, func(*fixture.AppDB) error { return errTransaction })
			require.ErrorIs(t, err, errTransaction)
			require.ErrorIs(t, err, refused)
			require.Equal(t, []string{"BEGIN", "ROLLBACK"}, rollbackLog.statements())
			require.Zero(t, rollbackDB.DB().Stats().InUse)
		})

		t.Run("interceptor panic releases the connection", func(t *testing.T) {
			cases := []struct {
				name   string
				panics panicOn
				fail   bool
			}{
				{"before BEGIN", panicOn{sql: "BEGIN"}, false},
				{"after BEGIN", panicOn{sql: "BEGIN", after: true}, false},
				{"before COMMIT", panicOn{sql: "COMMIT"}, false},
				{"after COMMIT", panicOn{sql: "COMMIT", after: true}, false},
				{"before ROLLBACK", panicOn{sql: "ROLLBACK"}, true},
				{"after ROLLBACK", panicOn{sql: "ROLLBACK", after: true}, true},
			}

			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					panicDB, err := ant.Open[fixture.AppDB](
						ctx,
						target.Dialect,
						target.DSN,
						ant.WithInterceptor(c.panics),
					)
					require.NoError(t, err)
					t.Cleanup(func() { panicDB.Close() })

					panicked := false

					finishes(t, func() {
						defer func() { panicked = recover() != nil }()

						_ = panicDB.Tx(ctx, func(*fixture.AppDB) error {
							if c.fail {
								return errTransaction
							}

							return nil
						})
					})

					require.True(t, panicked)
					require.Zero(t, panicDB.DB().Stats().InUse)
				})
			}
		})

		t.Run("panic in a write rolls back the transaction it opened", func(t *testing.T) {
			users := func(name string) []*fixture.User {
				return []*fixture.User{
					{Name: name, Email: name + "-1@x"},
					{Name: name, Email: name + "-2@x"},
				}
			}

			writes := map[string]func(ctx context.Context, db *fixture.AppDB) error{
				"InsertMany": func(ctx context.Context, db *fixture.AppDB) error {
					_, err := db.Users.InsertMany(ctx, users("panic-many"))

					return err
				},
				"SaveChanges": func(ctx context.Context, db *fixture.AppDB) error {
					for _, user := range users("panic-save") {
						if err := ant.Add(ctx, db, user); err != nil {
							return err
						}
					}

					return db.SaveChanges(ctx)
				},
			}

			for name, write := range writes {
				t.Run(name, func(t *testing.T) {
					writeLog := &transactionLog{}
					panicDB, err := ant.Open[fixture.AppDB](
						ctx,
						target.Dialect,
						target.DSN,
						ant.WithTracking(true),
						ant.WithInterceptor(writeLog),
						ant.WithInterceptor(panicAfterInsert{}),
					)
					require.NoError(t, err)
					t.Cleanup(func() { panicDB.Close() })

					before := fixture.CountRows(t, target.DB, "users")

					live, cancel := context.WithCancel(ctx)
					defer cancel()

					require.PanicsWithValue(t, "interceptor panic", func() {
						_ = write(live, panicDB)
					})

					require.Zero(t, panicDB.DB().Stats().InUse)

					statements := writeLog.statements()
					require.Equal(t, "BEGIN", statements[0])
					require.Equal(t, "ROLLBACK", statements[len(statements)-1])
					require.Equal(t, before, fixture.CountRows(t, target.DB, "users"))
				})
			}
		})

		t.Run("panic after COMMIT keeps the commit", func(t *testing.T) {
			commits := []struct {
				name   string
				rows   int
				commit func(db *fixture.AppDB, user *fixture.User)
			}{
				{"Tx", 1, func(db *fixture.AppDB, user *fixture.User) {
					_ = db.Tx(ctx, func(tx *fixture.AppDB) error {
						return tx.Users.Insert(ctx, user)
					})
				}},
				{"Begin", 1, func(db *fixture.AppDB, user *fixture.User) {
					tx, err := ant.Begin(ctx, db)
					require.NoError(t, err)
					require.NoError(t, tx.Users.Insert(ctx, user))
					_ = tx.Commit()
				}},
				{"SaveChanges", 2, func(db *fixture.AppDB, user *fixture.User) {
					other := &fixture.User{Name: "other", Email: "other-" + user.Email}

					require.NoError(t, ant.Add(ctx, db, user))
					require.NoError(t, ant.Add(ctx, db, other))
					_ = db.SaveChanges(ctx)
				}},
			}

			for i, c := range commits {
				t.Run(c.name, func(t *testing.T) {
					commitLog := &transactionLog{}
					panicDB, err := ant.Open[fixture.AppDB](
						ctx,
						target.Dialect,
						target.DSN,
						ant.WithTracking(true),
						ant.WithInterceptor(commitLog),
						ant.WithInterceptor(panicOn{sql: "COMMIT", after: true}),
					)
					require.NoError(t, err)
					t.Cleanup(func() { panicDB.Close() })

					observed := 0

					require.NoError(t, ant.Observe(panicDB, ant.Observer[fixture.User]{
						Inserted: func(context.Context, *fixture.User) { observed++ },
					}))

					before := fixture.CountRows(t, target.DB, "users")

					user := &fixture.User{
						Name:  "kept",
						Email: fmt.Sprintf("kept-after-commit-%d@x", i),
					}

					require.PanicsWithValue(t, "interceptor panic", func() {
						c.commit(panicDB, user)
					})

					require.Equal(t, before+c.rows, fixture.CountRows(t, target.DB, "users"))
					require.NotContains(t, commitLog.statements(), "ROLLBACK")
					require.Equal(t, c.rows, observed)

					entry, err := ant.Entry(ctx, panicDB, user)
					require.NoError(t, err)
					require.Equal(t, ant.Unchanged, entry.State())
					require.Zero(t, panicDB.DB().Stats().InUse)
				})
			}
		})

		t.Run("an observer that panics after COMMIT runs once", func(t *testing.T) {
			observerDB, err := ant.Open[fixture.AppDB](ctx, target.Dialect, target.DSN)
			require.NoError(t, err)
			t.Cleanup(func() { observerDB.Close() })

			observed := 0

			require.NoError(t, ant.Observe(observerDB, ant.Observer[fixture.User]{
				Inserted: func(context.Context, *fixture.User) {
					observed++

					panic("observer panic")
				},
			}))

			require.PanicsWithValue(t, "observer panic", func() {
				_ = observerDB.Tx(ctx, func(tx *fixture.AppDB) error {
					return tx.Users.Insert(
						ctx,
						&fixture.User{Name: "once", Email: "observer-once@x"},
					)
				})
			})

			require.Equal(t, 1, observed)
		})

		t.Run("context cancelled before COMMIT does not commit", func(t *testing.T) {
			cancelCtx, cancel := context.WithCancel(ctx)
			defer cancel()

			cancelDB, err := ant.Open[fixture.AppDB](
				ctx,
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(cancelOn{"COMMIT", cancel}),
			)
			require.NoError(t, err)
			t.Cleanup(func() { cancelDB.Close() })

			before := fixture.CountRows(t, target.DB, "users")

			err = cancelDB.Tx(cancelCtx, func(tx *fixture.AppDB) error {
				return tx.Users.Insert(
					cancelCtx,
					&fixture.User{Name: "gone", Email: "cancelled-commit@x"},
				)
			})
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, before, fixture.CountRows(t, target.DB, "users"))
			require.Zero(t, cancelDB.DB().Stats().InUse)
		})

		t.Run("refused rollback after cancellation", func(t *testing.T) {
			refused := errors.New("rollback refused")
			rollbackLog := &transactionLog{}
			rollbackDB, err := ant.Open[fixture.AppDB](
				ctx,
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(rollbackLog),
				ant.WithInterceptor(refuse{"ROLLBACK", refused}),
			)
			require.NoError(t, err)
			t.Cleanup(func() { rollbackDB.Close() })

			cancelCtx, cancel := context.WithCancel(ctx)
			tx, err := ant.Begin(cancelCtx, rollbackDB)
			require.NoError(t, err)
			rollbackLog.reset()

			cancel()
			require.NoError(t, tx.Rollback())
			require.Equal(t, []string{"ROLLBACK"}, rollbackLog.statements())

			outcomes := rollbackLog.results()
			require.Len(t, outcomes, 1)
			require.ErrorIs(t, outcomes[0].Err, refused)
			require.Zero(t, rollbackDB.DB().Stats().InUse)
		})

		t.Run("Tx panic", func(t *testing.T) {
			log.reset()

			require.PanicsWithValue(t, "stop", func() {
				_ = db.Tx(ctx, func(*fixture.AppDB) error { panic("stop") })
			})

			require.Equal(t, []string{"BEGIN", "ROLLBACK"}, log.statements())
		})

		t.Run("Attempts", func(t *testing.T) {
			log.reset()

			runs := 0

			require.NoError(t, db.Tx(
				ctx,
				func(*fixture.AppDB) error {
					runs++
					if runs == 1 {
						return retryableTransaction{}
					}

					return nil
				},
				ant.Attempts(2),
			))

			require.Equal(t, 2, runs)

			require.Equal(
				t,
				[]string{"BEGIN", "ROLLBACK", "BEGIN", "COMMIT"},
				log.statements(),
			)
		})

		t.Run("Begin commit", func(t *testing.T) {
			log.reset()

			tx, err := ant.Begin(ctx, db)
			require.NoError(t, err)
			require.NoError(t, tx.Commit())
			require.Equal(t, []string{"BEGIN", "COMMIT"}, log.statements())
		})

		t.Run("Begin rollback", func(t *testing.T) {
			log.reset()

			tx, err := ant.Begin(ctx, db)
			require.NoError(t, err)
			require.NoError(t, tx.Rollback())
			require.Equal(t, []string{"BEGIN", "ROLLBACK"}, log.statements())
		})

		t.Run("Begin passes its context to the boundary", func(t *testing.T) {
			requests := &requestLog{requests: map[string]any{}}
			requestDB, err := ant.Open[fixture.AppDB](
				ctx,
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(requests),
			)
			require.NoError(t, err)
			t.Cleanup(func() { requestDB.Close() })

			requestCtx := context.WithValue(ctx, requestKey{}, "req-1")

			committed, err := ant.Begin(requestCtx, requestDB)
			require.NoError(t, err)
			require.NoError(t, committed.Commit())

			rolledBack, err := ant.Begin(requestCtx, requestDB)
			require.NoError(t, err)
			require.NoError(t, rolledBack.Rollback())

			require.Equal(
				t,
				map[string]any{
					"BEGIN":    "req-1",
					"COMMIT":   "req-1",
					"ROLLBACK": "req-1",
				},
				requests.requests,
			)
		})

		for name, cancelled := range map[string]bool{
			"a nested Begin passes its context to its savepoint":                  false,
			"a nested Begin passes a cancelled context's values to its savepoint": true,
		} {
			t.Run(name, func(t *testing.T) {
				requests := &requestLog{requests: map[string]any{}}
				requestDB, err := ant.Open[fixture.AppDB](
					ctx,
					target.Dialect,
					target.DSN,
					ant.WithInterceptor(requests),
				)
				require.NoError(t, err)
				t.Cleanup(func() { requestDB.Close() })

				outer, err := ant.Begin(context.WithValue(ctx, requestKey{}, "req-1"), requestDB)
				require.NoError(t, err)
				t.Cleanup(func() { _ = outer.Rollback() })

				nestedCtx, cancel := context.WithCancel(
					context.WithValue(ctx, requestKey{}, "req-2"),
				)
				defer cancel()

				released, err := ant.Begin(nestedCtx, outer)
				require.NoError(t, err)

				if cancelled {
					cancel()
				}

				require.NoError(t, released.Commit())

				returnedCtx, cancelReturned := context.WithCancel(
					context.WithValue(ctx, requestKey{}, "req-3"),
				)
				defer cancelReturned()

				returned, err := ant.Begin(returnedCtx, outer)
				require.NoError(t, err)

				if cancelled {
					cancelReturned()
				}

				require.NoError(t, returned.Rollback())
				require.NoError(t, outer.Commit())

				save, back, release := dialect.SyntaxOf(target.Dialect).SavepointCommands()

				expected := map[string]any{
					"BEGIN":           "req-1",
					save + "ant_sp_1": "req-2",
					save + "ant_sp_2": "req-3",
					back + "ant_sp_2": "req-3",
					"COMMIT":          "req-1",
				}

				if release != "" {
					expected[release+"ant_sp_1"] = "req-2"
				}

				require.Equal(t, expected, requests.requests)
			})
		}

		t.Run("nested Tx is only a savepoint", func(t *testing.T) {
			log.reset()

			require.NoError(t, db.Tx(ctx, func(tx *fixture.AppDB) error {
				return tx.Tx(ctx, func(*fixture.AppDB) error { return nil })
			}))

			statements := log.statements()
			require.Equal(t, "BEGIN", statements[0])
			require.Equal(t, "COMMIT", statements[len(statements)-1])

			if target.Name == "sqlserver" {
				require.Equal(
					t,
					[]string{"BEGIN", "SAVE TRANSACTION ant_sp_1", "COMMIT"},
					statements,
				)
			} else {
				require.Len(t, statements, 4)
				require.Contains(t, statements[1], "SAVEPOINT")
				require.Contains(t, statements[2], "RELEASE")
			}
		})

		t.Run("automatic transaction", func(t *testing.T) {
			log.reset()
			require.NoError(t, ant.Add(ctx, db, &fixture.User{Name: "one", Email: "one@x"}))
			require.NoError(t, ant.Add(ctx, db, &fixture.User{Name: "two", Email: "two@x"}))
			require.NoError(t, db.SaveChanges(ctx))

			statements := log.statements()
			require.NotEmpty(t, statements)
			require.Equal(t, "BEGIN", statements[0])
			require.Equal(t, "COMMIT", statements[len(statements)-1])
		})

		t.Run("UseTx owns no outer boundary", func(t *testing.T) {
			raw, err := target.DB.BeginTx(ctx, nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = raw.Rollback() })

			external, err := ant.UseTx(db, raw)
			require.NoError(t, err)
			log.reset()
			require.NoError(t, external.Tx(ctx, func(*fixture.AppDB) error { return nil }))

			for _, statement := range log.statements() {
				require.NotEqual(t, "BEGIN", statement)
				require.NotEqual(t, "COMMIT", statement)
				require.NotEqual(t, "ROLLBACK", statement)
			}

			require.NoError(t, raw.Rollback())
		})

		t.Run("Commit on UseTx owns no outer boundary", func(t *testing.T) {
			raw, err := target.DB.BeginTx(ctx, nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = raw.Rollback() })

			external, err := ant.UseTx(db, raw)
			require.NoError(t, err)
			log.reset()

			require.NoError(t, external.Commit())
			require.Empty(t, log.statements())
		})

		t.Run("context cancellation rolls back once", func(t *testing.T) {
			cancelCtx, cancel := context.WithCancel(ctx)
			tx, err := ant.Begin(cancelCtx, db)
			require.NoError(t, err)
			log.reset()

			cancel()
			require.NoError(t, tx.Rollback())
			require.Equal(t, []string{"ROLLBACK"}, log.statements())
		})

		t.Run("context cancellation before Commit rolls back once", func(t *testing.T) {
			cancelCtx, cancel := context.WithCancel(ctx)
			tx, err := ant.Begin(cancelCtx, db)
			require.NoError(t, err)
			log.reset()

			cancel()
			require.ErrorIs(t, tx.Commit(), context.Canceled)
			require.Equal(t, []string{"ROLLBACK"}, log.statements())
		})

		t.Run("context cancellation inside Tx rolls back once", func(t *testing.T) {
			for _, result := range []error{nil, errTransaction} {
				cancelCtx, cancel := context.WithCancel(ctx)

				log.reset()

				err := db.Tx(cancelCtx, func(*fixture.AppDB) error {
					cancel()

					return result
				})
				require.Error(t, err)
				require.Equal(t, []string{"BEGIN", "ROLLBACK"}, log.statements())
			}
		})
	})
}

// A deferred constraint makes PostgreSQL report the violation from Commit,
// not an earlier statement. The COMMIT outcome carries that driver error.
func TestTransactionInterceptorSeesFailedCommit(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		_, err := target.DB.ExecContext(
			ctx,
			"ALTER TABLE users ADD CONSTRAINT users_age_deferred UNIQUE (age) DEFERRABLE INITIALLY DEFERRED",
		)
		require.NoError(t, err)

		log := &transactionLog{}
		db, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(log),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		err = db.Tx(ctx, func(tx *fixture.AppDB) error {
			if err := tx.Users.Insert(
				ctx,
				&fixture.User{Name: "one", Email: "one@x", Age: 1},
			); err != nil {
				return err
			}

			return tx.Users.Insert(
				ctx,
				&fixture.User{Name: "two", Email: "two@x", Age: 1},
			)
		})
		require.Error(t, err)
		require.True(t, ant.IsUniqueViolation(err))
		require.Equal(t, "COMMIT", ant.FailedSQL(err))

		statements := log.statements()
		require.Equal(t, "BEGIN", statements[0])
		require.Equal(t, "COMMIT", statements[len(statements)-1])

		outcomes := log.results()
		require.Len(t, outcomes, len(statements))
		require.Error(t, outcomes[len(outcomes)-1].Err)
		require.True(t, ant.IsUniqueViolation(outcomes[len(outcomes)-1].Err))
	})
}

// closingConnector is a driver that does what pgx does when a statement's
// context ends: it closes the connection, and the ROLLBACK of the transaction
// that ran on it then fails with "conn closed". A rollbackErr set is what its
// ROLLBACK fails with on a connection still open, as a driver that refuses it.
type closingConnector struct{ rollbackErr error }

func (c *closingConnector) Connect(context.Context) (driver.Conn, error) {
	return &closingConn{rollbackErr: c.rollbackErr}, nil
}

func (*closingConnector) Driver() driver.Driver { return closingDriver{} }

type closingDriver struct{}

func (closingDriver) Open(string) (driver.Conn, error) { return nil, driver.ErrBadConn }

type closingConn struct {
	closed      atomic.Bool
	rollbackErr error
}

func (*closingConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }

func (*closingConn) Close() error { return nil }

func (c *closingConn) Begin() (driver.Tx, error) { return closingTx{c}, nil }

func (c *closingConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return closingTx{c}, nil
}

func (*closingConn) ExecContext(
	context.Context,
	string,
	[]driver.NamedValue,
) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}

// QueryContext runs until ctx ends, as a statement the database is slow to
// answer, and closes the connection then.
func (c *closingConn) QueryContext(
	ctx context.Context,
	_ string,
	_ []driver.NamedValue,
) (driver.Rows, error) {
	<-ctx.Done()

	c.closed.Store(true)

	return nil, ctx.Err()
}

type closingTx struct{ conn *closingConn }

func (closingTx) Commit() error { return nil }

func (t closingTx) Rollback() error {
	if t.conn.closed.Load() {
		return errors.New("conn closed")
	}

	return t.conn.rollbackErr
}

// outcomeLog records what each statement ended in, by its SQL: the rollback
// that follows an ended context reports from another goroutine, so its outcome
// does not always come last.
type outcomeLog struct {
	mu       sync.Mutex
	commands []string
	outcomes map[string]ant.Outcome
}

func (l *outcomeLog) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.commands = append(l.commands, s.SQL)

	return ctx, nil
}

func (l *outcomeLog) After(_ context.Context, s *ant.Statement, o ant.Outcome) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.outcomes[s.SQL] = o
}

func (l *outcomeLog) outcome(sql string) ant.Outcome {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.outcomes[sql]
}

// A transaction whose context ends in a statement is rolled back, and the
// driver closes the connection it ran on. Interceptors see that ROLLBACK as a
// rollback, not as a statement that failed on the closed connection, or a count
// of errors counts the transaction twice (#571).
func TestTransactionInterceptorRollbackAfterContextEndsInStatement(t *testing.T) {
	log := &outcomeLog{outcomes: map[string]ant.Outcome{}}
	pool := sql.OpenDB(&closingConnector{})

	t.Cleanup(func() { pool.Close() })

	db, err := ant.Wrap[fixture.AppDB](
		postgres.Dialect,
		pool,
		ant.WithInterceptor(log),
	)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()

	const slow = "SELECT 1"

	err = db.Tx(ctx, func(tx *fixture.AppDB) error {
		_, err := ant.Raw[int](tx, slow).All(ctx)

		return err
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	require.Equal(t, []string{"BEGIN", slow, "ROLLBACK"}, log.commands)
	require.ErrorIs(t, log.outcome(slow).Err, context.DeadlineExceeded)

	require.NoError(
		t,
		log.outcome("ROLLBACK").Err,
		"a closed connection took the transaction with it, so its ROLLBACK did not fail",
	)

	require.Zero(t, pool.Stats().InUse)
}

var errDriverRollback = errors.New("rollback refused by the driver")

// Only the ROLLBACK of a context that has ended is reported as clean (#571).
// While the context is live, the driver's ROLLBACK error is the ROLLBACK's
// outcome, and Rollback returns it.
func TestTransactionInterceptorSeesDriverRollbackError(t *testing.T) {
	log := &outcomeLog{outcomes: map[string]ant.Outcome{}}
	pool := sql.OpenDB(&closingConnector{rollbackErr: errDriverRollback})

	t.Cleanup(func() { pool.Close() })

	db, err := ant.Wrap[fixture.AppDB](
		postgres.Dialect,
		pool,
		ant.WithInterceptor(log),
	)
	require.NoError(t, err)

	tx, err := ant.Begin(t.Context(), db)
	require.NoError(t, err)

	require.ErrorIs(t, tx.Rollback(), errDriverRollback)
	require.Equal(t, []string{"BEGIN", "ROLLBACK"}, log.commands)
	require.ErrorIs(t, log.outcome("ROLLBACK").Err, errDriverRollback)
	require.Zero(t, pool.Stats().InUse)
}

// A transaction from Begin whose context ends in a statement ends the same
// way: the rollback that follows the context is the only ROLLBACK interceptors
// see, it is clean, and the user's Rollback returns nil, as for a transaction
// that is already over (#571).
func TestTransactionInterceptorBeginRollbackAfterContextEndsInStatement(t *testing.T) {
	log := &outcomeLog{outcomes: map[string]ant.Outcome{}}
	pool := sql.OpenDB(&closingConnector{})

	t.Cleanup(func() { pool.Close() })

	db, err := ant.Wrap[fixture.AppDB](
		postgres.Dialect,
		pool,
		ant.WithInterceptor(log),
	)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()

	tx, err := ant.Begin(ctx, db)
	require.NoError(t, err)

	const slow = "SELECT 1"

	_, err = ant.Raw[int](tx, slow).All(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	require.NoError(t, tx.Rollback())
	require.Equal(t, []string{"BEGIN", slow, "ROLLBACK"}, log.commands)
	require.ErrorIs(t, log.outcome(slow).Err, context.DeadlineExceeded)
	require.NoError(t, log.outcome("ROLLBACK").Err)
	require.Zero(t, pool.Stats().InUse)
}

// Signup's AfterInsert puts each upsert of it in a transaction of its own.
type Signup struct {
	ID    int64
	Email string `ant:"unique"`
}

func (*Signup) AfterInsert(context.Context) error { return nil }

var Signups = ant.Fields[Signup]()

// SignupDB holds the signups table.
type SignupDB struct {
	ant.Context
	Signups ant.Table[Signup]
}

// A panic in After(COMMIT) of the transaction a write of a hooked model opens
// keeps the write's tracker changes, as it does for Tx (decision 226, #606).
func TestTransactionInterceptorPanicAfterHookedCommit(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		plain, err := ant.Open[SignupDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		require.NoError(t, plain.EnsureCreated(ctx))
		require.NoError(t, plain.Close())

		saved := 0

		db, err := ant.Open[SignupDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithInterceptor(panicOn{sql: "COMMIT", after: true}),
			ant.WithEvents(ant.Events{Saved: func(context.Context, []ant.Change) { saved++ }}),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		upsert := func(signup *Signup) {
			_, _ = db.Signups.Upsert(ctx, signup, ant.OnConflict(&Signups.Email).DoNothing())
		}

		writes := []struct {
			name  string
			needs dialect.Feature
			saved int
			write func(signup *Signup)
		}{
			{"Upsert", dialect.OnConflict, 0, upsert},
			{"Upsert of a tracked entity", dialect.OnConflict, 0, func(signup *Signup) {
				require.NoError(t, ant.Add(ctx, db, signup))
				upsert(signup)
			}},
			{"SaveChanges", "", 1, func(signup *Signup) {
				require.NoError(t, ant.Add(ctx, db, signup))
				_ = db.SaveChanges(ctx)
			}},
		}

		for i, w := range writes {
			t.Run(w.name, func(t *testing.T) {
				if w.needs != "" && !fixture.Has(target, w.needs) {
					t.Skip("needs", w.needs)
				}

				signup := &Signup{Email: fmt.Sprintf("kept-%d@x", i)}
				before := fixture.CountRows(t, target.DB, "signups")
				saved = 0

				require.PanicsWithValue(t, "interceptor panic", func() { w.write(signup) })
				require.Equal(t, before+1, fixture.CountRows(t, target.DB, "signups"))

				entry, err := ant.Entry(ctx, db, signup)
				require.NoError(t, err)
				require.Equal(t, ant.Unchanged, entry.State())
				require.Equal(t, w.saved, saved)
				require.Zero(t, db.DB().Stats().InUse)
			})
		}
	})
}
