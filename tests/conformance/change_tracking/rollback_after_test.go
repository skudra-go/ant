package change_tracking

import (
	"cmp"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Folder has pages it owns, and pins of two kinds that may outlive it. A pin has
// a version and a time, which a rollback puts back.
type Folder struct {
	ID      int64
	Name    string
	Pages   []FolderPage
	Pins    []FolderPin
	Starred []FolderPin
}

func (Folder) Configure(b *ant.ModelBuilder[Folder]) {
	b.HasMany(&Folders.Pages).ForeignKey(&FolderPages.FolderID)

	b.HasMany(&Folders.Pins).
		ForeignKey(&FolderPins.FolderID).
		Where(ant.Eq(&FolderPins.Kind, "plain")).
		OnDelete(ant.SetNull)

	b.HasMany(&Folders.Starred).
		ForeignKey(&FolderPins.FolderID).
		Where(ant.Eq(&FolderPins.Kind, "star")).
		OnDelete(ant.SetNull)
}

type FolderPage struct {
	ID       int64
	FolderID int64
	Title    string
	Position int
}

type FolderPin struct {
	ID        int64
	FolderID  *int64
	Kind      string
	Text      string
	Version   int `ant:"version"`
	UpdatedAt time.Time
}

type FolderDB struct {
	ant.Context
	Folders ant.Table[Folder]
	Pages   ant.Table[FolderPage]
	Pins    ant.Table[FolderPin]
}

var (
	Folders     = ant.Fields[Folder]()
	FolderPages = ant.Fields[FolderPage]()
	FolderPins  = ant.Fields[FolderPin]()
)

var errNoThanks = errors.New("no thanks")

// eachFolder gives fn a session that tracks two saved folders, on each database.
func eachFolder(t *testing.T, fn func(t *testing.T, db, s *FolderDB, one, two *Folder)) {
	t.Helper()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[FolderDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		s := ant.Session(db)

		one := &Folder{
			Name: "one",
			Pages: []FolderPage{
				{Title: "b", Position: 2},
				{Title: "a", Position: 1},
			},
			Pins: []FolderPin{{Kind: "plain", Text: "keep"}},
		}

		two := &Folder{Name: "two"}

		require.NoError(t, ant.Add(ctx, s, one))
		require.NoError(t, ant.Add(ctx, s, two))
		require.NoError(t, s.SaveChanges(ctx))

		fn(t, db, s, one, two)
	})
}

// A save moved a pin to another folder, and the rollback left the new folder's key
// in the pin. Moved back, its key then differed from its row's, which looked like
// an edit of the key, and the next save stored the pin in the folder it had left.
func TestConformanceMoveBackAfterARollback(t *testing.T) {
	eachFolder(t, func(t *testing.T, db, s *FolderDB, one, two *Folder) {
		ctx := t.Context()

		two.Pins, one.Pins = one.Pins, nil

		err := s.Tx(ctx, func(tx *FolderDB) error {
			require.NoError(t, tx.SaveChanges(ctx))
			require.Equal(t, two.ID, *two.Pins[0].FolderID)

			return errNoThanks
		})
		require.ErrorIs(t, err, errNoThanks)
		require.Equal(t, one.ID, *two.Pins[0].FolderID, "the key is the row's again")
		require.Equal(t, 1, two.Pins[0].Version)

		one.Pins, two.Pins = two.Pins, nil

		require.NoError(t, s.SaveChanges(ctx))

		pin, err := db.Pins.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, one.ID, *pin.FolderID)
	})
}

// The move can also stand after the rollback, and the next save makes it again.
func TestConformanceMoveSavedAgainAfterARollback(t *testing.T) {
	eachFolder(t, func(t *testing.T, db, s *FolderDB, one, two *Folder) {
		ctx := t.Context()

		two.Pins, one.Pins = one.Pins, nil

		err := s.Tx(ctx, func(tx *FolderDB) error {
			require.NoError(t, tx.SaveChanges(ctx))

			return errNoThanks
		})
		require.ErrorIs(t, err, errNoThanks)
		require.NoError(t, s.SaveChanges(ctx))

		pin, err := db.Pins.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, two.ID, *pin.FolderID)
		require.Equal(t, 2, pin.Version)
	})
}

