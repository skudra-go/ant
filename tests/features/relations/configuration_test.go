package relations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// Configure names the key when conventions cannot find it, or when a relation
// points at something other than the primary key.
type Author struct {
	ID     int64
	Handle string   `ant:"unique"`
	Books  []Volume // Volume has no AuthorID, so this needs configuring
	Quotes []Quote  // joined on Handle, not ID
}

func (Author) Configure(b *ant.ModelBuilder[Author]) {
	b.HasMany(&Authors.Books).ForeignKey(&Volumes.WriterID).OnDelete(ant.Cascade)
	b.HasMany(&Authors.Quotes).ForeignKey(&Quotes.AuthorHandle).References(&Authors.Handle)
}

type Volume struct {
	ID       int64
	WriterID int64
	Title    string
	Writer   *Author
}

func (Volume) Configure(b *ant.ModelBuilder[Volume]) {
	b.BelongsTo(&Volumes.Writer).ForeignKey(&Volumes.WriterID)
}

type Quote struct {
	ID           int64
	AuthorHandle string
	Text         string
}

// Nothing connects Orphan to Stray, by name or by configuration.
type Orphan struct {
	ID     int64
	Strays []Stray
}

type Stray struct{ ID int64 }

type ShelfDB struct {
	ant.Context
	Authors ant.Table[Author]
	Volumes ant.Table[Volume]
	Quotes  ant.Table[Quote]
}

var (
	Authors = ant.Fields[Author]()
	Volumes = ant.Fields[Volume]()
	Quotes  = ant.Fields[Quote]()
	Orphans = ant.Fields[Orphan]()
)

func TestConfiguredRelations(t *testing.T) {
	ddl := `
		CREATE TABLE authors (id BIGSERIAL PRIMARY KEY, handle TEXT UNIQUE NOT NULL);
		CREATE TABLE volumes (id BIGSERIAL PRIMARY KEY, writer_id BIGINT NOT NULL REFERENCES authors, title TEXT NOT NULL);
		CREATE TABLE quotes (id BIGSERIAL PRIMARY KEY, author_handle TEXT NOT NULL REFERENCES authors (handle), text TEXT NOT NULL)`
	fixture.RunWith(t, ddl, func(t *testing.T, db *ShelfDB) {
		ctx := t.Context()
		ada := &Author{Handle: "ada"}
		require.NoError(t, db.Authors.Insert(ctx, ada))
		require.NoError(t, db.Volumes.Insert(ctx, &Volume{WriterID: ada.ID, Title: "Notes"}))

		require.NoError(
			t,
			db.Quotes.Insert(ctx, &Quote{AuthorHandle: "ada", Text: "That brain of mine"}),
		)

		t.Run("ForeignKey on the child", func(t *testing.T) {
			found, err := db.Authors.Include(&Authors.Books).First(ctx)
			require.NoError(t, err)
			require.Equal(t, "Notes", found.Books[0].Title)
		})

		t.Run("ForeignKey on the owner", func(t *testing.T) {
			found, err := db.Volumes.IncludeOne(&Volumes.Writer).First(ctx)
			require.NoError(t, err)
			require.Equal(t, "ada", found.Writer.Handle)
		})

		t.Run("References a column other than the key", func(t *testing.T) {
			found, err := db.Authors.Include(&Authors.Quotes).First(ctx)
			require.NoError(t, err)
			require.Len(t, found.Quotes, 1)
		})

		t.Run("a column used as a relation", func(t *testing.T) {
			var notRelated []string

			//antvet:ignore not a probe, on purpose: the test checks the error
			_, err := db.Authors.Include(&notRelated).All(ctx)
			require.ErrorIs(t, err, ant.ErrNotProbe)
		})
	})
}

// A relation with no foreign key is refused when the context opens, rather
// than on the first query that uses it (#203). Every use refuses it too.
func TestRelationWithNoForeignKey(t *testing.T) {
	type OrphansDB struct {
		ant.Context
		Orphans ant.Table[Orphan]
	}

	_, err := ant.Wrap[OrphansDB](postgres.Dialect, nil)
	require.ErrorIs(t, err, ant.ErrNoForeignKey)
	require.ErrorContains(t, err, "Orphan.Strays")

	var table ant.Table[Orphan]

	_, _, err = table.Include(&Orphans.Strays).ToSQL()
	require.ErrorIs(t, err, ant.ErrNoForeignKey)
	_, _, err = table.Where(ant.Has(&Orphans.Strays)).ToSQL()
	require.ErrorIs(t, err, ant.ErrNoForeignKey)
}
