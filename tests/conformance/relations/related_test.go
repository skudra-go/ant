package relations

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type (
	// RelNote has tags, other notes it refers to, and a subject of one of two
	// types with keys of their own.
	RelNote struct {
		ID          int64
		Text        string
		SubjectID   int64
		SubjectType string
		Tags        []RelTag
		Refers      []RelNote
		Place       *RelPlace
		Author      *RelAuthor
	}

	RelTag struct {
		ID   int64
		Name string
	}

	// RelTagging joins notes to tags, and its filter says which rows are links.
	RelTagging struct {
		NoteID int64
		TagID  int64
		Hidden bool
	}

	// RelRefer joins notes to notes. Only one of its keys cascades, as SQL Server
	// takes no more to one table.
	RelRefer struct {
		ID     int64
		FromID int64
		From   *RelNote
		ToID   int64
		To     *RelNote
	}

	RelPlace struct {
		ID   int64
		Name string
	}

	// RelAuthor has lamps through its desks.
	RelAuthor struct {
		ID    int64
		Name  string
		Desks []RelDesk
		Lamps []RelLamp
	}

	RelDesk struct {
		ID       int64
		AuthorID int64
	}

	RelLamp struct {
		ID     int64
		DeskID int64
		Name   string
	}

	RelDB struct {
		ant.Context
		Notes    ant.Table[RelNote]
		Tags     ant.Table[RelTag]
		Taggings ant.Table[RelTagging]
		Refers   ant.Table[RelRefer]
		Places   ant.Table[RelPlace]
		Authors  ant.Table[RelAuthor]
		Desks    ant.Table[RelDesk]
		Lamps    ant.Table[RelLamp]
	}
)

var (
	RelNotes    = ant.Fields[RelNote]()
	RelTags     = ant.Fields[RelTag]()
	RelTaggings = ant.Fields[RelTagging]()
	RelRefers   = ant.Fields[RelRefer]()
	RelAuthors  = ant.Fields[RelAuthor]()
	RelDesks    = ant.Fields[RelDesk]()
	RelLamps    = ant.Fields[RelLamp]()
)

func (RelNote) Configure(b *ant.ModelBuilder[RelNote]) {
	b.ManyToMany(&RelNotes.Tags).Through("rel_taggings").PivotColumns("note_id", "tag_id")
	b.ManyToMany(&RelNotes.Refers).Through("rel_refers").PivotColumns("from_id", "to_id")

	b.BelongsTo(&RelNotes.Place).
		ForeignKey(&RelNotes.SubjectID).
		Morph(&RelNotes.SubjectType, "place")

	b.BelongsTo(&RelNotes.Author).
		ForeignKey(&RelNotes.SubjectID).
		Morph(&RelNotes.SubjectType, "author")
}

func (RelTagging) Configure(b *ant.ModelBuilder[RelTagging]) {
	b.CompositeKey(ant.F(&RelTaggings.NoteID), ant.F(&RelTaggings.TagID))

	b.Filter("shown", func(context.Context) ant.Cond {
		return ant.Eq(&RelTaggings.Hidden, false)
	})
}

func (RelRefer) Configure(b *ant.ModelBuilder[RelRefer]) {
	b.BelongsTo(&RelRefers.From).ForeignKey(&RelRefers.FromID).OnDelete(ant.Cascade)
	b.BelongsTo(&RelRefers.To).ForeignKey(&RelRefers.ToID).OnDelete(ant.NoAction)
}

func (RelAuthor) Configure(b *ant.ModelBuilder[RelAuthor]) {
	b.HasMany(&RelAuthors.Desks).ForeignKey(&RelDesks.AuthorID)
	b.HasManyThrough(&RelAuthors.Lamps, &RelDesks.AuthorID, &RelLamps.DeskID)
}

