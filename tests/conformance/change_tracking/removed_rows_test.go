package change_tracking

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// A row the application removes is deleted, whichever struct for it is given to Remove,
// and wherever its relation went: taken out of its slice, or moved to another parent
// that is removed too.
func TestConformanceRowsRemovedWhileMoving(t *testing.T) {
	withBinders(t, func(t *testing.T, db *BinderDB) {
		ctx := t.Context()

		seed := func(t *testing.T) (*BinderDB, *Binder) {
			t.Helper()

			b := &Binder{
				Name: "b",
				Children: []Binder{
					{Name: "x", Seal: &BinderSeal{Color: "red"}},
					{Name: "y"},
					{Name: "z"},
				},
			}
			require.NoError(t, db.Binders.Insert(ctx, b))

			s := ant.Session(db)

			return s, loadBinder(t, s, b.ID)
		}

		names := func(t *testing.T, ids ...int64) []string {
			t.Helper()

			found := []string{}

			for _, id := range ids {
				b, err := db.Binders.Find(ctx, id)
				if err == nil {
					found = append(found, b.Name)
				}
			}

			return found
		}

		for name, remove := range map[string]func(s *BinderDB, b *Binder) error{
			"a copy, before it leaves the slice": func(s *BinderDB, b *Binder) error {
				y := b.Children[1]
				if err := ant.Remove(ctx, s, &y); err != nil {
					return err
				}

				b.Children = slices.Delete(b.Children, 1, 2)

				return nil
			},
			"a copy, after it left the slice": func(s *BinderDB, b *Binder) error {
				y := b.Children[1]
				b.Children = slices.Delete(b.Children, 1, 2)

				return ant.Remove(ctx, s, &y)
			},
			"a copy, after a cut that leaves its memory": func(s *BinderDB, b *Binder) error {
				y := b.Children[1]
				b.Children = slices.Concat(b.Children[:1], b.Children[2:])

				return ant.Remove(ctx, s, &y)
			},
			"a copy, while the slice still has it": func(s *BinderDB, b *Binder) error {
				y := b.Children[1]

				return ant.Remove(ctx, s, &y)
			},
			"the element, then out of the slice": func(s *BinderDB, b *Binder) error {
				if err := ant.Remove(ctx, s, &b.Children[1]); err != nil {
					return err
				}

				b.Children = slices.Delete(b.Children, 1, 2)

				return nil
			},
			"by its key": func(s *BinderDB, b *Binder) error {
				y := &Binder{ID: b.Children[1].ID}
				b.Children = slices.Delete(b.Children, 1, 2)

				return ant.Remove(ctx, s, y)
			},
		} {
			t.Run(name, func(t *testing.T) {
				s, b := seed(t)
				x, y, z := b.Children[0].ID, b.Children[1].ID, b.Children[2].ID

				require.NoError(t, remove(s, b))
				require.NoError(t, s.SaveChanges(ctx))
				require.Equal(t, []string{"x", "z"}, names(t, x, y, z))
			})
		}

		for name, cut := range map[string]func(s []Binder) []Binder{
			"moved, then the whole tree goes": func(s []Binder) []Binder {
				return slices.Delete(s, 0, 1)
			},
			"moved with its old memory left, then the whole tree goes": func(s []Binder) []Binder {
				return slices.Concat(s[1:])
			},
		} {
			t.Run(name, func(t *testing.T) {
				from := &Binder{Name: "from", Children: []Binder{{Name: "x"}, {Name: "y"}}}
				to := &Binder{Name: "to"}
				require.NoError(t, db.Binders.Insert(ctx, from, to))

				s := ant.Session(db)
				a, b := loadBinder(t, s, from.ID), loadBinder(t, s, to.ID)
				x, y := a.Children[0].ID, a.Children[1].ID

				b.Children = append(b.Children, a.Children[0])
				a.Children = cut(a.Children)

				require.NoError(t, ant.Remove(ctx, s, &b.Children[0]))
				require.NoError(t, ant.Remove(ctx, s, &a.Children[0]))
				require.NoError(t, ant.Remove(ctx, s, a))
				require.NoError(t, ant.Remove(ctx, s, b))
				require.NoError(t, s.SaveChanges(ctx))
				require.Empty(t, names(t, a.ID, b.ID, x, y))
			})
		}

		for name, remove := range map[string]func(s *BinderDB, b *Binder) error{
			"a has-one, then its pointer": func(s *BinderDB, b *Binder) error {
				if err := ant.Remove(ctx, s, b.Seal); err != nil {
					return err
				}

				b.Seal = nil

				return nil
			},
			"a has-one by a copy": func(s *BinderDB, b *Binder) error {
				seal := *b.Seal
				b.Seal = nil

				return ant.Remove(ctx, s, &seal)
			},
			"a has-one by a copy, with the pointer left": func(s *BinderDB, b *Binder) error {
				seal := *b.Seal

				return ant.Remove(ctx, s, &seal)
			},
		} {
			t.Run(name, func(t *testing.T) {
				s, b := seed(t)
				x := loadBinder(t, s, b.Children[0].ID)
				id := x.Seal.ID

				require.NoError(t, remove(s, x))
				require.NoError(t, s.SaveChanges(ctx))

				_, err := db.Seals.Find(ctx, id)
				require.ErrorIs(t, err, ant.ErrNotFound)
			})
		}
	})
}
