package transactions

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceSavepoints(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		err := app.Tx(ctx, func(tx *fixture.AppDB) error {
			require.NoError(t, tx.Users.Insert(ctx, &fixture.User{Name: "kept", Email: "kept@x"}))

			inner := tx.Tx(ctx, func(nested *fixture.AppDB) error {
				require.NoError(
					t,
					nested.Users.Insert(ctx, &fixture.User{Name: "undone", Email: "undone@x"}),
				)

				return sql.ErrNoRows
			})
			require.ErrorIs(t, inner, sql.ErrNoRows)

			return tx.Users.Insert(ctx, &fixture.User{Name: "after", Email: "after@x"})
		})
		require.NoError(t, err)
		found, err := app.Users.OrderBy(&fixture.Users.Name).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"after", "kept"}, fixture.Names(found))
	})
}

// ReadOnly on a nested Tx holds on a database that can change it inside a
// transaction, and is refused on one that cannot, rather than dropped.
func TestConformanceNestedReadOnly(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		err := app.Tx(ctx, func(tx *fixture.AppDB) error {
			return tx.Tx(
				ctx,
				func(nested *fixture.AppDB) error {
					return nested.Users.Insert(
						ctx,
						&fixture.User{Name: "nested", Email: "nested@x"},
					)
				},
				ant.ReadOnly(),
			)
		})

		if fixture.Has(target, dialect.ReadOnlyInTx) {
			require.ErrorContains(t, err, "read-only")
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
			require.ErrorContains(t, err, target.Dialect.Name())
		}

		found, err := app.Users.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, found, "nothing was written")
	})
}

// openPanicking opens the app with interceptors that panic when the pointed-to
// functions say so: before or after a statement with the prefix runs.
func openPanicking(t *testing.T, target testdb.Target, on ...onStatement) *fixture.AppDB {
	t.Helper()

	options := []ant.Option{ant.WithTracking(true)}

	for _, o := range on {
		options = append(options, ant.WithInterceptor(o))
	}

	app, err := ant.Open[fixture.AppDB](t.Context(), target.Dialect, target.DSN, options...)
	require.NoError(t, err)
	t.Cleanup(func() { app.Close() })

	return app
}

// A write or a nested Tx that panics inside a transaction leaves none of its
// work, as one that fails does, so a caller that recovers can go on and commit
// (#779).
func TestPanicInSavepointRollsBack(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		armed := false

		app := openPanicking(t, target, onStatement{
			prefix: "INSERT",
			after: func() {
				if armed {
					armed = false

					panic("interceptor panic")
				}
			},
		})

		user := func(name string) *fixture.User {
			return &fixture.User{Name: name, Email: name + "@x"}
		}

		for _, tt := range []struct {
			name string
			run  func(tx *fixture.AppDB) error
		}{
			{"InsertMany", func(tx *fixture.AppDB) error {
				armed = true
				_, err := tx.Users.InsertMany(ctx, []*fixture.User{user("half"), user("done")})

				return err
			}},
			{"nested Tx", func(tx *fixture.AppDB) error {
				return tx.Tx(ctx, func(nested *fixture.AppDB) error {
					require.NoError(t, nested.Users.Insert(ctx, user("half")))

					panic("interceptor panic")
				})
			}},
			{"SaveChanges", func(tx *fixture.AppDB) error {
				require.NoError(t, ant.Add(ctx, tx, user("half")))

				armed = true

				return tx.SaveChanges(ctx)
			}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				require.NoError(t, app.Tx(ctx, func(tx *fixture.AppDB) error {
					require.NoError(t, tx.Users.Insert(ctx, user("before "+tt.name)))
					require.PanicsWithValue(t, "interceptor panic", func() { _ = tt.run(tx) })

					return tx.Users.Insert(ctx, user("after "+tt.name))
				}))

				found, err := app.Users.OrderBy(&fixture.Users.ID).All(ctx)
				require.NoError(t, err)

				require.Equal(
					t,
					[]string{"before " + tt.name, "after " + tt.name},
					fixture.Names(found),
				)

				_, err = app.Users.AllRows().Delete(ctx)
				require.NoError(t, err)
			})
		}
	})
}

