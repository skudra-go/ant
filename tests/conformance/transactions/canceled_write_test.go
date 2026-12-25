package transactions

import (
	"bytes"
	"context"
	"database/sql"
	"net"
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
)

type stock struct {
	ID   int64
	Name string
	Qty  int
	Bins []bin
}

type bin struct {
	ID        int64
	Name      string
	DeletedAt ant.DeletedAt
}

func (stock) Configure(b *ant.ModelBuilder[stock]) {
	b.ManyToMany(&stocks.Bins).Through("stock_bins").PivotColumns("stock_id", "bin_id")
}

var (
	stocks = ant.Fields[stock]()
	bins   = ant.Fields[bin]()
)

type stockDB struct {
	ant.Context
	Stocks ant.Table[stock]
	Bins   ant.Table[bin]
}

// slowly makes each write of a row of table take longer than a write is given.
func slowly(t *testing.T, target testdb.Target, table string) {
	t.Helper()

	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		_, err := target.DB.ExecContext(
			t.Context(),
			"CREATE TRIGGER slow_"+table+"_"+event+" BEFORE "+event+" ON "+table+
				" FOR EACH ROW SET @slept = SLEEP(1)",
		)
		require.NoError(t, err)
	}
}

// With WithRollbackOnCancel, a write whose context ends while it runs is not
// stored, however it is made. Without it the server finishes a write that is one
// statement, which is what the option is for (#686). InsertMany and an Upsert
// that reads its row back have a transaction either way.
func TestCanceledWriteIsRolledBack(t *testing.T) {
	writes := map[string]func(ctx context.Context, db *stockDB, s *stock, b *bin) error{
		"Update": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			_, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).Update(ctx, ant.Set(&stocks.Qty, 7))

			return err
		},
		"UpdateMany": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			_, err := db.Stocks.UpdateMany(
				ctx,
				[]*stock{{ID: s.ID, Name: s.Name, Qty: 7}},
				ant.F(&stocks.Qty),
			)

			return err
		},
		"SaveChanges": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			session := ant.Session(db)

			loaded, err := session.Stocks.Find(context.WithoutCancel(ctx), s.ID)
			if err != nil {
				return err
			}

			loaded.Qty = 7

			return session.SaveChanges(ctx)
		},
		"Insert": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			return db.Stocks.Insert(ctx, &stock{Name: "new " + s.Name})
		},
		"Delete": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			_, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).Delete(ctx)

			return err
		},
		"DeleteByID": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			return db.Stocks.DeleteByID(ctx, s.ID)
		},
		"DeleteReturning": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			_, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).DeleteReturning(ctx)

			return err
		},
		"ForceDelete": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			_, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).ForceDelete(ctx)

			return err
		},
		"soft Delete": func(ctx context.Context, db *stockDB, _ *stock, b *bin) error {
			_, err := db.Bins.Where(ant.Eq(&bins.ID, b.ID)).Delete(ctx)

			return err
		},
		"Restore": func(ctx context.Context, db *stockDB, _ *stock, b *bin) error {
			_, err := db.Bins.Where(ant.Eq(&bins.ID, b.ID)).Restore(ctx)

			return err
		},
		"Upsert": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			_, err := db.Stocks.Upsert(
				ctx,
				&stock{ID: s.ID, Name: s.Name, Qty: 7},
				ant.OnConflict(&stocks.ID).DoUpdate(ant.F(&stocks.Qty)),
			)

			return err
		},
		"InsertMany": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			_, err := db.Stocks.InsertMany(ctx, []*stock{{Name: "new " + s.Name}})

			return err
		},
		"InsertFrom": func(ctx context.Context, db *stockDB, _ *stock, b *bin) error {
			_, err := db.Stocks.InsertFrom(ctx, ant.Project[stock](
				db.Bins.Where(ant.Eq(&bins.ID, b.ID)),
				ant.IntoExpr(&stocks.Name, ant.Func[string]("CONCAT", "new ", ant.Col(&bins.Name))),
				ant.IntoExpr(&stocks.Qty, ant.Func[int]("LENGTH", ant.Col(&bins.Name))),
			))

			return err
		},
		"FirstOrCreate": func(ctx context.Context, db *stockDB, s *stock, _ *bin) error {
			name := "new " + s.Name
			_, _, err := db.Stocks.FirstOrCreate(
				ctx,
				&stock{Name: name},
				ant.Eq(&stocks.Name, name),
			)

			return err
		},
		"Link": func(ctx context.Context, db *stockDB, s *stock, b *bin) error {
			return ant.Link(ctx, db, s, &stocks.Bins, b)
		},
		"Unlink": func(ctx context.Context, db *stockDB, s *stock, b *bin) error {
			return ant.Unlink(ctx, db, s, &stocks.Bins, b)
		},
	}

	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		plain, err := ant.Open[stockDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = plain.Close() })
		require.NoError(t, plain.EnsureCreated(ctx))

		safe, err := ant.Open[stockDB](ctx, target.Dialect, target.DSN, ant.WithRollbackOnCancel())
		require.NoError(t, err)
		t.Cleanup(func() { _ = safe.Close() })

		type row struct {
			s *stock
			b *bin
		}

		rows := map[string]row{}

		for name := range writes {
			for _, mode := range []string{"plain", "safe"} {
				r := row{&stock{Name: name + mode, Qty: 1}, &bin{Name: name + mode}}
				require.NoError(t, plain.Stocks.Insert(ctx, r.s))
				require.NoError(t, plain.Bins.Insert(ctx, r.b))

				if name != "Link" {
					require.NoError(t, ant.Link(ctx, plain, r.s, &stocks.Bins, r.b))
				}

				if name == "Restore" {
					_, err := plain.Bins.Where(ant.Eq(&bins.ID, r.b.ID)).Delete(ctx)
					require.NoError(t, err)
				}

				rows[name+mode] = r
			}
		}

		slowly(t, target, "stocks")
		slowly(t, target, "stock_bins")
		slowly(t, target, "bins")

		// stored is everything a write here can change.
		stored := func(t *testing.T, r row) []int64 {
			t.Helper()

			kept, err := plain.Stocks.Where(ant.Eq(&stocks.ID, r.s.ID), ant.Eq(&stocks.Qty, 1)).
				Count(ctx)
			require.NoError(t, err)

			added, err := plain.Stocks.Where(ant.Eq(&stocks.Name, "new "+r.s.Name)).Count(ctx)
			require.NoError(t, err)

			linked, err := plain.Stocks.Where(ant.Eq(&stocks.ID, r.s.ID), ant.Has(&stocks.Bins)).
				Count(ctx)
			require.NoError(t, err)

			return []int64{kept, added, linked}
		}

		// finished reports whether the server is done with every write.
		finished := func() bool {
			var running int

			err := target.DB.QueryRowContext(
				ctx,
				"SELECT COUNT(*) FROM information_schema.processlist WHERE db = DATABASE()"+
					" AND command <> 'Sleep' AND info NOT LIKE 'SELECT%'",
			).Scan(&running)

			return err == nil && running == 0
		}

		for name, write := range writes {
			if name == "DeleteReturning" &&
				!dialect.Supports(target.Dialect, dialect.ReturningDelete) {
				continue
			}

			for mode, db := range map[string]*stockDB{"plain": plain, "safe": safe} {
				t.Run(name+" "+mode, func(t *testing.T) {
					t.Parallel()

					r := rows[name+mode]

					before := stored(t, r)

					short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
					defer cancel()

					require.ErrorIs(t, write(short, db, r.s, r.b), context.DeadlineExceeded)

					require.Eventually(t, finished, time.Minute, 20*time.Millisecond)

					if mode == "safe" || name == "InsertMany" || name == "Upsert" {
						require.Equal(t, before, stored(t, r))
					} else {
						require.NotEqual(
							t,
							before,
							stored(t, r),
							"the server finishes the statement",
						)
					}
				})
			}
		}
	})
}

