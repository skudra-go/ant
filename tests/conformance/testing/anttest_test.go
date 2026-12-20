package testing

import (
	"context"
	"embed"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/anttest"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Times are written without T and Z, which MySQL and MariaDB do not read.
//
//go:embed testdata/anttest
var fixtures embed.FS

// Load writes plain INSERTs, quoted the way the context's database quotes.
func TestConformanceAnttestLoad(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		// In a transaction, which is how Isolate hands a context over.
		app := anttest.Isolate(t, fixture.OpenApp(t, target))

		anttest.Load(
			t,
			app,
			fixtures,
			"testdata/anttest/users.json",
			"testdata/anttest/posts.json",
		)

		post, err := app.Posts.IncludeOne(&fixture.Posts.User).First(t.Context())
		require.NoError(t, err)
		require.Equal(t, "From a file", post.Title)
		require.True(t, post.Published)
		require.Equal(t, "Ada", post.User.Name)
		require.Equal(t, 36, post.User.Age)
		require.Equal(t, 2026, post.User.CreatedAt.UTC().Year())
	})
}

// The files give keys the database would generate. The next row a test inserts
// takes a key past them: PostgreSQL's sequence is moved on, and SQL Server takes
// explicit values into an IDENTITY column (#428).
func TestConformanceAnttestLoadKeepsGeneratedKeysAhead(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, isolated := range []bool{true, false} {
			t.Run(
				map[bool]string{true: "in Isolate", false: "outside a transaction"}[isolated],
				func(t *testing.T) {
					app := fixture.OpenApp(t, target)

					if isolated {
						app = anttest.Isolate(t, app)
					} else {
						t.Cleanup(func() {
							_, _ = app.Posts.Unfiltered().Delete(context.Background())
							_, _ = app.Users.Unfiltered().Delete(context.Background())
						})
					}

					anttest.Load(
						t,
						app,
						fixtures,
						"testdata/anttest/users.json",
						"testdata/anttest/posts.json",
					)

					grace := &fixture.User{Name: "Grace", Email: "grace@example.com", Age: 40}
					require.NoError(t, app.Users.Insert(ctx, grace))
					require.Greater(t, grace.ID, int64(1), "past the key the file gave")

					post := &fixture.Post{UserID: grace.ID, Title: "After the fixtures"}
					require.NoError(t, app.Posts.Insert(ctx, post))
					require.Greater(t, post.ID, int64(1))
				},
			)
		}
	})
}

// A row without a key after rows with keys takes a key past them, on
// PostgreSQL too, where the sequence moves before that row (#448).
func TestConformanceAnttestLoadKeylessRowAfterKeys(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := anttest.Isolate(t, fixture.OpenApp(t, target))

		users := `[
			{"id": 1, "name": "Ada", "email": "ada@example.com", "age": 36,
			 "created_at": "2026-01-01 00:00:00", "updated_at": "2026-01-01 00:00:00"},
			{"name": "Bob", "email": "bob@example.com", "age": 40,
			 "created_at": "2026-01-01 00:00:00", "updated_at": "2026-01-01 00:00:00"}
		]`

		anttest.Load(t, app, fstest.MapFS{"users.json": {Data: []byte(users)}}, "users.json")

		bob, err := app.Users.Where(ant.Eq(&fixture.Users.Email, "bob@example.com")).
			First(t.Context())
		require.NoError(t, err)
		require.Greater(t, bob.ID, int64(1))
	})
}

// A row that sets no columns takes every default: DEFAULT VALUES, or VALUES ()
// on MySQL and MariaDB (#383).
func TestLoadARowOfDefaults(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		_, err := target.DB.ExecContext(
			t.Context(),
			"CREATE TABLE settings (id "+fixture.Serials[target.Name]+", theme VARCHAR(20) NOT NULL DEFAULT 'light')",
		)
		require.NoError(t, err)

		app := fixture.OpenApp(t, target)

		anttest.Load(t, app, fstest.MapFS{"settings.json": {Data: []byte(`[{}]`)}}, "settings.json")

		var theme string

		require.NoError(
			t,
			target.DB.QueryRowContext(t.Context(), "SELECT theme FROM settings").Scan(&theme),
		)

		require.Equal(t, "light", theme)
	})
}

// A context from Isolate may outlive its test, as in a goroutine the test did
// not wait for. Its warnings then go nowhere: failing a test that has ended
// panics.
func TestConformanceIsolateAfterTheTestEnds(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		base := fixture.OpenApp(t, target)

		var app *fixture.AppDB

		t.Run("test", func(t *testing.T) {
			app = anttest.Isolate(t, base)
		})

		for range ant.DefaultRepeatLimit + 2 {
			_, _ = app.Users.Find(t.Context(), int64(1))
		}
	})
}
