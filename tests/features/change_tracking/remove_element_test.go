package change_tracking

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/features/fixture"
)

type (
	Basket struct {
		ID     int64
		Name   string
		Fruits []Fruit
		Tags   []BasketTag
	}

	// Fruit's BasketID can be NULL, so a fruit only taken out of its basket stays.
	Fruit struct {
		ID       int64
		BasketID *int64
		Name     string
		Weight   int
		Seeds    []Seed
	}

	Seed struct {
		ID      int64
		FruitID *int64
		Name    string
	}

	BasketTag struct {
		ID   int64
		Name string
	}

	BasketDB struct {
		ant.Context
		Baskets ant.Table[Basket]
		Fruits  ant.Table[Fruit]
		Seeds   ant.Table[Seed]
		Tags    ant.Table[BasketTag]
	}
)

var (
	Baskets    = ant.Fields[Basket]()
	Fruits     = ant.Fields[Fruit]()
	Seeds      = ant.Fields[Seed]()
	BasketTags = ant.Fields[BasketTag]()
)

func (Basket) Configure(b *ant.ModelBuilder[Basket]) {
	b.ManyToMany(&Baskets.Tags).Through("basket_tag_links")
}

// newBasket empties db and returns a basket of fruits f0 to f3, with tags t0 to t3.
func newBasket(t *testing.T, db *BasketDB) *Basket {
	t.Helper()

	for _, name := range []string{"basket_tag_links", "seeds", "fruits", "basket_tags", "baskets"} {
		_, err := db.DB().ExecContext(t.Context(), "DELETE FROM "+name)
		require.NoError(t, err)
	}

	basket := &Basket{Name: "basket"}

	for _, i := range []string{"0", "1", "2", "3"} {
		basket.Fruits = append(basket.Fruits, Fruit{Name: "f" + i})
		basket.Tags = append(basket.Tags, BasketTag{Name: "t" + i})
	}

	return basket
}

// fillBasket stores a new basket, which it loads into a new session.
func fillBasket(t *testing.T, db *BasketDB) (*BasketDB, *Basket) {
	t.Helper()

	ctx := t.Context()

	require.NoError(t, db.Baskets.Insert(ctx, newBasket(t, db)))

	session := ant.Session(db)

	loaded, err := session.Baskets.
		Include(&Baskets.Fruits, func(q *ant.Query[Fruit]) *ant.Query[Fruit] {
			return q.OrderBy(&Fruits.Name).Include(&Fruits.Seeds)
		}).
		Include(&Baskets.Tags, func(q *ant.Query[BasketTag]) *ant.Query[BasketTag] {
			return q.OrderBy(&BasketTags.Name)
		}).
		First(ctx)
	require.NoError(t, err)

	return session, loaded
}

func fruitNames(t *testing.T, db *BasketDB) []string {
	t.Helper()

	names, err := ant.Pluck(t.Context(), db.Fruits.OrderBy(&Fruits.Name), &Fruits.Name)
	require.NoError(t, err)

	return names
}

func eachBasketDB(t *testing.T, fn func(t *testing.T, db *BasketDB)) {
	t.Helper()

	fixture.Each(t, func(t *testing.T, target fixture.Target) {
		db := fixture.Open[BasketDB](t, target)
		require.NoError(t, db.EnsureCreated(t.Context()))
		fn(t, db)
	})
}

