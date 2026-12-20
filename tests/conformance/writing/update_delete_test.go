package writing

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/qb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceLimitedWrites(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		changed, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 0)).
			OrderBy(&fixture.Users.Age).
			Limit(1).
			Update(ctx, ant.Set(&fixture.Users.Age, 99))
		require.NoError(t, err)
		require.EqualValues(t, 1, changed)

		youngest, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, "bob")).First(ctx)
		require.NoError(t, err)
		require.Equal(t, 99, youngest.Age)

		removed, err := app.Users.Where(ant.Gt(&fixture.Users.Age, 0)).
			OrderBy(&fixture.Users.Name).
			Limit(2).
			Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, removed)

		left, err := app.Users.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, left)
	})
}

// A bulk write on a derived source selects its rows by key, so the source
// still decides which rows change.
func TestConformanceDerivedWrites(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()
		older := app.Users.Where(ant.Gt(&fixture.Users.Age, 28))

		age := func(name string) int {
			u, err := app.Users.NoTracking().Where(ant.Eq(&fixture.Users.Name, name)).First(ctx)
			require.NoError(t, err)

			return u.Age
		}

		// Without paging, the order is left out of the key subquery, where SQL
		// Server refuses it.
		changed, err := app.Users.Query().
			From(older).
			OrderBy(&fixture.Users.Name).
			Update(ctx, ant.Inc(&fixture.Users.Age, 1))
		require.NoError(t, err)
		require.EqualValues(t, 2, changed, "From")
		require.Equal(t, 25, age("bob"))

		// A source without the key cannot say which rows it holds. Unchecked, some
		// databases would match the key to the table being written, and change
		// every row.
		_, err = app.Users.Query().
			From(older.Column(&fixture.Users.Name)).
			Where(ant.Eq(&fixture.Users.Name, "alice")).
			Update(ctx, ant.Set(&fixture.Users.Age, 99))
		require.ErrorContains(t, err, "need it to select User.ID")

		// A set operation matches columns by position, so ages from the right side
		// would land in the left side's key.
		_, err = app.Users.Where(ant.Eq(&fixture.Users.Name, "alice")).
			Column(&fixture.Users.ID).
			Column(&fixture.Users.Age).
			Union(app.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).Column(&fixture.Users.Age).Column(&fixture.Users.ID)).
			Delete(ctx)
		require.ErrorContains(t, err, "need it to select User.ID")

		_, err = ant.FromRaw[fixture.User](app, "SELECT * FROM users").
			Where(ant.Eq(&fixture.Users.Name, "bob")).
			Delete(ctx)
		require.ErrorContains(t, err, "cannot use FromRaw")
		require.Equal(t, 25, age("bob"))

		// The key subquery carries the WITH, which SQL Server allows only at the
		// start of a statement.
		changed, err = app.Users.Query().
			FromCTE("older", older).
			Where(ant.Eq(&fixture.Users.Name, "carol")).
			Update(ctx, ant.Set(&fixture.Users.Age, 50))

		if fixture.Has(target, dialect.SubqueryWith) {
			require.NoError(t, err)
			require.EqualValues(t, 1, changed, "FromCTE")
		} else {
			require.ErrorIs(t, err, ant.ErrUnsupported)
		}

		require.Equal(t, 31, age("alice"))

		removed, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "alice")).
			Union(app.Users.Where(ant.Eq(&fixture.Users.Name, "bob"))).
			Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, removed, "Union")

		left, err := app.Users.All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"carol"}, fixture.Names(left))
	})
}

