package change_tracking

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Binder is a tree in one table. It has one label, whose key is the binder's, and
// sheets, whose key holds the binder's.
type Binder struct {
	ID       int64
	Name     string
	ParentID *int64
	Parent   *Binder
	Children []Binder
	Label    *BinderLabel
	Seal     *BinderSeal
	Sheets   []BinderSheet
}

type BinderLabel struct {
	BinderID int64
	Text     string
}

type BinderSeal struct {
	ID       int64
	BinderID int64
	Color    string
}

type BinderSheet struct {
	BinderID int64
	Number   int
	Body     string
}

type BinderDB struct {
	ant.Context
	Binders ant.Table[Binder]
	Labels  ant.Table[BinderLabel]
	Seals   ant.Table[BinderSeal]
	Sheets  ant.Table[BinderSheet]
}

var (
	Binders      = ant.Fields[Binder]()
	BinderLabels = ant.Fields[BinderLabel]()
	BinderSeals  = ant.Fields[BinderSeal]()
	BinderSheets = ant.Fields[BinderSheet]()
)

func (Binder) Configure(b *ant.ModelBuilder[Binder]) {
	b.HasMany(&Binders.Children).ForeignKey(&Binders.ParentID)
	b.BelongsTo(&Binders.Parent).ForeignKey(&Binders.ParentID)
	b.HasOne(&Binders.Label).ForeignKey(&BinderLabels.BinderID).OnDelete(ant.Cascade)
	b.HasOne(&Binders.Seal).ForeignKey(&BinderSeals.BinderID).OnDelete(ant.Cascade)
	b.HasMany(&Binders.Sheets).ForeignKey(&BinderSheets.BinderID).OnDelete(ant.Cascade)
}

func (BinderLabel) Configure(b *ant.ModelBuilder[BinderLabel]) {
	b.Key(&BinderLabels.BinderID).NotGenerated()
}

func (BinderSheet) Configure(b *ant.ModelBuilder[BinderSheet]) {
	b.CompositeKey(ant.F(&BinderSheets.BinderID), ant.F(&BinderSheets.Number))
}

// withBinders runs test with the tables of BinderDB on each database.
func withBinders(t *testing.T, test func(t *testing.T, db *BinderDB)) {
	t.Helper()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[BinderDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(t.Context()))

		test(t, db)
	})
}

// loadBinder loads a binder with everything in it, two levels deep.
func loadBinder(t *testing.T, db *BinderDB, id int64) *Binder {
	t.Helper()

	whole := func(q *ant.Query[Binder]) *ant.Query[Binder] {
		return q.IncludeOne(&Binders.Label).
			IncludeOne(&Binders.Seal).
			Include(&Binders.Sheets, func(q *ant.Query[BinderSheet]) *ant.Query[BinderSheet] {
				return q.OrderBy(&BinderSheets.Number)
			})
	}

	b, err := whole(db.Binders.Query()).
		Include(&Binders.Children, func(q *ant.Query[Binder]) *ant.Query[Binder] {
			return whole(q).OrderBy(&Binders.ID)
		}).
		Find(t.Context(), id)
	require.NoError(t, err)

	return b
}

// saveTwice saves, and checks that a second save has nothing left to do or to undo.
func saveTwice(t *testing.T, db *BinderDB) {
	t.Helper()

	require.NoError(t, db.SaveChanges(t.Context()))

	pending, err := db.HasChanges(t.Context())
	require.NoError(t, err)
	require.False(t, pending, "a saved graph has nothing to write")
	require.NoError(t, db.SaveChanges(t.Context()))
}

