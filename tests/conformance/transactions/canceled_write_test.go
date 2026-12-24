package transactions

import (
	"context"
	"testing"
	"time"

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
