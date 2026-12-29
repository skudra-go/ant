package change_tracking

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// An element of a tracked parent's slice that was given to Add as well, which
// isn't needed, is inserted once or refused, but never inserted twice (#729).
// Appending moves the slice, so that Add's entry and the element are two copies.
func TestConformanceAddOfAnElementThatMoves(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)

		for _, tc := range []struct {
			name   string
			change func(u *fixture.User)
			want   []string // nil if the save is refused
		}{
			{
				name:   "stays",
				change: func(*fixture.User) {},
				want:   []string{"old", "new"},
			},
			{
				name: "append",
				change: func(u *fixture.User) {
					u.Posts = append(slices.Clip(u.Posts), fixture.Post{Title: "other"})
				},
			},
			{
				name: "insert in front",
				change: func(u *fixture.User) {
					u.Posts = slices.Insert(slices.Clip(u.Posts), 0, fixture.Post{Title: "front"})
				},
			},
			{
				name:   "delete before it",
				change: func(u *fixture.User) { u.Posts = slices.Delete(u.Posts, 0, 1) },
				want:   []string{"new"},
			},
			{
				name:   "delete it",
				change: func(u *fixture.User) { u.Posts = slices.Delete(u.Posts, 1, 2) },
				want:   []string{"old"},
			},
			{
				name:   "delete all",
				change: func(u *fixture.User) { u.Posts = slices.Delete(u.Posts, 0, 2) },
				want:   []string{},
			},
			{
				name: "delete it and append",
				change: func(u *fixture.User) {
					u.Posts = append(slices.Delete(u.Posts, 1, 2), fixture.Post{Title: "again"})
				},
				want: []string{"old", "again"},
			},
		} {
			for _, keyed := range []bool{false, true} {
				name := tc.name

				if keyed {
					name += ", with the foreign key set"
				}

				t.Run(name, func(t *testing.T) {
					ctx := t.Context()
					id := fixture.SeedUsers(t, app, name, 30)[0].ID
					require.NoError(
						t,
						app.Posts.Insert(ctx, &fixture.Post{UserID: id, Title: "old"}),
					)

					s := ant.Session(app)
					user, err := s.Users.Include(&fixture.Users.Posts).Find(ctx, id)
					require.NoError(t, err)

					post := fixture.Post{Title: "new"}

					if keyed {
						post.UserID = id
					}

					user.Posts = append(user.Posts, post)
					require.NoError(t, ant.Add(ctx, s, &user.Posts[1]))
					tc.change(user)

					_, err = s.HasChanges(ctx)
					saved := s.SaveChanges(ctx)

					want := tc.want
					if want == nil {
						require.ErrorIs(t, err, ant.ErrAddedTwice)
						require.ErrorIs(t, saved, ant.ErrAddedTwice)
						require.ErrorContains(t, saved, "User.Posts")

						want = []string{"old"}
					} else {
						require.NoError(t, err)
						require.NoError(t, saved)

						changed, err := s.HasChanges(ctx)
						require.NoError(t, err)
						require.False(t, changed)
						require.NoError(t, s.SaveChanges(ctx))
					}

					require.ElementsMatch(t, want, titlesOf(t, app, id))
				})
			}
		}
	})
}

// An entity given to Add on its own is saved next to the new elements of a
// slice, whatever they hold.
func TestConformanceAddNextToNewElements(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		id := fixture.SeedUsers(t, app, "Alice", 30)[0].ID

		s := ant.Session(app)
		user, err := s.Users.Include(&fixture.Users.Posts).Find(ctx, id)
		require.NoError(t, err)

		user.Posts = append(user.Posts, fixture.Post{Title: "in the slice"})
		alone := &fixture.Post{UserID: id, Title: "alone"}
		require.NoError(t, ant.Add(ctx, s, alone))
		require.NoError(t, s.SaveChanges(ctx))
		require.NotZero(t, alone.ID)
		require.NotEqual(t, alone.ID, user.Posts[0].ID)
		require.ElementsMatch(t, []string{"in the slice", "alone"}, titlesOf(t, app, id))
	})
}

type Shelf struct {
	ID    string
	Items []ShelfItem
}

func (Shelf) Configure(b *ant.ModelBuilder[Shelf]) {
	b.Table("added_shelves")
	b.Column(&Shelves.ID).Type("varchar(36)")
}

type ShelfItem struct {
	ID      string
	ShelfID string
	Name    string
}

func (ShelfItem) Configure(b *ant.ModelBuilder[ShelfItem]) {
	b.Table("added_shelf_items")
	b.Column(&ShelfItems.ID).Type("varchar(36)")
	b.Column(&ShelfItems.ShelfID).Type("varchar(36)")
}

var (
	Shelves    = ant.Fields[Shelf]()
	ShelfItems = ant.Fields[ShelfItem]()
)

type ShelfDB struct {
	ant.Context
	Shelves ant.Table[Shelf]
	Items   ant.Table[ShelfItem]
}

// A key the application chose says which element the added entity is, so the two
// are one row.
func TestConformanceAddOfAnElementWithItsKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[ShelfDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))
		require.NoError(t, db.Shelves.Insert(ctx, &Shelf{ID: "c"}))

		s := ant.Session(db)
		shelf, err := s.Shelves.Include(&Shelves.Items).Find(ctx, "c")
		require.NoError(t, err)

		shelf.Items = append(shelf.Items, ShelfItem{ID: "1", Name: "one"})
		require.NoError(t, ant.Add(ctx, s, &shelf.Items[0]))
		shelf.Items = append(slices.Clip(shelf.Items), ShelfItem{ID: "2", Name: "two"})

		require.NoError(t, s.SaveChanges(ctx))

		// The element is the entity from here on.
		shelf.Items[0].Name = "first"

		require.NoError(t, s.SaveChanges(ctx))

		got, err := db.Items.OrderBy(&ShelfItems.ID).All(ctx)
		require.NoError(t, err)

		require.Equal(
			t,
			[]*ShelfItem{
				{ID: "1", ShelfID: "c", Name: "first"},
				{ID: "2", ShelfID: "c", Name: "two"},
			},
			got,
		)

		// Two rows by mistake: one key and other values.
		shelf.Items = append(shelf.Items, ShelfItem{ID: "3", Name: "three"})
		require.NoError(t, ant.Add(ctx, s, &ShelfItem{ID: "3", ShelfID: "c", Name: "another"}))
		require.True(t, ant.IsUniqueViolation(s.SaveChanges(ctx)))
	})
}

func titlesOf(t *testing.T, app *fixture.AppDB, user int64) []string {
	t.Helper()

	titles, err := ant.Pluck(
		t.Context(),
		app.Posts.AllRows().Where(ant.Eq(&fixture.Posts.UserID, user)),
		&fixture.Posts.Title,
	)
	require.NoError(t, err)

	return titles
}
