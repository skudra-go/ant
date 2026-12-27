package change_tracking

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/qb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestRemoveAfterAddInSlice(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		user := fixture.SeedUsers(t, app, "Alice", 30)[0]
		user.Posts = []fixture.Post{{Title: "kept"}}
		require.NoError(t, ant.Add(ctx, app, &user.Posts[0]))
		require.NoError(t, ant.Remove(ctx, app, &user.Posts[0]))
		require.NoError(t, app.SaveChanges(ctx))
		require.NotZero(t, user.Posts[0].ID)

		user.Posts = append(user.Posts, fixture.Post{Title: "cancelled", UserID: user.ID})
		child := &user.Posts[1]
		require.NoError(t, ant.Add(ctx, app, child))
		require.NoError(t, ant.Remove(ctx, app, child))

		user.Posts = user.Posts[:1]

		require.NoError(t, app.SaveChanges(ctx))

		titles, err := ant.Pluck(ctx, app.Posts.AllRows(), &fixture.Posts.Title)
		require.NoError(t, err)
		require.Equal(t, []string{"kept"}, titles)
	})
}

func TestSaveChanges(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		alice := fixture.SeedUsers(t, app, "Alice", 30)[0]
		user, err := app.Users.Find(t.Context(), alice.ID)
		require.NoError(t, err)

		user.Age++
		user.Bio = new("Gopher since 2012")

		require.NoError(t, app.SaveChanges(t.Context()))

		var (
			age int
			bio string
		)
		require.NoError(
			t,
			target.DB.QueryRowContext(t.Context(), "SELECT age, bio FROM users").Scan(&age, &bio),
		)

		require.Equal(t, 31, age)
		require.Equal(t, "Gopher since 2012", bio)
	})
}

func TestSaveChangesWritesZeroValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		alice := fixture.SeedUsers(t, app, "Alice", 30)[0]
		user, err := app.Users.Find(t.Context(), alice.ID)
		require.NoError(t, err)

		user.Age = 0

		require.NoError(t, app.SaveChanges(t.Context()))

		var age int
		require.NoError(
			t,
			target.DB.QueryRowContext(t.Context(), "SELECT age FROM users").Scan(&age),
		)

		require.Zero(t, age)
	})
}

func TestNoTrackingIsNotSaved(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30)

		user, err := app.Users.NoTracking().
			Where(ant.Eq(&fixture.Users.Name, "Alice")).
			First(t.Context())
		require.NoError(t, err)

		user.Age = 99

		require.NoError(t, app.SaveChanges(t.Context()))

		var age int
		require.NoError(
			t,
			target.DB.QueryRowContext(t.Context(), "SELECT age FROM users").Scan(&age),
		)

		require.Equal(t, 30, age)
	})
}

func TestInsertGraph(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)

		alice := &fixture.User{
			Name:  "Alice",
			Email: "alice@example.com",
			Age:   30,
			Posts: []fixture.Post{{Title: "Hello"}, {Title: "Draft ideas"}},
		}
		require.NoError(t, app.Users.Insert(t.Context(), alice))
		require.Equal(t, alice.ID, alice.Posts[0].UserID)
		require.Equal(t, 2, fixture.CountRows(t, target.DB, "posts"))
	})
}

// Line is in a table named like a type PostgreSQL has built in.
type Line struct {
	ID       int64
	Quantity int
}

func (Line) Configure(b *ant.ModelBuilder[Line]) { b.Table("line") }

// Lines is Line's probe.
var Lines = ant.Fields[Line]()

type lineDB struct {
	ant.Context
	Lines ant.Table[Line]
}

// Rows written together take the types of the table's columns, not those of the
// built-in type that shares its name (#625).
func TestSaveChangesInTableNamedLikeType(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Wrap[lineDB](target.Dialect, target.DB, ant.WithTracking(true))
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(t.Context()))

		lines := []*Line{{Quantity: 1}, {Quantity: 2}}
		require.NoError(t, db.Lines.Insert(t.Context(), lines...))

		lines[0].Quantity = 10
		lines[1].Quantity = 20

		require.NoError(t, db.SaveChanges(t.Context()))

		saved, err := db.Lines.NoTracking().OrderBy(&Lines.ID).All(t.Context())
		require.NoError(t, err)
		require.Len(t, saved, 2)
		require.Equal(t, 10, saved[0].Quantity)
		require.Equal(t, 20, saved[1].Quantity)
	})
}

// Every type the server has built in is one the dialect knows, so that a new
// PostgreSQL version that adds one is noticed. A name that fails here goes into
// builtinTypes in dialect/builtin_types.go (#625).
func TestBuiltinTypesAreKnown(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		rows, err := target.DB.QueryContext(
			t.Context(),
			"SELECT typname FROM pg_type WHERE typnamespace = 'pg_catalog'::regnamespace ORDER BY typname",
		)
		require.NoError(t, err)

		defer rows.Close()

		var types, unknown []string

		for rows.Next() {
			var name string

			require.NoError(t, rows.Scan(&name))

			table := &qb.TableRef{Name: name}
			sql, _, err := target.Dialect.Render(&qb.Update{
				Table: table,
				Set:   []qb.Assignment{{Column: "id", Value: qb.Column{Alias: "r", Name: "a"}}},
				From: &qb.Source{
					Alias: "r",
					Values: &qb.Values{
						Columns: []string{"a"},
						Rows:    [][]qb.Expr{{qb.Param{Value: 1}}},
						Like:    table,
						Of:      []string{"id"},
					},
				},
				Where: []qb.Cond{qb.Compare{
					Left:  qb.Column{Name: "id"},
					Op:    qb.OpEq,
					Right: qb.Column{Alias: "r", Name: "a"},
				}},
			})
			require.NoError(t, err)

			types = append(types, name)

			if strings.Contains(sql, "NULL::") {
				unknown = append(unknown, name)
			}
		}

		require.NoError(t, rows.Err())
		require.NotEmpty(t, types)
		require.Empty(t, unknown, "types of pg_catalog that dialect/builtin_types.go does not list")
	})
}
