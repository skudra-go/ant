package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
)

// Preference is a row of a schema that ant did not make: its table has a unique
// column, and no primary key.
type Preference struct {
	Name  string
	Value string
}

func (Preference) Configure(b *ant.ModelBuilder[Preference]) {
	b.Key(&Preferences.Name).NotGenerated()
	b.Column(&Preferences.Name).Length(50)
	b.Column(&Preferences.Value).Length(50)
}

type PreferencesDB struct {
	ant.Context
	Preferences ant.Table[Preference]
}

var Preferences = ant.Fields[Preference]()

// A column that is unique and never NULL names a row as a primary key does, so a model
// can have it as its key and drift does not ask for another (#232).
func TestDriftTakesAUniqueColumnAsTheKey(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		text := "VARCHAR(50)"

		if p.target.Name == "sqlserver" {
			text = "NVARCHAR(50)"
		}

		table := func(name, rest string) {
			t.Helper()
			p.sql("DROP TABLE IF EXISTS preferences")

			p.sql(
				"CREATE TABLE preferences (name " + text + name + ", value " + text + " NOT NULL" + rest + ")",
			)
		}

		table(" NOT NULL UNIQUE", "")
		require.Contains(t, must[PreferencesDB](p, "drift"), "No drift")

		table(" NOT NULL", "")
		p.sql("CREATE UNIQUE INDEX preferences_name ON preferences (name)")
		require.Contains(t, must[PreferencesDB](p, "drift"), "No drift")

		// A key it is not: rows may share the value, or it is of another column too.
		table(" NOT NULL", "")

		out, err := run[PreferencesDB](p, "drift")
		require.ErrorIs(t, err, migrate.ErrDrift)
		require.Contains(t, out, "add primary key on preferences")

		table(" NOT NULL", ", UNIQUE (name, value)")

		out, err = run[PreferencesDB](p, "drift")
		require.ErrorIs(t, err, migrate.ErrDrift)
		require.Contains(t, out, "add primary key on preferences")

		table(" NULL UNIQUE", "")

		_, err = run[PreferencesDB](p, "drift")
		require.ErrorIs(t, err, migrate.ErrDrift)
	})
}