// Related compared the key of the related row with the owner's, whatever the
// relation, so note 1 linked to tags 2 and 3 had tag 1.
func TestConformanceRelatedThroughAJoinTable(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[RelDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		// The keys are 1, 2, 3 in every table.
		tags := []*RelTag{{Name: "a"}, {Name: "b"}, {Name: "c"}}

		notes := []*RelNote{
			{Text: "one", SubjectType: "place", SubjectID: 1},
			{Text: "two", SubjectType: "author", SubjectID: 1},
			{Text: "three", SubjectType: "place", SubjectID: 9},
		}

		for i := range tags {
			require.NoError(t, db.Tags.Insert(ctx, tags[i]))
			require.NoError(t, db.Notes.Insert(ctx, notes[i]))
		}

		one, two, three := notes[0], notes[1], notes[2]

		require.NoError(t, ant.Link(ctx, db, one, &RelNotes.Tags, tags[1], tags[2]))
		require.NoError(t, ant.Link(ctx, db, two, &RelNotes.Tags, tags[0]))
		require.NoError(t, ant.Link(ctx, db, one, &RelNotes.Refers, two, three))
		require.NoError(t, ant.Link(ctx, db, two, &RelNotes.Refers, one))

		names := func(q *ant.Query[RelTag]) []string {
			t.Helper()

			rows, err := q.OrderBy(&RelTags.Name).All(ctx)
			require.NoError(t, err)

			out := make([]string, len(rows))

			for i, row := range rows {
				out[i] = row.Name
			}

			return out
		}

		require.Equal(t, []string{"b", "c"}, names(ant.Related(db, one, &RelNotes.Tags)))
		require.Equal(t, []string{"a"}, names(ant.Related(db, two, &RelNotes.Tags)))
		require.Empty(t, names(ant.Related(db, three, &RelNotes.Tags)))

		refined := ant.Related(db, one, &RelNotes.Tags).Where(ant.Ne(&RelTags.Name, "b"))
		require.Equal(t, []string{"c"}, names(refined))

		n, err := ant.Related(db, one, &RelNotes.Tags).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		page, err := ant.Related(db, one, &RelNotes.Tags).
			OrderBy(&RelTags.Name).
			Offset(1).
			Limit(1).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, "c", page[0].Name)

		// A join row that its model hides links nothing.
		_, err = db.Taggings.Where(ant.Eq(&RelTaggings.TagID, tags[1].ID)).
			Update(ctx, ant.Set(&RelTaggings.Hidden, true))
		require.NoError(t, err)
		require.Equal(t, []string{"c"}, names(ant.Related(db, one, &RelNotes.Tags)))

		// A relation of a table to itself.
		refers, err := ant.Related(db, one, &RelNotes.Refers).OrderBy(&RelNotes.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, refers, 2)
		require.Equal(t, "two", refers[0].Text)
		require.Equal(t, "three", refers[1].Text)

		// A bulk write reaches the linked rows and no others.
		n, err = ant.Related(db, one, &RelNotes.Refers).
			Update(ctx, ant.Set(&RelNotes.Text, "cited"))
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		n, err = db.Notes.Where(ant.Eq(&RelNotes.Text, "cited"), ant.Gt(&RelNotes.ID, one.ID)).
			Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)
	})
}

// A relation through a table in between crosses that table.
func TestConformanceRelatedThroughAModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[RelDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		first, second := &RelAuthor{Name: "first"}, &RelAuthor{Name: "second"}
		require.NoError(t, db.Authors.Insert(ctx, first))
		require.NoError(t, db.Authors.Insert(ctx, second))

		// The first desk is the second author's.
		for _, author := range []*RelAuthor{second, first, first} {
			desk := &RelDesk{AuthorID: author.ID}
			require.NoError(t, db.Desks.Insert(ctx, desk))
			require.NoError(t, db.Lamps.Insert(ctx, &RelLamp{DeskID: desk.ID, Name: author.Name}))
		}

		lamps, err := ant.Related(db, first, &RelAuthors.Lamps).All(ctx)
		require.NoError(t, err)
		require.Len(t, lamps, 2)

		for _, lamp := range lamps {
			require.Equal(t, "first", lamp.Name)
		}

		n, err := ant.Related(db, first, &RelAuthors.Lamps).Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		left, err := db.Lamps.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "second", left.Name)
	})
}

