package relations

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/internal/testdb"
)

type Person struct {
	ID    int64
	Name  string
	Clubs []Club
}

func (Person) Configure(b *ant.ModelBuilder[Person]) {
	b.ManyToMany(&Persons.Clubs).Through("memberships")
}

type Club struct {
	ID   int64
	Name string
	Open bool
}

// Membership is the join table of Person.Clubs, with filters of its own.
type Membership struct {
	ant.Base
	PersonID  int64
	ClubID    int64
	Role      string
	Blocked   bool
	DeletedAt ant.DeletedAt
}

type membershipFilter struct{}

var errNoTenant = errors.New("no tenant")

func (Membership) Configure(b *ant.ModelBuilder[Membership]) {
	b.Filter("blocked", func(context.Context) ant.Cond {
		return ant.Eq(&Memberships.Blocked, false)
	})

	b.Filter("chosen by the test", func(ctx context.Context) ant.Cond {
		filter, _ := ctx.Value(membershipFilter{}).(ant.Cond)

		return filter
	})
}

type MembershipDB struct {
	ant.Context
	Persons     ant.Table[Person]
	Clubs       ant.Table[Club]
	Memberships ant.Table[Membership]
}

// JoinRowsDB creates the join table on its own, so that EnsureCreated knows of no
// relation and adds no unique key on the pair.
type JoinRowsDB struct {
	ant.Context
	Memberships ant.Table[Membership]
}

var (
	Persons     = ant.Fields[Person]()
	Clubs       = ant.Fields[Club]()
	Memberships = ant.Fields[Membership]()
)