// ant.Remove(ctx, db, &basket.Fruits[i]) asks for the row the element holds at
// that moment. A change to the slice, before it or after, does not change which
// row that is.
func TestRemoveAnElementAndChangeItsSlice(t *testing.T) {
	remove := func(t *testing.T, s *BasketDB, b *Basket, i int) {
		t.Helper()
		require.NoError(t, ant.Remove(t.Context(), s, &b.Fruits[i]))
	}

	tests := map[string]struct {
		change func(t *testing.T, s *BasketDB, b *Basket)
		want   []string
	}{
		"slices.Delete": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 0)
				b.Fruits = slices.Delete(b.Fruits, 0, 1)
			},
			[]string{"f1", "f2", "f3"},
		},
		"slices.Delete of the last": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 3)
				b.Fruits = slices.Delete(b.Fruits, 3, 4)
			},
			[]string{"f0", "f1", "f2"},
		},
		// f0 only leaves the basket, and f1, now in its place, is removed.
		"after slices.Delete": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				b.Fruits = slices.Delete(b.Fruits, 0, 1)
				remove(t, s, b, 0)
			},
			[]string{"f0", "f2", "f3"},
		},
		"a loop of both": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				for i := 0; i < len(b.Fruits); {
					if b.Fruits[i].Name == "f2" {
						i++

						continue
					}

					remove(t, s, b, i)
					b.Fruits = slices.Delete(b.Fruits, i, i+1)
				}
			},
			[]string{"f2"},
		},
		// The new row is in the memory the removed one had.
		"slices.Delete and append": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 3)
				b.Fruits = append(slices.Delete(b.Fruits, 3, 4), Fruit{Name: "new"})
			},
			[]string{"f0", "f1", "f2", "new"},
		},
		"slices.Delete of the first and append": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 0)
				b.Fruits = append(slices.Delete(b.Fruits, 0, 1), Fruit{Name: "new"})
			},
			[]string{"f1", "f2", "f3", "new"},
		},
		"another row in its place": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 1)
				b.Fruits[1] = Fruit{Name: "new"}
			},
			[]string{"f0", "f2", "f3", "new"},
		},
		"append that moves the slice": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 1)
				b.Fruits = append(slices.Clip(b.Fruits), Fruit{Name: "new"})
			},
			[]string{"f0", "f2", "f3", "new"},
		},
		"after an append that moved the slice": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				b.Fruits = append(slices.Clip(b.Fruits), Fruit{Name: "new"})
				remove(t, s, b, 1)
			},
			[]string{"f0", "f2", "f3", "new"},
		},
		"an append, then slices.Delete that moves the new one down": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				b.Fruits = append(slices.Clip(b.Fruits), Fruit{Name: "new"})
				remove(t, s, b, 3)
				b.Fruits = slices.Delete(b.Fruits, 3, 4)
			},
			[]string{"f0", "f1", "f2", "new"},
		},
		"insert at the front": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 1)
				b.Fruits = slices.Insert(b.Fruits, 0, Fruit{Name: "new"})
			},
			[]string{"f0", "f2", "f3", "new"},
		},
		"reverse": {
			func(t *testing.T, s *BasketDB, b *Basket) {
				remove(t, s, b, 0)
				slices.Reverse(b.Fruits)
			},
			[]string{"f1", "f2", "f3"},
		},
		"nothing": {
			func(t *testing.T, s *BasketDB, b *Basket) { remove(t, s, b, 2) },
			[]string{"f0", "f1", "f3"},
		},
	}

	saves := map[string]func(t *testing.T, s *BasketDB){
		"save": func(t *testing.T, s *BasketDB) {
			require.NoError(t, s.SaveChanges(t.Context()))
		},
		// The plan of HasChanges follows the moves too, and loses no removal.
		"plan and save": func(t *testing.T, s *BasketDB) {
			changed, err := s.HasChanges(t.Context())
			require.NoError(t, err)
			require.True(t, changed)
			require.NoError(t, s.SaveChanges(t.Context()))
		},
		"save, roll back and save": func(t *testing.T, s *BasketDB) {
			undo := errors.New("undo")

			require.ErrorIs(
				t,
				s.Tx(t.Context(), func(tx *BasketDB) error {
					require.NoError(t, tx.SaveChanges(t.Context()))

					return undo
				}),
				undo,
			)

			require.NoError(t, s.SaveChanges(t.Context()))
		},
	}

	eachBasketDB(t, func(t *testing.T, db *BasketDB) {
		for name, tt := range tests {
			for how, save := range saves {
				t.Run(name+"/"+how, func(t *testing.T) {
					session, basket := fillBasket(t, db)
					tt.change(t, session, basket)
					save(t, session)
					require.Equal(t, tt.want, fruitNames(t, db))

					changed, err := session.HasChanges(t.Context())
					require.NoError(t, err)
					require.False(t, changed, "nothing is left to save")
				})
			}

			// The elements a save inserted are known as those a query loaded are.
			t.Run(name+"/inserted", func(t *testing.T) {
				session, basket := ant.Session(db, ant.WithTracking(true)), newBasket(t, db)
				require.NoError(t, session.Baskets.Insert(t.Context(), basket))
				tt.change(t, session, basket)
				require.NoError(t, session.SaveChanges(t.Context()))
				require.Equal(t, tt.want, fruitNames(t, db))
			})
		}
	})
}