// Rows put in place of loaded ones, as from a request body, are edits of the rows
// whose key they have, also where they leave out the part that is their parent's.
func TestConformanceRowsReplacedByTheirKey(t *testing.T) {
	withBinders(t, func(t *testing.T, db *BinderDB) {
		ctx := t.Context()

		seed := func(t *testing.T) (*BinderDB, *Binder) {
			t.Helper()

			b := &Binder{
				Name:   "b",
				Label:  &BinderLabel{Text: "old"},
				Seal:   &BinderSeal{Color: "red"},
				Sheets: []BinderSheet{{Number: 1, Body: "one"}, {Number: 2, Body: "two"}},
			}
			require.NoError(t, db.Binders.Insert(ctx, b))

			s := ant.Session(db)

			return s, loadBinder(t, s, b.ID)
		}

		t.Run("sheets without their binder's key", func(t *testing.T) {
			s, b := seed(t)
			b.Sheets = []BinderSheet{{Number: 1, Body: "new"}, {Number: 3, Body: "three"}}

			pending, err := s.HasChanges(ctx)
			require.NoError(t, err)
			require.True(t, pending)
			require.Zero(t, b.Sheets[0].BinderID, "HasChanges changes no entity")

			saveTwice(t, s)

			require.Equal(
				t,
				[]BinderSheet{
					{b.ID, 1, "new"},
					{b.ID, 3, "three"},
				},
				loadBinder(t, db, b.ID).Sheets,
			)

			require.Equal(t, b.ID, b.Sheets[0].BinderID)
		})

		t.Run("sheets that a rollback leaves as they were given", func(t *testing.T) {
			s, b := seed(t)
			b.Sheets = []BinderSheet{{Number: 1, Body: "new"}, {Number: 3, Body: "three"}}

			undone := errors.New("undone")
			err := s.Tx(ctx, func(tx *BinderDB) error {
				require.NoError(t, tx.SaveChanges(ctx))

				return undone
			})
			require.ErrorIs(t, err, undone)
			require.Equal(t, []BinderSheet{{0, 1, "new"}, {0, 3, "three"}}, b.Sheets)

			saveTwice(t, s)

			require.Equal(
				t,
				[]BinderSheet{
					{b.ID, 1, "new"},
					{b.ID, 3, "three"},
				},
				loadBinder(t, db, b.ID).Sheets,
			)
		})

		t.Run("a graph given to TrackGraph", func(t *testing.T) {
			_, b := seed(t)
			s := ant.Session(db)

			body := &Binder{ID: b.ID, Name: "b", Sheets: []BinderSheet{{Number: 2, Body: "new"}}}
			require.NoError(t, ant.TrackGraph(ctx, s, body, func(ant.GraphNode) ant.State {
				return ant.Modified
			}))

			require.NoError(t, s.SaveChanges(ctx))

			require.Equal(
				t,
				[]BinderSheet{
					{b.ID, 1, "one"},
					{b.ID, 2, "new"},
				},
				loadBinder(t, db, b.ID).Sheets,
			)
		})

		for name, label := range map[string]func(b *Binder) *BinderLabel{
			"a label with its key": func(b *Binder) *BinderLabel {
				return &BinderLabel{b.ID, "new"}
			},
			"a label without its key": func(*Binder) *BinderLabel {
				return &BinderLabel{Text: "new"}
			},
		} {
			t.Run(name, func(t *testing.T) {
				s, b := seed(t)
				b.Label = label(b)

				saveTwice(t, s)

				require.Equal(t, &BinderLabel{b.ID, "new"}, loadBinder(t, db, b.ID).Label)

				// It is the tracked one now.
				b.Label.Text = "newer"

				saveTwice(t, s)

				require.Equal(t, "newer", loadBinder(t, db, b.ID).Label.Text)
			})
		}

		for name, seal := range map[string]func(b *Binder) *BinderSeal{
			"a seal with both keys": func(b *Binder) *BinderSeal {
				return &BinderSeal{b.Seal.ID, b.ID, "blue"}
			},
			"a seal with its own key": func(b *Binder) *BinderSeal {
				return &BinderSeal{ID: b.Seal.ID, Color: "blue"}
			},
		} {
			t.Run(name, func(t *testing.T) {
				s, b := seed(t)
				id := b.Seal.ID
				b.Seal = seal(b)

				saveTwice(t, s)

				require.Equal(t, &BinderSeal{id, b.ID, "blue"}, loadBinder(t, db, b.ID).Seal)
			})
		}

		t.Run("a seal that then goes to another binder", func(t *testing.T) {
			s, b := seed(t)
			_, other := seed(t)
			to := loadBinder(t, s, other.ID)
			id := b.Seal.ID

			to.Seal, b.Seal = &BinderSeal{ID: id, Color: "blue"}, nil

			saveTwice(t, s)

			require.Nil(t, loadBinder(t, db, b.ID).Seal)
			require.Equal(t, &BinderSeal{id, to.ID, "blue"}, loadBinder(t, db, to.ID).Seal)
		})
	})
}