// openSafe opens a context that rolls canceled writes back, with a table for
// each model.
func openSafe(t *testing.T, target testdb.Target, options ...ant.Option) *stockDB {
	t.Helper()

	db, err := ant.Open[stockDB](
		t.Context(),
		target.Dialect,
		target.DSN,
		append(options, ant.WithRollbackOnCancel())...,
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

// quantity reads a row's Qty on a connection of its own.
func quantity(t *testing.T, target testdb.Target, id int64) int {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var qty int

	require.NoError(
		t,
		target.DB.QueryRowContext(ctx, "SELECT qty FROM stocks WHERE id = ?", id).Scan(&qty),
	)

	return qty
}

// onStatement calls before or after for the statements that start with prefix.
type onStatement struct {
	prefix        string
	before, after func()
}

func (o onStatement) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if o.before != nil && strings.HasPrefix(s.SQL, o.prefix) {
		o.before()
	}

	return ctx, nil
}

func (o onStatement) After(_ context.Context, s *ant.Statement, _ ant.Outcome) {
	if o.after != nil && strings.HasPrefix(s.SQL, o.prefix) {
		o.after()
	}
}

// A panic during a write rolls back the transaction the option gave it, and
// gives its connection back while the write's context is still live.
func TestPanicInACancelableWriteRollsBack(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		db := openSafe(t, target, ant.WithInterceptor(onStatement{
			prefix: "UPDATE",
			after:  func() { panic("interceptor panic") },
		}))
		db.DB().SetMaxOpenConns(1)

		s := &stock{Name: "kept", Qty: 1}
		require.NoError(t, db.Stocks.Insert(ctx, s))

		require.PanicsWithValue(t, "interceptor panic", func() {
			_, _ = db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).Update(ctx, ant.Set(&stocks.Qty, 7))
		})

		require.Zero(t, db.DB().Stats().InUse)

		short, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()

		require.NoError(t, db.DB().PingContext(short))
		require.Equal(t, 1, quantity(t, target, s.ID))
	})
}