// If returning to the savepoint, or releasing it, panics as well, the
// transaction may hold half of the write, so it does not commit (#779).
func TestPanicEndingSavepointEndsTx(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		for _, tt := range []struct {
			name     string
			prefixes []string
			skip     bool
		}{
			{"rollback", []string{"INSERT", "ROLLBACK T"}, false},
			{"release", []string{"RELEASE"}, target.Name == "sqlserver"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				if tt.skip {
					t.Skip("the database has no RELEASE")
				}

				ctx := t.Context()
				armed := false

				var on []onStatement

				for _, prefix := range tt.prefixes {
					on = append(on, onStatement{
						prefix: prefix,
						after: func() {
							if armed {
								panic(prefix)
							}
						},
					})
				}

				app := openPanicking(t, target, on...)

				err := app.Tx(ctx, func(tx *fixture.AppDB) error {
					armed = true

					require.Panics(t, func() {
						_, _ = tx.Users.InsertMany(ctx, []*fixture.User{
							{Name: "a", Email: "a@x"},
							{Name: "b", Email: "b@x"},
						})
					})

					armed = false

					return nil
				})

				require.ErrorIs(t, err, ant.ErrTxDone)
				require.Zero(t, fixture.CountRows(t, target.DB, "users"))
			})
		}
	})
}

// A SaveChanges that panics gives the entities back their keys, times and
// versions, so once the caller recovers the same save works (#779).
func TestSaveChangesAfterPanicSavesAgain(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		start := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		now := start
		panics := ""

		interceptor := func(prefix string) ant.Option {
			return ant.WithInterceptor(onStatement{
				prefix: prefix,
				after: func() {
					if panics == prefix {
						panics = ""

						panic("interceptor panic")
					}
				},
			})
		}

		db := fixture.OpenEmps(t, target, &now, interceptor("UPDATE"), interceptor("COMMIT"))

		// Two rows change in each save, so that it opens a transaction.
		emp := &fixture.Emp{ID: 1, Name: "old"}
		other := &fixture.Emp{ID: 2, Name: "other"}

		require.NoError(t, db.Emps.Insert(ctx, emp))
		require.NoError(t, db.Emps.Insert(ctx, other))

		first := emp.Version

		save := func(t *testing.T, on *fixture.EmpDB, name string) {
			t.Helper()

			version := emp.Version
			updated := emp.UpdatedAt
			now = now.Add(time.Hour)
			emp.Name, other.Name = name, name
			panics = "UPDATE"

			require.PanicsWithValue(t, "interceptor panic", func() { _ = on.SaveChanges(ctx) })
			require.Equal(t, version, emp.Version)
			require.Equal(t, updated, emp.UpdatedAt)

			require.NoError(t, on.SaveChanges(ctx))
			require.Equal(t, version+1, emp.Version)
			require.True(t, now.Equal(emp.UpdatedAt))
		}

		save(t, db, "own transaction")

		require.NoError(t, db.Tx(ctx, func(tx *fixture.EmpDB) error {
			save(t, tx, "savepoint")

			return nil
		}))

		// Once the write is committed, a panic leaves it saved.
		emp.Name, other.Name = "committed", "committed"
		panics = "COMMIT"

		require.PanicsWithValue(t, "interceptor panic", func() { _ = db.SaveChanges(ctx) })
		require.Equal(t, first+3, emp.Version)
		require.NoError(t, db.SaveChanges(ctx))

		stored, err := db.Emps.NoTracking().Find(ctx, emp.ID)
		require.NoError(t, err)
		require.Equal(t, "committed", stored.Name)
		require.Equal(t, first+3, stored.Version)
	})
}
