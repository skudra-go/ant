package relations

import (
	"database/sql"
	"database/sql/driver"
	"strconv"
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
	WriterID int32
	Title    string
	Writer   *Author
}

func (Volume) Configure(b *ant.ModelBuilder[Volume]) {
	b.Column(&Volumes.WriterID).Type("bigint")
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
		require.NoError(t, db.Volumes.Insert(ctx, &Volume{WriterID: int32(ada.ID), Title: "Notes"}))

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

	_, _, err = table.Include(&Orphans.Strays).ToSQL(t.Context())
	require.ErrorIs(t, err, ant.ErrNoForeignKey)
	_, _, err = table.Where(ant.Has(&Orphans.Strays)).ToSQL(t.Context())
	require.ErrorIs(t, err, ant.ErrNoForeignKey)
}

type Artist struct {
	ID      uint
	Reviews []Review
}

type Review struct {
	ID        int64
	OwnerID   *string
	OwnerType string
	Artist    *Artist
}

var Artists = ant.Fields[Artist]()
var Reviews = ant.Fields[Review]()

func (Artist) Configure(b *ant.ModelBuilder[Artist]) {
	b.HasMany(&Artists.Reviews).ForeignKey(&Reviews.OwnerID).Morph(&Reviews.OwnerType, "artist")
}

func (Review) Configure(b *ant.ModelBuilder[Review]) {
	b.BelongsTo(&Reviews.Artist).ForeignKey(&Reviews.OwnerID).Morph(&Reviews.OwnerType, "artist")
}

func TestRelationWithIntegerAndTextKeys(t *testing.T) {
	type GalleryDB struct {
		ant.Context
		Artists ant.Table[Artist]
		Reviews ant.Table[Review]
	}

	_, err := ant.Wrap[GalleryDB](postgres.Dialect, nil)
	require.ErrorIs(t, err, ant.ErrBadSchema)
	require.ErrorContains(t, err, "Artist.Reviews")
	require.ErrorContains(t, err, "Review.Artist")
	require.ErrorContains(t, err, "Artist.ID (uint)")
	require.ErrorContains(t, err, "Review.OwnerID (*string)")
}

type numericKey string

func (k numericKey) Value() (driver.Value, error) {
	return strconv.ParseInt(string(k), 10, 64)
}

func (k *numericKey) Scan(src any) error {
	var n sql.NullInt64
	if err := n.Scan(src); err != nil {
		return err
	}

	*k = numericKey(strconv.FormatInt(n.Int64, 10))

	return nil
}

type Reviewer struct {
	ID      int64
	Ratings []Rating
	Topics  []Topic
}

type Rating struct {
	ID         int64
	ReviewerID numericKey
}

var Reviewers = ant.Fields[Reviewer]()
var Ratings = ant.Fields[Rating]()

func (Reviewer) Configure(b *ant.ModelBuilder[Reviewer]) {
	b.HasMany(&Reviewers.Ratings).ForeignKey(&Ratings.ReviewerID)
	b.ManyToMany(&Reviewers.Topics).Through("reviewer_topics")
}

func (Rating) Configure(b *ant.ModelBuilder[Rating]) {
	b.Column(&Ratings.ReviewerID).Type("bigint")
}

func TestRelationKeyStorageTypes(t *testing.T) {
	type ReviewDB struct {
		ant.Context
		Reviewers ant.Table[Reviewer]
		Ratings   ant.Table[Rating]
		Topics    ant.Table[Topic]
	}

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		ctx := t.Context()
		db := fixture.Open[ReviewDB](t, target)
		require.NoError(t, db.EnsureCreated(ctx))

		reviewer := &Reviewer{}
		topic := &Topic{ID: "go"}

		require.NoError(t, db.Reviewers.Insert(ctx, reviewer))
		require.NoError(t, db.Topics.Insert(ctx, topic))

		rating := &Rating{ReviewerID: numericKey(strconv.FormatInt(reviewer.ID, 10))}
		require.NoError(t, db.Ratings.Insert(ctx, rating))
		require.NoError(t, ant.Link(ctx, db, reviewer, &Reviewers.Topics, topic))

		got, err := db.Reviewers.Include(&Reviewers.Ratings).Include(&Reviewers.Topics).Single(ctx)
		require.NoError(t, err)
		require.Equal(t, []Rating{*rating}, got.Ratings)
		require.Equal(t, []Topic{*topic}, got.Topics)
	})
}