// A join row that its model's filters hide links nothing, but it is in the way of
// a new one: Link and its siblings skipped the pair and returned nil (#633).
func TestConformanceLinkThroughFilteredJoinModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[MembershipDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		// seed stores a person in two clubs, as a treasurer in the first.
		seed := func(t *testing.T) (*Person, *Club, *Club) {
			t.Helper()

			person := &Person{Name: "Ann"}
			require.NoError(t, db.Persons.Insert(ctx, person))

			chess, rowing := &Club{Name: "chess", Open: true}, &Club{Name: "rowing"}
			require.NoError(t, db.Clubs.Insert(ctx, chess, rowing))

			require.NoError(t, db.Memberships.Insert(
				ctx,
				&Membership{PersonID: person.ID, ClubID: chess.ID, Role: "treasurer"},
				&Membership{PersonID: person.ID, ClubID: rowing.ID},
			))

			return person, chess, rowing
		}

		row := func(t *testing.T, person *Person, club *Club) *Membership {
			t.Helper()

			found, err := db.Memberships.IgnoreFilters().Where(
				ant.Eq(&Memberships.PersonID, person.ID),
				ant.Eq(&Memberships.ClubID, club.ID),
			).Single(ctx)
			require.NoError(t, err)

			return found
		}

		linked := func(t *testing.T, person *Person) []string {
			t.Helper()

			names := []string{}

			got, err := db.Persons.Include(
				&Persons.Clubs,
				func(q *ant.Query[Club]) *ant.Query[Club] { return q.OrderBy(&Clubs.Name) },
			).Find(ctx, person.ID)
			require.NoError(t, err)

			for _, club := range got.Clubs {
				names = append(names, club.Name)
			}

			return names
		}

		for name, link := range map[string]func(*Person, *Club, *Club) error{
			"Link": func(p *Person, chess, _ *Club) error {
				return ant.Link(ctx, db, p, &Persons.Clubs, chess)
			},
			"SyncLinks": func(p *Person, chess, rowing *Club) error {
				return ant.SyncLinks(ctx, db, p, &Persons.Clubs, chess, rowing)
			},
			"Toggle": func(p *Person, chess, _ *Club) error {
				return ant.Toggle(ctx, db, p, &Persons.Clubs, chess)
			},
			"SaveChanges": func(p *Person, chess, _ *Club) error {
				session := ant.Session(db)

				loaded, err := session.Persons.Include(&Persons.Clubs).Find(ctx, p.ID)
				if err != nil {
					return err
				}

				loaded.Clubs = append(loaded.Clubs, *chess)

				return session.SaveChanges(ctx)
			},
		} {
			t.Run(name+" restores a deleted pair", func(t *testing.T) {
				person, chess, rowing := seed(t)
				before := row(t, person, chess)

				require.NoError(t, db.Memberships.DeleteByID(ctx, before.ID))
				require.Equal(t, []string{"rowing"}, linked(t, person))

				require.NoError(t, link(person, chess, rowing))
				require.Equal(t, []string{"chess", "rowing"}, linked(t, person))

				after := row(t, person, chess)
				require.Equal(t, before.ID, after.ID)
				require.Equal(t, "treasurer", after.Role)
				require.False(t, after.UpdatedAt.Before(before.UpdatedAt))
			})

			t.Run(name+" refuses a hidden pair", func(t *testing.T) {
				person, chess, rowing := seed(t)

				_, err := db.Memberships.Where(
					ant.Eq(&Memberships.PersonID, person.ID),
					ant.Eq(&Memberships.ClubID, chess.ID),
				).Update(ctx, ant.Set(&Memberships.Blocked, true))
				require.NoError(t, err)

				err = link(person, chess, rowing)
				require.ErrorIs(t, err, ant.ErrConcurrency)
				require.ErrorContains(t, err, "a filter of Membership")

				require.True(t, row(t, person, chess).Blocked)
				require.Equal(t, []string{"rowing"}, linked(t, person))
			})
		}

		t.Run("a hidden pair stops the others", func(t *testing.T) {
			person, chess, _ := seed(t)
			_, err := db.Memberships.Where(ant.Eq(&Memberships.PersonID, person.ID)).
				Update(ctx, ant.Set(&Memberships.Blocked, true))
			require.NoError(t, err)

			sailing := &Club{Name: "sailing"}
			require.NoError(t, db.Clubs.Insert(ctx, sailing))

			err = ant.Link(ctx, db, person, &Persons.Clubs, sailing, chess)
			require.ErrorIs(t, err, ant.ErrConcurrency)
			require.Empty(t, linked(t, person))
		})

		// Nothing can give Link the values such a filter asks for.
		t.Run("a new pair that a filter hides is not stored", func(t *testing.T) {
			person, _, _ := seed(t)

			sailing := &Club{Name: "sailing"}
			require.NoError(t, db.Clubs.Insert(ctx, sailing))

			members := context.WithValue(
				ctx,
				membershipFilter{},
				ant.Eq(&Memberships.Role, "member"),
			)
			err := ant.Link(members, db, person, &Persons.Clubs, sailing)
			require.ErrorIs(t, err, ant.ErrConcurrency)

			session := ant.Session(db)
			loaded, err := session.Persons.Include(&Persons.Clubs).Find(ctx, person.ID)
			require.NoError(t, err)

			loaded.Clubs = append(loaded.Clubs, *sailing)

			require.ErrorIs(t, session.SaveChanges(members), ant.ErrConcurrency)
			require.Equal(t, []string{"chess", "rowing"}, linked(t, person))
		})

		t.Run("a filter with a subquery", func(t *testing.T) {
			person, chess, rowing := seed(t)
			_, err := db.Memberships.Where(ant.Eq(&Memberships.PersonID, person.ID)).Delete(ctx)
			require.NoError(t, err)

			open := context.WithValue(ctx, membershipFilter{}, ant.InSub(
				&Memberships.ClubID,
				ant.SubOf(db.Clubs.Where(ant.Eq(&Clubs.Open, true)), &Clubs.ID),
			))

			require.ErrorIs(
				t,
				ant.Link(open, db, person, &Persons.Clubs, rowing),
				ant.ErrConcurrency,
			)

			require.NoError(t, ant.Link(open, db, person, &Persons.Clubs, chess))
			require.Equal(t, []string{"chess"}, linked(t, person))

			require.NoError(t, ant.Toggle(open, db, person, &Persons.Clubs, chess))
			require.Empty(t, linked(t, person))
		})

		t.Run("a filter that fails", func(t *testing.T) {
			person, chess, _ := seed(t)
			failing := context.WithValue(ctx, membershipFilter{}, ant.FailedCond(errNoTenant))

			require.ErrorIs(t, ant.Link(failing, db, person, &Persons.Clubs, chess), errNoTenant)
			require.ErrorIs(t, ant.Unlink(failing, db, person, &Persons.Clubs, chess), errNoTenant)
			require.Equal(t, []string{"chess", "rowing"}, linked(t, person))
		})

		t.Run("hidden rows stay when links are removed", func(t *testing.T) {
			person, chess, rowing := seed(t)
			require.NoError(t, db.Memberships.DeleteByID(ctx, row(t, person, chess).ID))

			require.NoError(t, ant.Unlink(ctx, db, person, &Persons.Clubs, chess, rowing))
			require.Empty(t, linked(t, person))
			require.NoError(t, ant.SyncLinks(ctx, db, person, &Persons.Clubs))
			require.NoError(t, ant.SyncLinks(ctx, db, person, &Persons.Clubs, rowing))

			require.Equal(t, "treasurer", row(t, person, chess).Role)
			require.Equal(t, []string{"rowing"}, linked(t, person))
		})

		t.Run("in a transaction that is rolled back", func(t *testing.T) {
			person, chess, _ := seed(t)
			require.NoError(t, db.Memberships.DeleteByID(ctx, row(t, person, chess).ID))

			failed := errors.New("failed")
			err := db.Tx(ctx, func(tx *MembershipDB) error {
				if err := ant.Link(ctx, tx, person, &Persons.Clubs, chess); err != nil {
					return err
				}

				return failed
			})
			require.ErrorIs(t, err, failed)
			require.Equal(t, []string{"rowing"}, linked(t, person))
		})
	})
}

