package keys_and_identity

import (
	"database/sql/driver"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// AccountNo is a key whose Value method has a pointer receiver, over a pointer.
type AccountNo struct{ s *string }

func accountNo(s string) AccountNo { return AccountNo{s: &s} }

func (n *AccountNo) Value() (driver.Value, error) {
	if n == nil || n.s == nil {
		return nil, nil
	}

	return *n.s, nil
}

func (n *AccountNo) Scan(src any) error {
	text, err := keyText(src)
	n.s = &text

	return err
}

// Digest is one that holds a slice, so it can't be a map key itself.
type Digest struct{ b []byte }

func (d *Digest) Value() (driver.Value, error) { return string(d.b), nil }

func (d *Digest) Scan(src any) error {
	text, err := keyText(src)
	d.b = []byte(text)

	return err
}

func keyText(src any) (string, error) {
	switch src := src.(type) {
	case string:
		return src, nil
	case []byte:
		return string(src), nil
	}

	return "", fmt.Errorf("cannot scan %T into a key", src)
}

type Ledger struct {
	ID      AccountNo
	Name    string
	Entries []LedgerEntry
}

func (Ledger) Configure(b *ant.ModelBuilder[Ledger]) {
	b.Column(&Ledgers.ID).Type("varchar(20)")
}

// LedgerEntry refers to its ledger, and to the one it was moved from.
type LedgerEntry struct {
	ID          int64
	LedgerID    AccountNo
	MovedFromID *AccountNo
	Ledger      *Ledger
	MovedFrom   *Ledger
}

func (LedgerEntry) Configure(b *ant.ModelBuilder[LedgerEntry]) {
	b.Column(&LedgerEntries.LedgerID).Type("varchar(20)")
	b.Column(&LedgerEntries.MovedFromID).Type("varchar(20)")
}

// Drawer has folders that can be in none.
type Drawer struct {
	ID      AccountNo
	Folders []Folder
}

func (Drawer) Configure(b *ant.ModelBuilder[Drawer]) {
	b.Column(&Drawers.ID).Type("varchar(20)")
}

type Folder struct {
	ID       int64
	DrawerID AccountNo
	Drawer   *Drawer
}

func (Folder) Configure(b *ant.ModelBuilder[Folder]) {
	b.Column(&Folders.DrawerID).Type("varchar(20)").Nullable()
}

type Blob struct {
	ID     Digest
	Chunks []BlobChunk
}

func (Blob) Configure(b *ant.ModelBuilder[Blob]) {
	b.Column(&Blobs.ID).Type("varchar(20)")
}

type BlobChunk struct {
	ID     int64
	BlobID Digest
}

func (BlobChunk) Configure(b *ant.ModelBuilder[BlobChunk]) {
	b.Column(&BlobChunks.BlobID).Type("varchar(20)")
}

var (
	Ledgers       = ant.Fields[Ledger]()
	LedgerEntries = ant.Fields[LedgerEntry]()
	Drawers       = ant.Fields[Drawer]()
	Folders       = ant.Fields[Folder]()
	Blobs         = ant.Fields[Blob]()
	BlobChunks    = ant.Fields[BlobChunk]()
)

type LedgerDB struct {
	ant.Context
	Ledgers ant.Table[Ledger]
	Entries ant.Table[LedgerEntry]
	Drawers ant.Table[Drawer]
	Folders ant.Table[Folder]
	Blobs   ant.Table[Blob]
	Chunks  ant.Table[BlobChunk]
}

// A key is what its Value method gives, also when that has a pointer receiver:
// the struct itself was the key, so its pointers were compared and Include found
// no rows, and one that holds a slice panicked (#862).
func TestConformanceKeysOfPointerValuers(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Wrap[LedgerDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		first, second := accountNo("AC-1"), accountNo("AC-2")

		_, err = db.Ledgers.InsertMany(
			ctx,
			[]*Ledger{{ID: first, Name: "Main"}, {ID: second, Name: "Old"}},
		)
		require.NoError(t, err)

		moved := accountNo("AC-2")
		_, err = db.Entries.InsertMany(ctx, []*LedgerEntry{
			{LedgerID: accountNo("AC-1")},
			{LedgerID: accountNo("AC-1"), MovedFromID: &moved},
		})
		require.NoError(t, err)

		t.Run("Include a has-many", func(t *testing.T) {
			ledgers, err := db.Ledgers.Include(&Ledgers.Entries).OrderBy(&Ledgers.Name).All(ctx)
			require.NoError(t, err)
			require.Len(t, ledgers, 2)
			require.Len(t, ledgers[0].Entries, 2)
			require.Empty(t, ledgers[1].Entries)
		})

		t.Run("IncludeOne a belongs-to", func(t *testing.T) {
			entries, err := db.Entries.
				IncludeOne(&LedgerEntries.Ledger).
				IncludeOne(&LedgerEntries.MovedFrom).
				OrderBy(&LedgerEntries.ID).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, entries, 2)
			require.NotNil(t, entries[0].Ledger)
			require.Equal(t, "Main", entries[0].Ledger.Name)
			require.Nil(t, entries[0].MovedFrom)
			require.NotNil(t, entries[1].MovedFrom)
			require.Equal(t, "Old", entries[1].MovedFrom.Name)
		})

		t.Run("a session holds a row once", func(t *testing.T) {
			s := ant.Session(db)

			before, err := s.Ledgers.Find(ctx, first)
			require.NoError(t, err)

			again, err := s.Ledgers.Where(ant.Eq(&Ledgers.Name, "Main")).First(ctx)
			require.NoError(t, err)
			require.Same(t, before, again)
		})

		t.Run("a session saves a ledger with its entries", func(t *testing.T) {
			s := ant.Session(db)

			require.NoError(t, ant.Add(ctx, s, &Ledger{
				ID:      accountNo("AC-3"),
				Name:    "New",
				Entries: []LedgerEntry{{}, {}},
			}))

			require.NoError(t, s.SaveChanges(ctx))

			ledger, err := db.Ledgers.Include(&Ledgers.Entries).Find(ctx, accountNo("AC-3"))
			require.NoError(t, err)
			require.Len(t, ledger.Entries, 2)
		})

		// Clearing either side sets a foreign key that can be NULL to NULL. The type was
		// taken for one that can't store it, and the folder was deleted.
		for _, tt := range []struct {
			name  string
			clear func(t *testing.T, s *LedgerDB, id AccountNo)
		}{
			{"the children", func(t *testing.T, s *LedgerDB, id AccountNo) {
				drawer, err := s.Drawers.Include(&Drawers.Folders).Find(ctx, id)
				require.NoError(t, err)
				require.Len(t, drawer.Folders, 1)

				drawer.Folders = nil
			}},
			{"the parent", func(t *testing.T, s *LedgerDB, id AccountNo) {
				folders, err := s.Folders.
					Where(ant.Eq(&Folders.DrawerID, id)).
					IncludeOne(&Folders.Drawer).
					All(ctx)
				require.NoError(t, err)
				require.Len(t, folders, 1)
				require.NotNil(t, folders[0].Drawer)

				folders[0].Drawer = nil
			}},
		} {
			t.Run("clearing "+tt.name, func(t *testing.T) {
				id := accountNo(tt.name)
				require.NoError(t, db.Drawers.Insert(ctx, &Drawer{ID: id}))
				require.NoError(t, db.Folders.Insert(ctx, &Folder{DrawerID: id}))

				before, err := db.Folders.Count(ctx)
				require.NoError(t, err)

				s := ant.Session(db)
				tt.clear(t, s, id)
				require.NoError(t, s.SaveChanges(ctx))

				after, err := db.Folders.Count(ctx)
				require.NoError(t, err)
				require.Equal(t, before, after, "the folder is kept")

				held, err := db.Folders.Where(ant.Eq(&Folders.DrawerID, id)).Count(ctx)
				require.NoError(t, err)
				require.Zero(t, held, "in no drawer")
			})
		}

		t.Run("a cursor holds what the key stores", func(t *testing.T) {
			for _, no := range []string{"PG-1", "PG-2", "PG-3"} {
				ledger := &Ledger{ID: accountNo(no), Name: "paged"}
				require.NoError(t, db.Ledgers.Insert(ctx, ledger))
			}

			var (
				read   []string
				cursor string
			)

			for range 4 {
				page, err := db.Ledgers.Where(ant.Eq(&Ledgers.Name, "paged")).
					Order(ant.Col(&Ledgers.ID).Asc()).
					After(ctx, cursor, 1)
				require.NoError(t, err)

				for _, ledger := range page.Items {
					read = append(read, *ledger.ID.s)
				}

				if cursor = page.Next; cursor == "" {
					break
				}
			}

			require.Equal(t, []string{"PG-1", "PG-2", "PG-3"}, read)
		})

		t.Run("a key that holds a slice", func(t *testing.T) {
			require.NoError(t, db.Blobs.Insert(ctx, &Blob{ID: Digest{b: []byte("ab12")}}))
			require.NoError(t, db.Chunks.Insert(ctx, &BlobChunk{BlobID: Digest{b: []byte("ab12")}}))

			blobs, err := db.Blobs.Include(&Blobs.Chunks).All(ctx)
			require.NoError(t, err)
			require.Len(t, blobs, 1)
			require.Len(t, blobs[0].Chunks, 1)
		})
	})
}