// MarkModified, Entry and Detach follow the row an element holds as Remove does.
func TestMarksFollowAMovedElement(t *testing.T) {
	eachBasketDB(t, func(t *testing.T, db *BasketDB) {
		weigh := func(t *testing.T) {
			t.Helper()

			_, err := db.Fruits.AllRows().Update(t.Context(), ant.Set(&Fruits.Weight, 9))
			require.NoError(t, err)
		}

		weights := func(t *testing.T) []int {
			t.Helper()

			got, err := ant.Pluck(t.Context(), db.Fruits.OrderBy(&Fruits.Name), &Fruits.Weight)
			require.NoError(t, err)

			return got
		}

		// Marked f1 is written over whole, with the weight it was loaded with.
		t.Run("MarkModified, then append", func(t *testing.T) {
			session, basket := fillBasket(t, db)
			weigh(t)
			require.NoError(t, ant.MarkModified(t.Context(), session, &basket.Fruits[1]))
			basket.Fruits = append(slices.Clip(basket.Fruits), Fruit{Name: "new"})

			require.NoError(t, session.SaveChanges(t.Context()))
			require.Equal(t, []int{9, 0, 9, 9, 0}, weights(t))
		})

		t.Run("slices.Delete, then MarkModified", func(t *testing.T) {
			session, basket := fillBasket(t, db)
			weigh(t)

			basket.Fruits = slices.Delete(basket.Fruits, 0, 1)
			require.NoError(t, ant.MarkModified(t.Context(), session, &basket.Fruits[0]))

			require.NoError(t, session.SaveChanges(t.Context()))

			got := weights(t)
			require.Equal(t, []int{0, 9, 9}, got[1:], "f1 is written, f2 and f3 are not")
		})

		t.Run("Entry after slices.Delete", func(t *testing.T) {
			session, basket := fillBasket(t, db)

			basket.Fruits = slices.Delete(basket.Fruits, 0, 1)
			basket.Fruits[0].Weight = 5

			entry, err := ant.Entry(t.Context(), session, &basket.Fruits[0])
			require.NoError(t, err)
			require.Equal(t, []string{"Weight"}, entry.Changed())
		})

		// Detached f1 is not ant's to save any longer, and f0 still leaves.
		t.Run("Detach after slices.Delete", func(t *testing.T) {
			session, basket := fillBasket(t, db)

			basket.Fruits = slices.Delete(basket.Fruits, 0, 1)
			require.NoError(t, ant.Detach(t.Context(), session, &basket.Fruits[0]))

			basket.Fruits = nil

			require.NoError(t, session.SaveChanges(t.Context()))

			left, err := db.Fruits.NoTracking().
				Where(ant.IsNotNull(&Fruits.BasketID)).
				All(t.Context())
			require.NoError(t, err)
			require.Len(t, left, 1)
			require.Equal(t, "f1", left[0].Name)
		})
	})
}