// With no unique key on the pair, or one that leaves deleted rows out, a pair can
// be deleted more than once. Linking it again must show it once.
func TestConformanceLinkPairDeletedTwice(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		rows, err := ant.Open[JoinRowsDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = rows.Close() })
		require.NoError(t, rows.EnsureCreated(ctx))

		db, err := ant.Open[MembershipDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		person, chess := &Person{Name: "Ann"}, &Club{Name: "chess"}
		require.NoError(t, db.Persons.Insert(ctx, person))
		require.NoError(t, db.Clubs.Insert(ctx, chess))

		// The one in the middle was deleted last.
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

		var deleted []*Membership

		for _, days := range []int{0, 30, 1} {
			deleted = append(deleted, &Membership{
				PersonID: person.ID,
				ClubID:   chess.ID,
				DeletedAt: ant.DeletedAt{
					Null: sql.Null[time.Time]{V: at.AddDate(0, 0, days), Valid: true},
				},
			})
		}

		require.NoError(t, db.Memberships.Insert(ctx, deleted...))
		require.NoError(t, ant.Link(ctx, db, person, &Persons.Clubs, chess))

		got, err := db.Persons.Include(&Persons.Clubs).Find(ctx, person.ID)
		require.NoError(t, err)
		require.Len(t, got.Clubs, 1)

		// Where the insert adds no row beside the deleted ones, the last one is back.
		for _, i := range []int{0, 2} {
			row, err := db.Memberships.WithDeleted().Find(ctx, deleted[i].ID)
			require.NoError(t, err)
			require.True(t, row.DeletedAt.Valid)
		}
	})
}

type Region struct {
	ID    int64
	Posts []RegionPost
}

func (Region) Configure(b *ant.ModelBuilder[Region]) {
	b.HasManyThrough(&Regions.Posts, &Writers.RegionID, &RegionPosts.WriterID)
}

type Writer struct {
	ID       int64
	RegionID int64
}

type RegionPost struct {
	ID       int64
	WriterID int64
}

type RegionDB struct {
	ant.Context
	Regions ant.Table[Region]
	Writers ant.Table[Writer]
	Posts   ant.Table[RegionPost]
}

var (
	Regions     = ant.Fields[Region]()
	Writers     = ant.Fields[Writer]()
	RegionPosts = ant.Fields[RegionPost]()
)

// The rows between a region and its posts are writers, and Unlink deleted one.
func TestConformanceLinkRefusesThroughRelation(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[RegionDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		region := &Region{}
		require.NoError(t, db.Regions.Insert(ctx, region))

		writer := &Writer{RegionID: region.ID}
		require.NoError(t, db.Writers.Insert(ctx, writer))

		post := &RegionPost{WriterID: writer.ID}
		require.NoError(t, db.Posts.Insert(ctx, post))

		for name, err := range map[string]error{
			"Link":      ant.Link(ctx, db, region, &Regions.Posts, post),
			"Unlink":    ant.Unlink(ctx, db, region, &Regions.Posts, post),
			"SyncLinks": ant.SyncLinks(ctx, db, region, &Regions.Posts),
			"Toggle":    ant.Toggle(ctx, db, region, &Regions.Posts, post),
		} {
			require.ErrorIs(t, err, ant.ErrReadOnly, name)
		}

		_, err = db.Writers.Find(ctx, writer.ID)
		require.NoError(t, err)
	})
}

type Label struct{ ID int64 }

type Note struct {
	ID     int64
	Labels []Label
}

func (Note) Configure(b *ant.ModelBuilder[Note]) {
	b.ManyToMany(&Notes.Labels).Through("note_labels")
}

var Notes = ant.Fields[Note]()

// Most join tables have no model, and a query joins them with no subquery.
func TestConformanceUnfilteredJoinTableIsJoinedAsItIs(t *testing.T) {
	type NoteDB struct {
		ant.Context
		Notes  ant.Table[Note]
		Labels ant.Table[Label]
	}

	db, err := ant.Wrap[NoteDB](sqlite.Dialect, nil)
	require.NoError(t, err)

	for name, query := range map[string]func(context.Context) (string, []any, error){
		"Has":      db.Notes.Where(ant.Has(&Notes.Labels)).ToSQL[context.Context],
		"JoinMany": db.Notes.Query().JoinMany(&Notes.Labels).ToSQL,
	} {
		text, _, err := query(t.Context())
		require.NoError(t, err)
		require.Contains(t, text, `JOIN "note_labels" AS`, name)
	}
}