// PlotNo is a key whose Value method doesn't expect one that holds nothing.
type PlotNo struct{ s *string }

func plotNo(s string) PlotNo { return PlotNo{s: &s} }

func (n *PlotNo) Value() (driver.Value, error) { return *n.s, nil }

func (n *PlotNo) Scan(src any) error {
	text, err := keyText(src)
	n.s = &text

	return err
}

type Plot struct {
	ID   PlotNo
	Name string
	Beds []Bed
}

func (Plot) Configure(b *ant.ModelBuilder[Plot]) {
	b.Column(&Plots.ID).Type("varchar(20)")
}

type Bed struct {
	ID     int64
	PlotID PlotNo
}

func (Bed) Configure(b *ant.ModelBuilder[Bed]) {
	b.Column(&Beds.PlotID).Type("varchar(20)")
}

var (
	Plots = ant.Fields[Plot]()
	Beds  = ant.Fields[Bed]()
)

type PlotDB struct {
	ant.Context
	Plots ant.Table[Plot]
	Beds  ant.Table[Bed]
}

// What the zero value of a type stores is asked when the schema is made and when a
// session clears a relation, and a Value method that reads through a nil pointer
// panicked there (#862).
func TestConformanceKeysOfUnguardedPointerValuers(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Wrap[PlotDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NotPanics(t, func() { err = db.EnsureCreated(ctx) })
		require.NoError(t, err)

		require.NoError(t, db.Plots.Insert(ctx, &Plot{ID: plotNo("P-1"), Name: "North"}))
		require.NoError(t, db.Beds.Insert(ctx, &Bed{PlotID: plotNo("P-1")}))

		s := ant.Session(db)
		plot, err := s.Plots.Include(&Plots.Beds).Find(ctx, plotNo("P-1"))
		require.NoError(t, err)
		require.Len(t, plot.Beds, 1)

		// The key can't be NULL, so a bed in no plot is deleted.
		plot.Beds = nil

		require.NotPanics(t, func() { err = s.SaveChanges(ctx) })
		require.NoError(t, err)

		left, err := db.Beds.Count(ctx)
		require.NoError(t, err)
		require.Zero(t, left)
	})
}
