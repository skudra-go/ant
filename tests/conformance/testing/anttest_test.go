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
							_, _ = app.Posts.AllRows().Delete(context.Background())
							_, _ = app.Users.AllRows().Delete(context.Background())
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

// A fixture decimal is stored as the file writes it, every digit, and
// a double column takes the same text (#567). SQLite loses the digits
// anyway (#460), so it is not in the list.
func TestConformanceAnttestLoadDecimal(t *testing.T) {
	testdb.ForOnly(
		t,
		[]string{"postgres", "mysql", "mariadb", "sqlserver"},
		func(t *testing.T, target testdb.Target) {
			double := map[string]string{
				"postgres":  "DOUBLE PRECISION",
				"mysql":     "DOUBLE",
				"mariadb":   "DOUBLE",
				"sqlserver": "FLOAT",
			}[target.Name]

			_, err := target.DB.ExecContext(
				t.Context(),
				"CREATE TABLE invoices (id "+fixture.Serials[target.Name]+
					", amount DECIMAL(30,10) NOT NULL, ratio "+double+" NOT NULL)",
			)
			require.NoError(t, err)

			app := fixture.OpenApp(t, target)
			rows := `[{"id": 1, "amount": 12345678901234567890.1234567891, "ratio": 0.1}]`
			anttest.Load(
				t,
				app,
				fstest.MapFS{"invoices.json": {Data: []byte(rows)}},
				"invoices.json",
			)

			var (
				amount string
				ratio  float64
			)
			require.NoError(
				t,
				target.DB.QueryRowContext(t.Context(), "SELECT amount, ratio FROM invoices").
					Scan(&amount, &ratio),
			)

			require.Equal(t, "12345678901234567890.1234567891", amount)
			require.InDelta(t, 0.1, ratio, 1e-9)
		},
	)
}

// A fixture named schema.table.json loads into that table in that schema, and
// the next generated key stays past the keys the file gave (#568). SQLite has
// no schemas of its own.
func TestConformanceAnttestLoadSchemaQualifiedFile(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if target.Name == "sqlite" {
			t.Skip("SQLite has no schemas")
		}

		ctx := t.Context()

		_, err := target.DB.ExecContext(ctx, "CREATE SCHEMA billing_load")
		require.NoError(t, err)

		t.Cleanup(func() {
			drop := "DROP SCHEMA billing_load"

			switch target.Name {
			case "postgres":
				drop += " CASCADE"
			case "sqlserver":
				return // the schema goes with the test's own database
			}

			_, err := target.DB.ExecContext(context.Background(), drop)
			require.NoError(t, err)
		})

		_, err = target.DB.ExecContext(
			ctx,
			"CREATE TABLE billing_load.items (id "+fixture.Serials[target.Name]+", name VARCHAR(20) NOT NULL)",
		)
		require.NoError(t, err)

		app := fixture.OpenApp(t, target)

		anttest.Load(
			t,
			app,
			fstest.MapFS{"billing_load.items.json": {Data: []byte(`[{"id": 5, "name": "a"}]`)}},
			"billing_load.items.json",
		)

		var name string

		require.NoError(
			t,
			target.DB.QueryRowContext(ctx, "SELECT name FROM billing_load.items WHERE id = 5").
				Scan(&name),
		)

		require.Equal(t, "a", name)

		_, err = target.DB.ExecContext(ctx, "INSERT INTO billing_load.items (name) VALUES ('b')")
		require.NoError(t, err)

		var id int64

		require.NoError(
			t,
			target.DB.QueryRowContext(ctx, "SELECT id FROM billing_load.items WHERE name = 'b'").
				Scan(&id),
		)

		require.Greater(t, id, int64(5), "past the key the file gave")
	})
}