// A row belongs to the parent that holds it, whatever else in memory still refers to the
// one it left.
func TestConformanceRowsMovedToAnotherParent(t *testing.T) {
	withBinders(t, func(t *testing.T, db *BinderDB) {
		ctx := t.Context()

		parentOf := func(t *testing.T, id int64) *int64 {
			t.Helper()

			b, err := db.Binders.Find(ctx, id)
			require.NoError(t, err)

			return b.ParentID
		}

		// The copy came with a pointer to its old parent, which put the row back: at
		// once, or with the save after.
		for name, tracked := range map[string]bool{
			"a copy of a row the session holds":      true,
			"a copy of a row read with tracking off": false,
		} {
			t.Run(name, func(t *testing.T) {
				from := &Binder{Name: "from", Children: []Binder{{Name: "child"}}}
				to := &Binder{Name: "to"}
				require.NoError(t, db.Binders.Insert(ctx, from, to))

				s := ant.Session(db)
				reader := db

				if tracked {
					reader = s
				}

				child, err := reader.Binders.IncludeOne(&Binders.Parent).
					Find(ctx, from.Children[0].ID)
				require.NoError(t, err)
				require.NotNil(t, child.Parent)

				into, err := s.Binders.Find(ctx, to.ID)
				require.NoError(t, err)

				into.Children = append(into.Children, *child)

				require.NoError(t, s.SaveChanges(ctx))
				require.Equal(t, &to.ID, parentOf(t, child.ID))

				saveTwice(t, s)
				require.Equal(t, &to.ID, parentOf(t, child.ID))
			})
		}

		t.Run("a key set beside an emptied pointer", func(t *testing.T) {
			from := &Binder{Name: "from", Children: []Binder{{Name: "child"}}}
			to := &Binder{Name: "to"}
			require.NoError(t, db.Binders.Insert(ctx, from, to))

			s := ant.Session(db)
			child, err := s.Binders.IncludeOne(&Binders.Parent).Find(ctx, from.Children[0].ID)
			require.NoError(t, err)

			// As a handler does that overwrites the row with what it decoded.
			*child = Binder{ID: child.ID, Name: "edited", ParentID: &to.ID}

			saveTwice(t, s)
			require.Equal(t, &to.ID, parentOf(t, child.ID))
		})

		// Only the new root is known to the session, and what it holds is found from it.
		t.Run("a new parent below a new parent", func(t *testing.T) {
			b := &Binder{
				Name:     "b",
				Label:    &BinderLabel{Text: "label"},
				Seal:     &BinderSeal{Color: "red"},
				Children: []Binder{{Name: "child"}},
			}
			require.NoError(t, db.Binders.Insert(ctx, b))

			s := ant.Session(db)
			b = loadBinder(t, s, b.ID)
			seal, child := b.Seal.ID, b.Children[0].ID

			root := &Binder{
				Name: "root",
				Children: []Binder{{
					Name:     "inner",
					Seal:     b.Seal,
					Children: []Binder{b.Children[0]},
				}},
			}

			b.Seal, b.Children = nil, nil

			require.NoError(t, ant.Add(ctx, s, root))
			saveTwice(t, s)

			inner := loadBinder(t, db, root.Children[0].ID)
			require.NotNil(t, inner.Seal)
			require.Equal(t, seal, inner.Seal.ID)
			require.Equal(t, &inner.ID, parentOf(t, child))
		})
	})
}