// A polymorphic key names a row of the model its type says, and no other.
func TestConformanceRelatedOneOfAnotherType(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[RelDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		place, author := &RelPlace{Name: "Riga"}, &RelAuthor{Name: "Ann"}
		require.NoError(t, db.Places.Insert(ctx, place))
		require.NoError(t, db.Authors.Insert(ctx, author))
		require.Equal(t, place.ID, author.ID, "the point of the test")

		note := &RelNote{SubjectType: "author", SubjectID: author.ID}
		require.NoError(t, db.Notes.Insert(ctx, note))

		found, err := ant.RelatedOne(db, note, &RelNotes.Author).Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "Ann", found.Name)

		n, err := ant.RelatedOne(db, note, &RelNotes.Place).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, n)
	})
}

// A has-one with Latest or Oldest is one row of many, which RelatedOne reads and
// writes alone.
func TestConformanceRelatedOneThatPicks(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openPicked(t, target)

		shops, err := db.Shops.OrderBy(&PickShops.ID).
			IncludeOne(&PickShops.Last).
			IncludeOne(&PickShops.LastPaid).
			IncludeOne(&PickShops.LastItem).
			All(ctx)
		require.NoError(t, err)

		for _, shop := range shops {
			last, err := ant.RelatedOne(db, shop, &PickShops.Last).All(ctx)
			require.NoError(t, err)
			requirePicked(t, shop.Last, last)

			paid, err := ant.RelatedOne(db, shop, &PickShops.LastPaid).All(ctx)
			require.NoError(t, err)
			requirePicked(t, shop.LastPaid, paid)

			item, err := ant.RelatedOne(db, shop, &PickShops.LastItem).All(ctx)
			require.NoError(t, err)
			requirePicked(t, shop.LastItem, item)
		}

		n, err := ant.RelatedOne(db, shops[0], &PickShops.Last).
			Update(ctx, ant.Set(&PickOrders.Status, "seen"))
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		n, err = db.Orders.Where(ant.Eq(&PickOrders.Status, "seen")).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		_, err = ant.RelatedOne(db, shops[0], &PickShops.LastTag).All(ctx)
		require.ErrorIs(t, err, ant.ErrNotImplemented)
	})
}

// Of two rows that tie, every way to read the relation picks the one with the lower
// key, whatever order the database finds them in. IncludeOne left the tie to the
// database, which on MariaDB gave now one and now the other.
func TestConformancePickBreaksTiesByKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db := openPicked(t, target)

		const shops, first = 40, 100

		for i := range int64(shops) {
			shop := &PickShop{ID: first + i, RegionID: 1, Name: "tied"}
			require.NoError(t, db.Shops.Insert(ctx, shop))

			// The higher key is stored first.
			for _, id := range []int64{2, 1} {
				require.NoError(t, db.Orders.Insert(ctx, &PickOrder{
					ID:     first + 10*i + id,
					ShopID: shop.ID,
					Status: "paid",
					Rank:   7,
				}))
			}
		}

		tied := db.Shops.Where(ant.Gte(&PickShops.ID, first))

		included, err := tied.IncludeOne(&PickShops.Last).All(ctx)
		require.NoError(t, err)

		joined, err := tied.IncludeJoined(&PickShops.Last).All(ctx)
		require.NoError(t, err)
		require.Len(t, included, shops)
		require.Len(t, joined, shops)

		for _, shop := range slices.Concat(included, joined) {
			require.NotNil(t, shop.Last)
			require.Equal(t, first+10*(shop.ID-first)+1, shop.Last.ID)
		}
	})
}

// requirePicked checks that rows holds the row IncludeOne loaded, or none.
func requirePicked[T any](t *testing.T, want *T, rows []*T) {
	t.Helper()

	if want == nil {
		require.Empty(t, rows)

		return
	}

	require.Len(t, rows, 1)
	require.Equal(t, want, rows[0])
}
