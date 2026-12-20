package querying

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// TestRawArgumentAfterEscapedQuote binds an argument after a string that
// holds a quote escape (#480), in the form each dialect reads.
func TestRawArgumentAfterEscapedQuote(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target) // alice 30, bob 25, carol 35
		ctx := t.Context()

		quoted := `'it''s'`

		switch target.Name {
		case "mysql", "mariadb":
			quoted = `'it\'s'`
		case "postgres":
			quoted = `E'it\'s'`
		}

		rows, err := ant.Raw[string](app,
			"SELECT name FROM users WHERE name <> "+quoted+" AND age = @age",
			sql.Named("age", 30),
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"alice"}, rows)

		rows, err = ant.Raw[string](app,
			"SELECT name FROM users WHERE name <> "+quoted+" AND age = ?",
			25,
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"bob"}, rows)
	})
}

func TestRawArgumentEscapesPerDialect(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenAndSeed(t, target)
		ctx := t.Context()

		// Backslash is not an escape on PostgreSQL plain strings, SQLite or SQL Server.
		if target.Name == "postgres" || target.Name == "sqlite" || target.Name == "sqlserver" {
			rows, err := ant.Raw[string](app,
				`SELECT name FROM users WHERE name <> 'C:\' AND age = @age`,
				sql.Named("age", 30),
			).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"alice"}, rows)
		}

		if target.Name != "postgres" {
			return
		}

		got, err := ant.Raw[string](app,
			`SELECT E'O\'Brien? @note' || CAST(? AS text)`,
			" Jr.",
		).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "O'Brien? @note Jr.", *got)

		got, err = ant.Raw[string](app,
			`SELECT e'O\'Brien? @note' || CAST(@suffix AS text)`,
			sql.Named("suffix", " Jr."),
		).First(ctx)
		require.NoError(t, err)
		require.Equal(t, "O'Brien? @note Jr.", *got)

		n, err := app.Users.Where(
			ant.SQLCond(`name <> E'O\'Brien? @note' AND age > ?`, 18),
		).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, int64(3), n)
	})
}
