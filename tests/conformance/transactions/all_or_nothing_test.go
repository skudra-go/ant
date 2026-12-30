package transactions

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// controls keeps the savepoint statements a context sends.
type controls struct{ sent []string }

func (c *controls) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if strings.Contains(s.SQL, "SAVEPOINT") || strings.Contains(s.SQL, "SAVE TRANSACTION") {
		c.sent = append(c.sent, s.SQL)
	}

	return ctx, nil
}

func (c *controls) After(context.Context, *ant.Statement, ant.Outcome) {}

func openCounting(t *testing.T, target testdb.Target) (*fixture.AppDB, *controls) {
	t.Helper()

	seen := &controls{}

	app, err := ant.Open[fixture.AppDB](
		t.Context(),
		target.Dialect,
		target.DSN,
		ant.WithTracking(true),
		ant.WithInterceptor(seen),
	)
	require.NoError(t, err)
	t.Cleanup(func() { app.Close() })

	return app, seen
}

func person(name string) *fixture.User {
	return &fixture.User{Name: name, Email: name + "@x"}
}

func everyone(t *testing.T, app *fixture.AppDB) []string {
	t.Helper()

	found, err := app.Users.NoTracking().OrderBy(&fixture.Users.Name).All(t.Context())
	require.NoError(t, err)

	return fixture.Names(found)
}

// Whatever write fails, the transaction fails with it, though f goes on and returns
// nil, and none of the writes takes a savepoint.
func TestAllOrNothingFailsWithAnyWrite(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app, seen := openCounting(t, target)

		require.NoError(t, app.Users.Insert(ctx, person("taken")))

		taken := func(f *ant.Table[fixture.User]) *ant.Query[fixture.User] {
			return f.Where(ant.Eq(&fixture.Users.Name, "kept"))
		}

		for _, tt := range []struct {
			name string
			run  func(tx *fixture.AppDB) error
		}{
			{"Insert", func(tx *fixture.AppDB) error {
				return tx.Users.Insert(ctx, person("half"), person("taken"))
			}},
			{"InsertMany", func(tx *fixture.AppDB) error {
				_, err := tx.Users.InsertMany(
					ctx,
					[]*fixture.User{person("half"), person("taken")},
				)

				return err
			}},
			{"SaveChanges", func(tx *fixture.AppDB) error {
				require.NoError(t, ant.Add(ctx, tx, person("half")))
				require.NoError(t, ant.Add(ctx, tx, person("taken")))

				return tx.SaveChanges(ctx)
			}},
			{"Update", func(tx *fixture.AppDB) error {
				_, err := taken(&tx.Users).Update(
					ctx,
					ant.Set(&fixture.Users.Email, "taken@x"),
				)

				return err
			}},
			{"UpdateReturning", func(tx *fixture.AppDB) error {
				if fixture.Has(target, dialect.ReturningUpdate) {
					_, err := taken(&tx.Users).UpdateReturning(
						ctx,
						ant.Set(&fixture.Users.Email, "taken@x"),
					)

					return err
				}

				return tx.Users.Insert(ctx, person("taken"))
			}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				seen.sent = nil

				err := app.Tx(
					ctx,
					func(tx *fixture.AppDB) error {
						require.NoError(t, tx.Users.Insert(ctx, person("kept")))
						require.True(t, ant.IsUniqueViolation(tt.run(tx)))

						_, err := tx.Users.Count(ctx)
						require.ErrorIs(t, err, ant.ErrTxDone)
						require.True(t, ant.IsUniqueViolation(err), "says why: %v", err)
						require.ErrorIs(t, tx.Users.Insert(ctx, person("later")), ant.ErrTxDone)

						return nil
					},
					ant.AllOrNothing(),
				)

				require.True(t, ant.IsUniqueViolation(err), "%v", err)
				require.Equal(t, []string{"taken"}, everyone(t, app))
				require.Empty(t, seen.sent)

				// What the transaction added is forgotten, as after any rollback.
				require.NoError(t, app.SaveChanges(ctx))
				require.Equal(t, []string{"taken"}, everyone(t, app))
			})
		}
	})
}