// A many-to-many element's row is deleted by Remove, and its link by taking it out
// of the slice.
func TestRemoveAManyToManyElement(t *testing.T) {
	eachBasketDB(t, func(t *testing.T, db *BasketDB) {
		for _, i := range []int{0, 3} {
			session, basket := fillBasket(t, db)
			want := []string{"t0", "t1", "t2", "t3"}
			want = slices.Delete(want, i, i+1)

			require.NoError(t, ant.Remove(t.Context(), session, &basket.Tags[i]))
			basket.Tags = slices.Delete(basket.Tags, i, i+1)

			require.NoError(t, session.SaveChanges(t.Context()))

			got, err := ant.Pluck(t.Context(), db.Tags.OrderBy(&BasketTags.Name), &BasketTags.Name)
			require.NoError(t, err)
			require.Equal(t, want, got)

			linked, err := db.Baskets.NoTracking().Include(&Baskets.Tags).First(t.Context())
			require.NoError(t, err)
			require.Len(t, linked.Tags, 3)
		}
	})
}

// An element that moved keeps the changes to its own relations.
func TestAMovedElementKeepsItsRelationsChanges(t *testing.T) {
	eachBasketDB(t, func(t *testing.T, db *BasketDB) {
		moves := map[string]func(b *Basket){
			"append": func(b *Basket) {
				b.Fruits = append(slices.Clip(b.Fruits), Fruit{Name: "new"})
			},
			"slices.Delete": func(b *Basket) { b.Fruits = slices.Delete(b.Fruits, 0, 1) },
			"reverse":       func(b *Basket) { slices.Reverse(b.Fruits) },
			"nothing":       func(*Basket) {},
		}

		for name, move := range moves {
			t.Run(name, func(t *testing.T) {
				session, basket := fillBasket(t, db)
				basket.Fruits[1].Seeds = []Seed{{Name: "s0"}, {Name: "s1"}}

				require.NoError(t, session.SaveChanges(t.Context()))

				basket.Fruits[1].Seeds = slices.Delete(basket.Fruits[1].Seeds, 0, 1)
				move(basket)
				require.NoError(t, session.SaveChanges(t.Context()))

				held, err := ant.Pluck(
					t.Context(),
					db.Seeds.Where(ant.IsNotNull(&Seeds.FruitID)),
					&Seeds.Name,
				)
				require.NoError(t, err)
				require.Equal(t, []string{"s1"}, held)
			})
		}
	})
}

// A save that finds one of its changed rows gone runs again, row by row, to name
// it. The removal still belongs to the row that was removed, in that second run
// and in a save after the missing row is let go.
func TestAConflictKeepsTheRemovedRow(t *testing.T) {
	eachBasketDB(t, func(t *testing.T, db *BasketDB) {
		ctx := t.Context()
		session, basket := fillBasket(t, db)

		gone := basket.Fruits[2].ID
		_, err := db.Fruits.Where(ant.Eq(&Fruits.ID, gone)).Delete(ctx)
		require.NoError(t, err)

		require.NoError(t, ant.Remove(ctx, session, &basket.Fruits[0]))

		basket.Fruits = slices.Delete(basket.Fruits, 0, 1)

		for i := range basket.Fruits {
			basket.Fruits[i].Weight = 5
		}

		var conflict *ant.ConcurrencyError

		require.ErrorAs(t, session.SaveChanges(ctx), &conflict)
		require.Equal(t, gone, conflict.Key)
		require.Equal(t, []string{"f0", "f1", "f3"}, fruitNames(t, db), "the save was undone")

		require.NoError(t, ant.Detach(ctx, session, &basket.Fruits[1]))

		basket.Fruits = slices.Delete(basket.Fruits, 1, 2)

		require.NoError(t, session.SaveChanges(ctx))
		require.Equal(t, []string{"f1", "f3"}, fruitNames(t, db))
	})
}