// The value that a relation's condition gives its rows is put back too, and so is
// that of a save which failed.
func TestConformanceRelationValueAfterARollback(t *testing.T) {
	eachFolder(t, func(t *testing.T, db, s *FolderDB, one, _ *Folder) {
		ctx := t.Context()

		one.Starred, one.Pins = one.Pins, nil

		err := s.Tx(ctx, func(tx *FolderDB) error {
			require.NoError(t, tx.SaveChanges(ctx))
			require.Equal(t, "star", one.Starred[0].Kind)

			return errNoThanks
		})
		require.ErrorIs(t, err, errNoThanks)
		require.Equal(t, "plain", one.Starred[0].Kind)

		require.NoError(t, s.SaveChanges(ctx))

		pin, err := db.Pins.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "star", pin.Kind)
	})
}

// A new child that a rollback took back does not keep the key of the folder it was
// saved in, which the application never gave it.
func TestConformanceNewChildAfterARollback(t *testing.T) {
	eachFolder(t, func(t *testing.T, db, s *FolderDB, _, two *Folder) {
		ctx := t.Context()

		two.Pins = append(two.Pins, FolderPin{Text: "new"})

		err := s.Tx(ctx, func(tx *FolderDB) error {
			require.NoError(t, tx.SaveChanges(ctx))
			require.Equal(t, two.ID, *two.Pins[0].FolderID)

			return errNoThanks
		})
		require.ErrorIs(t, err, errNoThanks)
		require.Equal(t, FolderPin{Text: "new"}, two.Pins[0])

		alone := two.Pins[0]
		two.Pins = nil

		require.NoError(t, ant.Add(ctx, s, &alone))
		require.NoError(t, s.SaveChanges(ctx))

		pin, err := db.Pins.Where(ant.Eq(&FolderPins.Text, "new")).Single(ctx)
		require.NoError(t, err)
		require.Nil(t, pin.FolderID)
	})
}

// slices.Delete clears the memory of the pin it takes out. After a rollback the
// entry of the pin forgot its key, since that memory no longer held it, and the
// next save took the cleared memory for an edit: it wrote empty values over the
// row's.
func TestConformanceRemovedChildKeepsItsRowAfterARollback(t *testing.T) {
	eachFolder(t, func(t *testing.T, db, s *FolderDB, one, _ *Folder) {
		ctx := t.Context()

		err := s.Tx(ctx, func(tx *FolderDB) error {
			one.Pins[0].Text = "edited"

			require.NoError(t, tx.SaveChanges(ctx))

			one.Pins = slices.Delete(one.Pins, 0, 1)

			return errNoThanks
		})
		require.ErrorIs(t, err, errNoThanks)
		require.NoError(t, s.SaveChanges(ctx))

		pin, err := db.Pins.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "keep", pin.Text)
		require.Equal(t, "plain", pin.Kind)
		require.Nil(t, pin.FolderID, "it left the folder")
	})
}

// Sorting the pages moves each one to another's place. Remove finds the row of the
// place it is given, and the row that ant knew by that place is still tracked: it
// was forgotten, so its next edit failed the save as a row that was never loaded.
func TestConformanceRemoveFromASortedSlice(t *testing.T) {
	eachFolder(t, func(t *testing.T, db, s *FolderDB, one, _ *Folder) {
		ctx := t.Context()

		slices.SortFunc(one.Pages, func(a, b FolderPage) int {
			return cmp.Compare(a.Position, b.Position)
		})

		require.NoError(t, ant.Remove(ctx, s, &one.Pages[0]))

		one.Pages = slices.Delete(one.Pages, 0, 1)
		one.Pages[0].Title = "b2"

		require.NoError(t, s.SaveChanges(ctx))

		page, err := db.Pages.Single(ctx)
		require.NoError(t, err)
		require.Equal(t, "b2", page.Title)
	})
}

// A page that moved to another folder's slice can take the place of one that left
// it. Remove deleted the row that had been there, and kept the one it was given.
func TestConformanceRemoveFromAnothersPlace(t *testing.T) {
	eachFolder(t, func(t *testing.T, db, s *FolderDB, one, two *Folder) {
		ctx := t.Context()

		two.Pages = []FolderPage{{Title: "x"}, {Title: "y"}}

		require.NoError(t, s.SaveChanges(ctx))

		y := two.Pages[1]
		two.Pages = slices.Delete(two.Pages, 1, 2)
		one.Pages = append(one.Pages, y)

		b := one.Pages[0]
		one.Pages = slices.Delete(one.Pages, 0, 1)
		two.Pages = append(two.Pages, b)

		require.NoError(t, ant.Remove(ctx, s, &two.Pages[1]))
		two.Pages = two.Pages[:1]

		require.NoError(t, s.SaveChanges(ctx))

		titles, err := ant.Pluck(ctx, db.Pages.OrderBy(&FolderPages.Title), &FolderPages.Title)
		require.NoError(t, err)
		require.Equal(t, []string{"a", "x", "y"}, titles)
	})
}