// A context that ends before COMMIT is sent undoes the write, and a session
// keeps the change to save again.
func TestCancelBeforeCommitRollsBack(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		cancel := func() {}
		db := openSafe(t, target, ant.WithInterceptor(onStatement{
			prefix: "COMMIT",
			before: func() { cancel() },
		}))

		s := &stock{Name: "kept", Qty: 1}
		require.NoError(t, db.Stocks.Insert(context.Background(), s))

		t.Run("Update", func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			cancel = stop

			_, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).Update(ctx, ant.Set(&stocks.Qty, 7))
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, 1, quantity(t, target, s.ID))
		})

		t.Run("SaveChanges with only a delete", func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			cancel = stop
			session := ant.Session(db)

			loaded, err := session.Stocks.Find(t.Context(), s.ID)
			require.NoError(t, err)
			require.NoError(t, ant.Remove(ctx, session, loaded))

			require.ErrorIs(t, session.SaveChanges(ctx), context.Canceled)
			require.Equal(t, 1, quantity(t, target, s.ID))

			cancel = func() {}

			require.NoError(t, session.SaveChanges(t.Context()))

			exists, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).Exists(t.Context())
			require.NoError(t, err)
			require.False(t, exists)
		})
	})
}

// commitWatcher is a connection that calls sent once it has sent a COMMIT.
type commitWatcher struct {
	net.Conn
	sent func()
}

func (c commitWatcher) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)

	if bytes.HasSuffix(b, []byte("COMMIT")) {
		c.sent()
	}

	return n, err
}

