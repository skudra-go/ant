package writing

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestInsertAssignsKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		alice := &fixture.User{Name: "Alice", Email: "alice@example.com", Age: 30}
		require.NoError(t, app.Users.Insert(t.Context(), alice))
		require.NotZero(t, alice.ID)
		require.Equal(t, 1, fixture.CountRows(t, target.DB, "users"))
	})
}

func TestFind(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		alice := fixture.SeedUsers(t, app, "Alice", 30)[0]
		user, err := app.Users.Find(t.Context(), alice.ID)
		require.NoError(t, err)
		require.Equal(t, "Alice", user.Name)
	})
}

func TestFindNotFound(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		_, err := app.Users.Find(t.Context(), int64(404))
		require.ErrorIs(t, err, ant.ErrNotFound)
	})
}

func TestBulkUpdate(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		alice := fixture.SeedUsers(t, app, "Alice", 30)[0]
		require.NoError(
			t,
			app.Posts.Insert(t.Context(), &fixture.Post{UserID: alice.ID, Title: "Hello"}),
		)

		n, err := app.Posts.Where(ant.Eq(&fixture.Posts.UserID, alice.ID)).
			Update(t.Context(), ant.Set(&fixture.Posts.Published, true))
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}

func TestBulkUpdateWritesZeroValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30)

		_, err := app.Users.Where(ant.Eq(&fixture.Users.Name, "Alice")).
			Update(t.Context(), ant.Set(&fixture.Users.Age, 0))
		require.NoError(t, err)
		got, err := app.Users.Where(ant.Eq(&fixture.Users.Age, 0)).All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []string{"Alice"}, fixture.Names(got))
	})
}

func TestBulkDelete(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		alice := fixture.SeedUsers(t, app, "Alice", 30)[0]
		require.NoError(t, app.Posts.Insert(
			t.Context(),
			&fixture.Post{UserID: alice.ID, Title: "Draft ideas"},
			&fixture.Post{UserID: alice.ID, Title: "Hello"},
		))

		n, err := app.Posts.Where(ant.Like(&fixture.Posts.Title, "Draft%")).Delete(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}

func TestRawInto(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30, "Bob", 17)

		query := "SELECT * FROM users WHERE age > " + target.Dialect.Placeholder(1)
		rows, err := ant.Raw[fixture.User](app, query, 18).All(t.Context())
		require.NoError(t, err)
		require.Equal(t, []string{"Alice"}, fixture.Names(rows))
	})
}

func TestRawNamedArgumentUsedTwice(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30, "Bob", 40, "Cid", 50)

		users, err := ant.Raw[fixture.User](app,
			"SELECT * FROM users WHERE age = @age OR age = @age + 10",
			sql.Named("age", 30),
		).All(t.Context())
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"Alice", "Bob"}, fixture.Names(users))
	})
}

func TestRawExec(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		fixture.SeedUsers(t, app, "Alice", 30)

		query := "UPDATE users SET age = " + target.Dialect.Placeholder(1)
		n, err := ant.Raw[fixture.User](app, query, 31).Exec(t.Context())
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}