// A Tx inside is still a savepoint, which a failed write goes back to, whether
// the option was given to the outer or to the inner one.
func TestAllOrNothingInANestedTx(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		app, _ := openCounting(t, target)
		require.NoError(t, app.Users.Insert(ctx, person("taken")))

		for _, tt := range []struct {
			name         string
			outer, inner []ant.TxOption
		}{
			{"outer", []ant.TxOption{ant.AllOrNothing()}, nil},
			{"inner", nil, []ant.TxOption{ant.AllOrNothing()}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				_, err := app.Users.Where(ant.Ne(&fixture.Users.Name, "taken")).Delete(ctx)
				require.NoError(t, err)

				err = app.Tx(
					ctx,
					func(tx *fixture.AppDB) error {
						require.NoError(t, tx.Users.Insert(ctx, person("before")))

						err := tx.Tx(
							ctx,
							func(nested *fixture.AppDB) error {
								require.NoError(t, nested.Users.Insert(ctx, person("undone")))
								require.Error(t, nested.Users.Insert(ctx, person("taken")))

								return nil
							},
							tt.inner...,
						)
						require.True(t, ant.IsUniqueViolation(err), "%v", err)

						// Begin's savepoint goes back too, at Commit.
						if len(tt.outer) > 0 {
							begun, err := ant.Begin(ctx, tx)
							require.NoError(t, err)
							require.NoError(t, begun.Users.Insert(ctx, person("begun")))
							require.Error(t, begun.Users.Insert(ctx, person("taken")))
							require.True(t, ant.IsUniqueViolation(begun.Commit()))
							require.ErrorIs(t, begun.Commit(), ant.ErrTxDone)
						} else {
							// The option ended with the inner Tx.
							require.Error(t, tx.Users.Insert(ctx, person("taken")))
						}

						return tx.Users.Insert(ctx, person("after"))
					},
					tt.outer...,
				)
				require.NoError(t, err)
				require.Equal(t, []string{"after", "before", "taken"}, everyone(t, app))
			})
		}
	})
}

// A panic a caller recovers from fails the transaction as an error does, and
// FirstOrCreate, which expects its insert to fail, does not.
func TestAllOrNothingWithAPanicAndAFailureThatIsExpected(t *testing.T) {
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

		err := app.Tx(
			ctx,
			func(tx *fixture.AppDB) error {
				armed = true

				require.PanicsWithValue(t, "interceptor panic", func() {
					_ = tx.Users.Insert(ctx, person("half"))
				})

				return nil
			},
			ant.AllOrNothing(),
		)
		require.ErrorIs(t, err, ant.ErrTxDone)
		require.Empty(t, everyone(t, app))

		require.NoError(t, app.Users.Insert(ctx, person("taken")))

		require.NoError(t, app.Tx(
			ctx,
			func(tx *fixture.AppDB) error {
				// The condition misses the row the insert then meets.
				_, _, err := tx.Users.FirstOrCreate(
					ctx,
					person("taken"),
					ant.Eq(&fixture.Users.Name, "nobody"),
				)
				require.Error(t, err)

				return tx.Users.Insert(ctx, person("after"))
			},
			ant.AllOrNothing(),
		))

		require.Equal(t, []string{"after", "taken"}, everyone(t, app))
	})
}

// Vault is hidden from its context once it is locked.
type Vault struct {
	ID   int64
	Name string
	Uses int
}

var vaults = ant.Fields[Vault]()

func (Vault) Configure(b *ant.ModelBuilder[Vault]) {
	b.Filter("open", func(context.Context) ant.Cond { return ant.Ne(&vaults.Name, "locked") })
}

type vaultDB struct {
	ant.Context
	Vaults ant.Table[Vault]
}