// A context that ends once COMMIT is sent does not undo the write: the driver
// waits for the answer, and the write reports what the server did.
func TestCancelAfterCommitIsSentKeepsTheWrite(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		s := &stock{Name: "changed", Qty: 1}
		require.NoError(t, openSafe(t, target).Stocks.Insert(t.Context(), s))

		config, err := mysqldriver.ParseDSN(target.DSN)
		require.NoError(t, err)

		config.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := new(net.Dialer).DialContext(ctx, network, addr)

			return commitWatcher{conn, cancel}, err
		}

		connector, err := mysqldriver.NewConnector(config)
		require.NoError(t, err)

		pool := sql.OpenDB(connector)

		t.Cleanup(func() { _ = pool.Close() })

		db, err := ant.Wrap[stockDB](target.Dialect, pool, ant.WithRollbackOnCancel())
		require.NoError(t, err)

		n, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).Update(ctx, ant.Set(&stocks.Qty, 7))
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		require.ErrorIs(t, ctx.Err(), context.Canceled)
		require.Equal(t, 7, quantity(t, target, s.ID))
	})
}

// Prune commits each batch, so a context that ends in a later one leaves the
// earlier ones deleted, and Prune returns how many went.
func TestCanceledPruneKeepsItsEarlierBatches(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		old := make([]*stock, 1001)
		for i := range old {
			old[i] = &stock{Name: "old"}
		}

		_, err := openSafe(t, target).Stocks.InsertMany(t.Context(), old)
		require.NoError(t, err)

		commits := 0
		db := openSafe(t, target, ant.WithInterceptor(onStatement{
			prefix: "COMMIT",
			before: func() {
				commits++

				if commits == 2 {
					cancel()
				}
			},
		}))

		commits = 0

		n, err := db.Stocks.Prune(ctx, ant.Eq(&stocks.Name, "old"))
		require.ErrorIs(t, err, context.Canceled)
		require.EqualValues(t, 1000, n)

		left, err := db.Stocks.Count(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 1, left)
	})
}

// The transaction the option opens commits one begun with raw SQL on the same
// connection, which ant cannot see. One passed to UseTx is joined instead.
func TestRollbackOnCancelInACallersTransaction(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		db := openSafe(t, target)

		s := &stock{Name: "row", Qty: 1}
		require.NoError(t, db.Stocks.Insert(ctx, s))

		update := func(db *stockDB, qty int) {
			_, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).
				Update(ctx, ant.Set(&stocks.Qty, qty))
			require.NoError(t, err)
		}

		tx, err := db.DB().BeginTx(ctx, nil)
		require.NoError(t, err)

		joined, err := ant.UseTx(db, tx)
		require.NoError(t, err)

		_, err = tx.ExecContext(ctx, "INSERT INTO stocks (name, qty) VALUES ('joined', 1)")
		require.NoError(t, err)

		update(joined, 5)
		require.NoError(t, tx.Rollback())
		require.Equal(t, 1, quantity(t, target, s.ID))

		undone, err := db.Stocks.Where(ant.Eq(&stocks.Name, "joined")).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, undone)

		conn, err := db.DB().Conn(ctx)
		require.NoError(t, err)

		defer func() { _ = conn.Close() }()

		_, err = conn.ExecContext(ctx, "START TRANSACTION")
		require.NoError(t, err)
		_, err = conn.ExecContext(ctx, "INSERT INTO stocks (name, qty) VALUES ('raw', 1)")
		require.NoError(t, err)

		onConn, err := ant.UseConn(db, conn)
		require.NoError(t, err)

		update(onConn, 7)

		_, err = conn.ExecContext(ctx, "ROLLBACK")
		require.NoError(t, err)

		raw, err := db.Stocks.Where(ant.Eq(&stocks.Name, "raw")).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, raw)
	})
}

// A write that returns rows returns them from the transaction the option gives
// it, and stores what it did.
func TestRollbackOnCancelReturnsRows(t *testing.T) {
	testdb.ForOnly(t, []string{"mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		db := openSafe(t, target)

		s := &stock{Name: "gone", Qty: 3}
		require.NoError(t, db.Stocks.Insert(ctx, s))

		gone, err := db.Stocks.Where(ant.Eq(&stocks.ID, s.ID)).DeleteReturning(ctx)
		require.NoError(t, err)
		require.Len(t, gone, 1)
		require.Equal(t, "gone", gone[0].Name)

		left, err := db.Stocks.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, left)
	})
}