// A write whose subquery reads the table being written works everywhere. MySQL
// refuses one (error 1093) unless the read is in a derived table it has
// materialized, so ant wraps such subqueries there, at any depth.
func TestConformanceWritesReadingTheirTable(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		// fresh seeds alice 30, bob 25, carol 35, and a post by carol.
		fresh := func(t *testing.T) *fixture.AppDB {
			t.Helper()

			app := fixture.OpenApp(t, target)
			_, err := app.Posts.Unfiltered().Delete(ctx)
			require.NoError(t, err)
			_, err = app.Users.Unfiltered().Delete(ctx)
			require.NoError(t, err)

			users := fixture.SeedUsers(t, app, "alice", 30, "bob", 25, "carol", 35)
			require.NoError(
				t,
				app.Posts.Insert(ctx, &fixture.Post{UserID: users[2].ID, Title: "c"}),
			)

			return app
		}

		ages := func(t *testing.T, app *fixture.AppDB) map[string]int {
			t.Helper()

			users, err := app.Users.NoTracking().All(ctx)
			require.NoError(t, err)

			out := map[string]int{}

			for _, u := range users {
				out[u.Name] = u.Age
			}

			return out
		}

		older := func(app *fixture.AppDB) ant.Sub[int64] {
			return ant.SubOf(app.Users.Where(ant.Gt(&fixture.Users.Age, 28)), &fixture.Users.ID)
		}

		t.Run("IN a subquery of the same table", func(t *testing.T) {
			app := fresh(t)
			n, err := app.Users.Where(ant.InSub(&fixture.Users.ID, older(app))).
				Update(ctx, ant.Inc(&fixture.Users.Age, 1))
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
			require.Equal(t, map[string]int{"alice": 31, "bob": 25, "carol": 36}, ages(t, app))
		})

		t.Run("NOT IN, in a delete", func(t *testing.T) {
			app := fresh(t)
			n, err := app.Users.Where(ant.NotInSub(&fixture.Users.ID, older(app))).Delete(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
			require.Equal(t, map[string]int{"alice": 30, "carol": 35}, ages(t, app))
		})

		t.Run("a value from the same table", func(t *testing.T) {
			app := fresh(t)
			oldest := ant.SubExpr(app.Users.Query(), ant.Max(&fixture.Users.Age)).Expr()
			n, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).
				Update(ctx, ant.SetExpr(&fixture.Users.Age, oldest))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
			require.Equal(t, 35, ages(t, app)["bob"])
		})

		// The derived table names its columns, so a raw expression in the
		// subquery's select list stays as it is.
		t.Run("a raw value from the same table", func(t *testing.T) {
			app := fresh(t)
			oldest := ant.SubExpr(app.Users.Query(), ant.SQL[int]("MAX(age)")).Expr()
			n, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "bob")).
				Update(ctx, ant.SetExpr(&fixture.Users.Age, oldest))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
			require.Equal(t, 35, ages(t, app)["bob"])
		})

		// MySQL refuses this through a derived table too, so there the rows come
		// from a SELECT, which it allows.
		t.Run("an upsert whose Set reads the table", func(t *testing.T) {
			app := fresh(t)
			oldest := ant.SubExpr(app.Users.Query(), ant.Max(&fixture.Users.Age)).Expr()
			onEmail := ant.OnConflict(&fixture.Users.Email).
				Set(ant.SetExpr(&fixture.Users.Age, oldest))

			bob := &fixture.User{Name: "bob", Email: "bob@example.com", Age: 1}

			_, err := app.Users.Upsert(ctx, bob, onEmail)

			if !fixture.Has(target, dialect.OnConflict) {
				require.ErrorIs(t, err, ant.ErrUnsupported)

				return
			}

			require.NoError(t, err)
			require.Equal(t, 35, bob.Age)

			n, err := app.Users.InsertMany(
				ctx,
				[]*fixture.User{
					{Name: "alice", Email: "alice@example.com", Age: 1},
					{Name: "dave", Email: "dave@example.com", Age: 40},
				},
				ant.WithConflict(onEmail),
			)
			require.NoError(t, err)
			require.Positive(t, n)

			require.Equal(
				t,
				map[string]int{
					"alice": 35,
					"bob":   35,
					"carol": 35,
					"dave":  40,
				},
				ages(t, app),
			)
		})

		t.Run("a read through another table's subquery", func(t *testing.T) {
			app := fresh(t)
			byOlder := app.Posts.Where(
				ant.EqCol(&fixture.Posts.UserID, &fixture.Users.ID),
				ant.InSub(&fixture.Posts.UserID, older(app)),
			)
			n, err := app.Users.Where(ant.Exists(byOlder)).
				Update(ctx, ant.Inc(&fixture.Users.Age, 1))
			require.NoError(t, err)
			require.EqualValues(t, 1, n, "carol, who is older and has a post")
			require.Equal(t, 36, ages(t, app)["carol"])
		})

		t.Run("a derived source and a read of the table", func(t *testing.T) {
			app := fresh(t)
			n, err := app.Users.Query().
				From(app.Users.Where(ant.Gt(&fixture.Users.Age, 20))).
				Where(ant.InSub(&fixture.Users.ID, older(app))).
				Update(ctx, ant.Inc(&fixture.Users.Age, 1))
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
		})

		t.Run("a limited write and a read of the table", func(t *testing.T) {
			app := fresh(t)
			n, err := app.Users.Where(ant.InSub(&fixture.Users.ID, older(app))).
				OrderBy(&fixture.Users.Age).
				Limit(1).
				Update(ctx, ant.Inc(&fixture.Users.Age, 1))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
			require.Equal(t, 31, ages(t, app)["alice"])
		})

		// MySQL reads a backslash before a quote as an escape, so the literal
		// goes on past it, and the read of users that follows must be found.
		t.Run("raw SQL with an escaped quote before a read of the table", func(t *testing.T) {
			if target.Name != "mysql" && target.Name != "mariadb" {
				t.Skip("only MySQL and MariaDB read a backslash in a literal as an escape")
			}

			app := fresh(t)
			byOlder := app.Posts.Where(ant.SQLCond(
				`posts.title <> 'it\'s' AND posts.user_id IN (SELECT id FROM users WHERE age > 28)`,
			))
			n, err := app.Users.Where(ant.InSub(&fixture.Users.ID, ant.SubOf(byOlder, &fixture.Posts.UserID))).
				Update(ctx, ant.Inc(&fixture.Users.Age, 1))
			require.NoError(t, err)
			require.EqualValues(t, 1, n, "carol, who is older and has a post")
			require.Equal(t, 36, ages(t, app)["carol"])
		})

		// MySQL takes a derived table only with unique column names, so a
		// subquery of several columns that share a name, or are expressions, is
		// wrapped with a column list. Each runs, and changes the rows it says.
		t.Run("subqueries of several columns", func(t *testing.T) {
			if target.Name == "sqlserver" {
				t.Skip("SQL Server has no row values to compare a subquery of several columns with")
			}

			users, posts := &qb.TableRef{Name: "users"}, &qb.TableRef{Name: "posts"}
			id, age := qb.Column{Table: users, Name: "id"}, qb.Column{Table: users, Name: "age"}
			older := qb.Compare{Left: age, Op: qb.OpGt, Right: qb.Param{Value: 28}}

			cases := []struct {
				name string
				left []qb.Expr
				sub  *qb.Select
				want map[string]int
			}{
				{
					"two columns given one name",
					[]qb.Expr{id, id},
					&qb.Select{
						Columns: []qb.Selected{{Value: id, Alias: "x"}, {Value: id, Alias: "x"}},
						From:    qb.Source{Table: users},
						Where:   []qb.Cond{older},
					},
					map[string]int{"alice": 31, "bob": 25, "carol": 36},
				},
				{
					"expressions",
					[]qb.Expr{id, age},
					&qb.Select{
						Columns: []qb.Selected{
							{Value: qb.Fragment{SQL: "users.id + 0"}},
							{Value: qb.Fragment{SQL: "users.age + 0"}},
						},
						From:  qb.Source{Table: users},
						Where: []qb.Cond{older},
					},
					map[string]int{"alice": 31, "bob": 25, "carol": 36},
				},
				{
					"columns of one name from a join",
					[]qb.Expr{id, id},
					&qb.Select{
						Columns: []qb.Selected{
							{Value: id},
							{Value: qb.Column{Table: posts, Name: "user_id"}, Alias: "id"},
						},
						From: qb.Source{Table: users},
						Joins: []qb.Join{{
							Source: qb.Source{Table: posts},
							On: []qb.Cond{qb.Compare{
								Left:  qb.Column{Table: posts, Name: "user_id"},
								Op:    qb.OpEq,
								Right: id,
							}},
						}},
						Where: []qb.Cond{older},
					},
					map[string]int{"alice": 30, "bob": 25, "carol": 36},
				},
			}

			for _, tt := range cases {
				t.Run(tt.name, func(t *testing.T) {
					app := fresh(t)

					query, args, err := target.Dialect.Render(&qb.Update{
						Table: users,
						Set:   []qb.Assignment{{Column: "age", Value: qb.Fragment{SQL: "age + 1"}}},
						Where: []qb.Cond{qb.In{Left: qb.Row{Values: tt.left}, Sub: tt.sub}},
					})
					require.NoError(t, err)

					_, err = target.DB.ExecContext(ctx, query, args...)
					require.NoError(t, err, query)
					require.Equal(t, tt.want, ages(t, app), query)
				})
			}
		})

		// A star over a join that ordering and an offset read cannot be wrapped,
		// and where its only read of the table is inside a derived table, which
		// MySQL materializes, the write runs as it is.
		t.Run("a star whose only read is in a derived table", func(t *testing.T) {
			app := fresh(t)
			users, posts := &qb.TableRef{Name: "users"}, &qb.TableRef{Name: "posts"}
			userID := qb.Column{Table: posts, Name: "user_id"}

			older := &qb.Select{
				Columns: []qb.Selected{{Value: qb.Column{Table: users, Name: "id"}}},
				From:    qb.Source{Table: users},
				Where: []qb.Cond{qb.Compare{
					Left:  qb.Column{Table: users, Name: "age"},
					Op:    qb.OpGt,
					Right: qb.Param{Value: 28},
				}},
			}

			query, args, err := target.Dialect.Render(&qb.Delete{
				Table: users,
				Where: []qb.Cond{qb.Exists{
					Select: &qb.Select{
						Columns: []qb.Selected{{Value: qb.Star{}}},
						From:    qb.Source{Table: posts},
						Joins: []qb.Join{{
							Source: qb.Source{Table: posts, Alias: "p2"},
							On: []qb.Cond{qb.Compare{
								Left:  qb.Column{Table: &qb.TableRef{Name: "p2"}, Name: "id"},
								Op:    qb.OpEq,
								Right: qb.Column{Table: posts, Name: "id"},
							}},
						}},
						Where: []qb.Cond{
							qb.Compare{
								Left:  userID,
								Op:    qb.OpEq,
								Right: qb.Column{Table: users, Name: "id"},
							},
							qb.In{
								Left: userID,
								Sub: &qb.Select{
									Columns: []qb.Selected{{Value: qb.Column{Name: "id"}}},
									From:    qb.Source{Sub: older, Alias: "d"},
								},
							},
						},
						Order:  []qb.Order{{Value: qb.Column{Table: posts, Name: "id"}}},
						Offset: new(0),
					},
				}},
			})
			require.NoError(t, err)

			_, err = target.DB.ExecContext(ctx, query, args...)
			require.NoError(t, err, query)

			require.Equal(
				t,
				map[string]int{"alice": 30, "bob": 25},
				ages(t, app),
				"carol, older with a post",
			)
		})

		t.Run("a correlated read of the same table", func(t *testing.T) {
			app := fresh(t)
			younger := ant.SubOf(
				app.Posts.Where(ant.EqCol(&fixture.Posts.UserID, &fixture.Users.ID)),
				&fixture.Posts.UserID,
			)
			n, err := app.Users.Where(ant.NotInSub(&fixture.Users.ID, younger)).
				Where(ant.Lt(&fixture.Users.Age, 31)).
				Delete(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n, "alice and bob have no post")
			require.Equal(t, map[string]int{"carol": 35}, ages(t, app))
		})
	})
}