// A save whose rows share an UPDATE names the row that is gone, without the
// savepoint it takes elsewhere to write them again one by one.
func TestAllOrNothingNamesTheRowThatIsGone(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		seen := &controls{}

		db, err := ant.Open[vaultDB](ctx, target.Dialect, target.DSN, ant.WithInterceptor(seen))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		remove := func(v *Vault) error { return db.Vaults.DeleteByID(ctx, v.ID) }

		hide := func(v *Vault) error {
			_, err := db.Vaults.Where(ant.Eq(&vaults.ID, v.ID)).
				Update(ctx, ant.Set(&vaults.Name, "locked"))

			return err
		}

		shared := dialect.SyntaxOf(target.Dialect).UpdateFrom

		for _, tt := range []struct {
			name  string
			lose  []func(*Vault) error
			edit  func(*Vault)
			named int // the place of the row the error names, or -1
		}{
			{"nothing lost", nil, func(v *Vault) { v.Uses++ }, -1},
			{
				"deleted",
				[]func(*Vault) error{nil, remove},
				func(v *Vault) { v.Uses++ },
				1,
			},
			{
				"hidden by another context",
				[]func(*Vault) error{nil, nil, hide},
				func(v *Vault) { v.Uses++ },
				2,
			},
			{
				"deleted while the others are locked",
				[]func(*Vault) error{nil, remove},
				func(v *Vault) { v.Name = "locked" },
				1,
			},
		} {
			t.Run(tt.name, func(t *testing.T) {
				_, err := db.Vaults.IgnoreFilters().AllRows().Delete(ctx)
				require.NoError(t, err)

				require.NoError(
					t,
					db.Vaults.Insert(ctx, &Vault{Name: "a"}, &Vault{Name: "b"}, &Vault{Name: "c"}),
				)

				s := ant.Session(db)
				loaded, err := s.Vaults.OrderBy(&vaults.ID).All(ctx)
				require.NoError(t, err)

				for i, lose := range tt.lose {
					if lose != nil {
						require.NoError(t, lose(loaded[i]))
					}
				}

				for _, v := range loaded {
					tt.edit(v)
				}

				seen.sent = nil

				err = s.Tx(
					ctx,
					func(tx *vaultDB) error {
						_ = tx.SaveChanges(ctx)

						return nil
					},
					ant.AllOrNothing(),
				)

				require.Empty(t, seen.sent)

				changed, countErr := db.Vaults.IgnoreFilters().
					Where(ant.Or(ant.Gt(&vaults.Uses, 0), ant.Eq(&vaults.Name, "locked"))).
					Count(ctx)
				require.NoError(t, countErr)

				if tt.named < 0 {
					require.NoError(t, err)
					require.EqualValues(t, 3, changed)

					return
				}

				var conflict *ant.ConcurrencyError

				require.ErrorAs(t, err, &conflict)
				require.EqualValues(t, loaded[tt.named].ID, conflict.Key)
				require.LessOrEqual(t, changed, int64(1), "only what the other context hid")
			})
		}

		t.Run("hidden while the others are locked", func(t *testing.T) {
			_, err := db.Vaults.IgnoreFilters().AllRows().Delete(ctx)
			require.NoError(t, err)
			require.NoError(t, db.Vaults.Insert(ctx, &Vault{Name: "a"}, &Vault{Name: "b"}))

			s := ant.Session(db)
			loaded, err := s.Vaults.OrderBy(&vaults.ID).All(ctx)
			require.NoError(t, err)
			require.NoError(t, hide(loaded[1]))

			for _, v := range loaded {
				v.Name = "locked"
			}

			err = s.Tx(
				ctx,
				func(tx *vaultDB) error {
					return tx.SaveChanges(ctx)
				},
				ant.AllOrNothing(),
			)

			var conflict *ant.ConcurrencyError

			require.ErrorAs(t, err, &conflict)

			// Where the two share an UPDATE, either could be the row it missed.
			if shared {
				require.Nil(t, conflict.Key)
				require.NotContains(t, err.Error(), "nil")
			} else {
				require.EqualValues(t, loaded[1].ID, conflict.Key)
			}
		})
	})
}
