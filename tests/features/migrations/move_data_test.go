package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// PatronV1 keeps the name that PatronV2 has in a table of its own.
type PatronV1 struct {
	ID    int64
	Email string
	Name  string
}

func (PatronV1) Configure(b *ant.ModelBuilder[PatronV1]) { b.Table("patrons") }

type PatronV2 struct {
	ID    int64
	Email string
}

func (PatronV2) Configure(b *ant.ModelBuilder[PatronV2]) { b.Table("patrons") }

type PatronCard struct {
	ID       int64
	PatronID int64
	Name     string
}

type PatronV1DB struct {
	ant.Context
	Patrons ant.Table[PatronV1]
}

type PatronV2DB struct {
	ant.Context
	Patrons ant.Table[PatronV2]
	Cards   ant.Table[PatronCard]
}

// A column that goes is dropped after the new tables are there, so the statement
// that moves its values is written right above the drop, in the same migration.
func TestMoveAColumnToANewTable(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		ctx := t.Context()

		must[PatronV1DB](p, "diff", "start")
		must[PatronV1DB](p, "up")

		require.NoError(t, open[PatronV1DB](p).Patrons.Insert(
			ctx,
			&PatronV1{Email: "a@example.com", Name: "Ada"},
			&PatronV1{Email: "b@example.com", Name: "Bo"},
		))

		must[PatronV2DB](p, "diff", "cards")

		files := listFiles(p, "versions")
		file := "versions/" + files[len(files)-1]
		text := p.read(file)
		drop := strings.LastIndex(text[:strings.Index(text, "DROP COLUMN")], "ALTER TABLE")
		create := strings.Index(text, "CREATE TABLE")
		require.Greater(t, drop, create, text)
		require.GreaterOrEqual(t, create, 0, text)

		p.write(file, text[:drop]+
			"INSERT INTO patron_cards (patron_id, name) SELECT id, name FROM patrons;\n\n"+
			text[drop:])

		must[PatronV2DB](p, "up")
		require.Contains(t, must[PatronV2DB](p, "drift"), "No drift")

		require.Equal(t, 2, scalar[int](
			p,
			"SELECT count(*) FROM patron_cards WHERE name IN ('Ada', 'Bo')",
		))
	})
}