// The memory of an element holds another row once its slice shifted, and what is found
// there is not of the row it held.
func TestConformanceShiftedElements(t *testing.T) {
	withBinders(t, func(t *testing.T, db *BinderDB) {
		ctx := t.Context()

		// tree stores a root with a middle binder, which holds three full ones, and
		// loads it all with one query, which reads each level before the one above it.
		tree := func(t *testing.T) (s *BinderDB, middle *Binder) {
			t.Helper()

			full := func(name string) Binder {
				return Binder{
					Name:   name,
					Label:  &BinderLabel{Text: name},
					Seal:   &BinderSeal{Color: name},
					Sheets: []BinderSheet{{Number: 1, Body: name}, {Number: 2, Body: name}},
				}
			}

			root := &Binder{
				Name: "root",
				Children: []Binder{{
					Name:     "middle",
					Children: []Binder{full("first"), full("second"), full("third")},
				}},
			}
			require.NoError(t, db.Binders.Insert(ctx, root))

			s = ant.Session(db)

			loaded, err := s.Binders.Include(&Binders.Children, func(q *ant.Query[Binder]) *ant.Query[Binder] {
				return q.Include(&Binders.Children, func(q *ant.Query[Binder]) *ant.Query[Binder] {
					return q.IncludeOne(&Binders.Label).
						IncludeOne(&Binders.Seal).
						Include(&Binders.Sheets).
						OrderBy(&Binders.ID)
				})
			}).
				Find(ctx, root.ID)
			require.NoError(t, err)

			return s, &loaded.Children[0]
		}

		// The binder taken out was compared with what its neighbor holds, and its
		// sheets, label and seal were deleted as if they had been taken out of it.
		t.Run("a row taken out keeps what it holds", func(t *testing.T) {
			for at := range 3 {
				s, middle := tree(t)
				out := middle.Children[at].ID

				middle.Children = slices.Delete(middle.Children, at, at+1)
				middle.Children = append(middle.Children, Binder{Name: "fourth"})

				saveTwice(t, s)

				got := loadBinder(t, db, out)
				require.Nil(t, got.ParentID)
				require.NotNil(t, got.Label)
				require.NotNil(t, got.Seal)
				require.Len(t, got.Sheets, 2)

				held := loadBinder(t, db, middle.ID).Children
				require.Len(t, held, 3)

				for _, b := range held[:2] {
					require.Equal(t, b.Name, b.Label.Text)
					require.Equal(t, b.Name, b.Seal.Color)
					require.Len(t, b.Sheets, 2)
				}
			}
		})

		// The memory the slice had before the append still held the row, with what was in
		// it then, and the save went by that.
		t.Run("a row that an append moved is edited", func(t *testing.T) {
			s, middle := tree(t)
			middle.Children = slices.Clip(middle.Children)
			middle.Children = append(middle.Children, Binder{Name: "fourth"})

			first := &middle.Children[0]
			first.Sheets = slices.Delete(first.Sheets, 0, 1)
			first.Seal = &BinderSeal{Color: "new"}
			first.Label = nil

			saveTwice(t, s)

			got := loadBinder(t, db, first.ID)
			require.Nil(t, got.Label)
			require.Equal(t, "new", got.Seal.Color)
			require.Equal(t, []BinderSheet{{first.ID, 2, "first"}}, got.Sheets)

			seals, err := db.Seals.Where(ant.Eq(&BinderSeals.BinderID, first.ID)).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, seals)
		})

		// A cut that makes a new slice leaves the old one whole, in the memory the element
		// had before the append. The save found the missing rows there, and kept them.
		t.Run("a row that an append moved loses what it holds", func(t *testing.T) {
			s, middle := tree(t)
			middle.Children = append(slices.Clip(middle.Children), Binder{Name: "fourth"})

			first := &middle.Children[0]
			first.Sheets = slices.Concat(first.Sheets[:0], first.Sheets[1:])

			saveTwice(t, s)

			require.Equal(
				t,
				[]BinderSheet{{first.ID, 2, "first"}},
				loadBinder(t, db, first.ID).Sheets,
			)

			// The same for a binder that a save of this session wrote.
			middle.Children = append(middle.Children, Binder{
				Name:     "fifth",
				Children: []Binder{{Name: "low"}, {Name: "lower"}},
			})

			saveTwice(t, s)

			last := len(middle.Children) - 1
			low := middle.Children[last].Children[0].ID
			middle.Children = append(slices.Clip(middle.Children), Binder{Name: "sixth"})
			fifth := &middle.Children[last]
			fifth.Children = slices.Concat(fifth.Children[1:])

			saveTwice(t, s)
			require.Nil(t, loadBinder(t, db, low).ParentID)
			require.Len(t, loadBinder(t, db, fifth.ID).Children, 1)
		})

		// Every later save of the session said that a key was changed.
		t.Run("a slice that was not loaded", func(t *testing.T) {
			for at := range 3 {
				root := &Binder{Name: "root"}
				loose := []*Binder{{Name: "a"}, {Name: "b"}, {Name: "c"}}

				require.NoError(t, db.Binders.Insert(ctx, root))
				require.NoError(t, db.Binders.Insert(ctx, loose...))

				s := ant.Session(db)
				root, err := s.Binders.Find(ctx, root.ID)
				require.NoError(t, err)

				for _, b := range loose {
					root.Children = append(root.Children, *b)
				}

				require.NoError(t, s.SaveChanges(ctx))

				root.Children = slices.Delete(root.Children, at, at+1)
				root.Children[0].Name = "edited"
				edited := root.Children[0].ID

				saveTwice(t, s)

				got, err := db.Binders.Find(ctx, edited)
				require.NoError(t, err)
				require.Equal(t, "edited", got.Name)

				require.Len(
					t,
					loadBinder(t, db, root.ID).Children,
					3,
					"it was not known to hold them",
				)
			}
		})
	})
}
