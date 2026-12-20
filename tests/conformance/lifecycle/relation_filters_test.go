package lifecycle

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Club holds players, and its own filter reads its league.
type Club struct {
	ID       int64
	LeagueID int64
	League   *League
	Name     string
	Active   bool
	Players  []Player
}

func (Club) Configure(b *ant.ModelBuilder[Club]) {
	b.Filter("league", func(context.Context) ant.Cond {
		return ant.HasOne(&Clubs.League, ant.Eq(&Leagues.Open, true))
	})
}

// League is what a club's filter reads, and its own filter reads the clubs, so
// each one's condition reaches the other.
type League struct {
	ID    int64
	Open  bool
	Clubs []Club
}

func (League) Configure(b *ant.ModelBuilder[League]) {
	b.Filter("has_clubs", func(context.Context) ant.Cond {
		return ant.Has(&Leagues.Clubs)
	})
}

// Player drops out of every query when its club is not active.
type Player struct {
	ID     int64
	ClubID int64
	Club   *Club
	Name   string
	Goals  int64
	Awards []Award
}

func (Player) Configure(b *ant.ModelBuilder[Player]) {
	b.Filter("active_club", func(context.Context) ant.Cond {
		return ant.HasOne(&Players.Club, ant.Eq(&Clubs.Active, true))
	})
}

// Award belongs to a player.
type Award struct {
	ID       int64
	PlayerID int64
	Points   int64
}

// Dir is hidden when the directory it is in is archived.
type Dir struct {
	ID       int64
	ParentID *int64
	Parent   *Dir
	Name     string
	Archived bool
}

func (Dir) Configure(b *ant.ModelBuilder[Dir]) {
	b.BelongsTo(&Dirs.Parent).ForeignKey(&Dirs.ParentID)

	b.Filter("live_parent", func(context.Context) ant.Cond {
		return ant.Or(
			ant.IsNull(&Dirs.ParentID),
			ant.HasOne(&Dirs.Parent, ant.Eq(&Dirs.Archived, false)),
		)
	})
}

// Probes of the models above.
var (
	Clubs   = ant.Fields[Club]()
	Leagues = ant.Fields[League]()
	Players = ant.Fields[Player]()
	Awards  = ant.Fields[Award]()
	Dirs    = ant.Fields[Dir]()
)

// ClubDB holds them.
type ClubDB struct {
	ant.Context
	Leagues ant.Table[League]
	Clubs   ant.Table[Club]
	Players ant.Table[Player]
	Awards  ant.Table[Award]
	Dirs    ant.Table[Dir]
}

// openClubs returns a database with two active clubs, of which the second has no
// player with an award, a club that is not active, and one in a closed league.
func openClubs(t *testing.T, target testdb.Target) *ClubDB {
	t.Helper()
	ctx := t.Context()

	db, err := ant.Open[ClubDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(ctx))

	open, closed := &League{Open: true}, &League{}
	require.NoError(t, db.Leagues.Insert(ctx, open, closed))

	one := &Club{LeagueID: open.ID, Name: "one", Active: true}
	two := &Club{LeagueID: open.ID, Name: "two", Active: true}
	gone := &Club{LeagueID: open.ID, Name: "gone"}
	shut := &Club{LeagueID: closed.ID, Name: "shut", Active: true}
	require.NoError(t, db.Clubs.Insert(ctx, one, two, gone, shut))

	ann := &Player{ClubID: one.ID, Name: "ann", Goals: 3}
	bob := &Player{ClubID: two.ID, Name: "bob", Goals: 5}
	cat := &Player{ClubID: gone.ID, Name: "cat", Goals: 7}
	dan := &Player{ClubID: shut.ID, Name: "dan", Goals: 9}
	require.NoError(t, db.Players.Insert(ctx, ann, bob, cat, dan))

	require.NoError(t, db.Awards.Insert(ctx,
		&Award{PlayerID: ann.ID, Points: 2},
		&Award{PlayerID: cat.ID, Points: 4},
	))

	return db
}

// A model's filter through a relation is applied inside Has, HasNone and the
// other relation subqueries, where the table it reads had the alias of the
// subquery around it: PostgreSQL and SQL Server refused the statement (#563).
func TestConformanceFilterThroughARelation(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()

		db := openClubs(t, target)

		names := func(t *testing.T, q *ant.Query[Club]) []string {
			t.Helper()

			out, err := ant.Pluck(ctx, q.OrderBy(&Clubs.ID), &Clubs.Name)
			require.NoError(t, err)

			return out
		}

		all := db.Clubs.IgnoreFilters()

		t.Run("a query of the model", func(t *testing.T) {
			got, err := ant.Pluck(ctx, db.Players.OrderBy(&Players.ID), &Players.Name)
			require.NoError(t, err)
			require.Equal(t, []string{"ann", "bob"}, got, "the club's own filter applies too")
		})

		t.Run("Has and HasNone", func(t *testing.T) {
			require.Equal(t, []string{"one", "two"}, names(t, all.Where(ant.Has(&Clubs.Players))))

			require.Equal(
				t,
				[]string{"gone", "shut"},
				names(t, all.Where(ant.HasNone(&Clubs.Players))),
			)

			require.Equal(
				t,
				[]string{"two"},
				names(t, db.Clubs.Where(ant.Has(&Clubs.Players, ant.Gt(&Players.Goals, 4)))),
			)
		})

		t.Run("nested", func(t *testing.T) {
			require.Equal(
				t,
				[]string{"one"},
				names(t, all.Where(ant.Has(&Clubs.Players, ant.Has(&Players.Awards)))),
			)

			n, err := db.Leagues.Where(
				ant.Has(&Leagues.Clubs, ant.Has(&Clubs.Players, ant.Has(&Players.Awards))),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("aggregates of related rows", func(t *testing.T) {
			require.Equal(
				t,
				[]string{"one", "two"},
				names(t, all.Where(ant.CountRelated(&Clubs.Players).Gt(0))),
			)

			require.Equal(
				t,
				[]string{"two"},
				names(t, all.Where(ant.SumRelated(&Clubs.Players, &Players.Goals).Gt(3))),
			)

			// The sum read a column of the alias that only a condition with no
			// relation in it left to its table.
			require.Equal(
				t,
				[]string{"one"},
				names(t, all.Where(ant.SumRelated(
					&Clubs.Players,
					&Players.Goals,
					ant.Has(&Players.Awards),
				).Gt(0))),
			)

			// An aggregate inside a Has correlates with the subquery's row.
			require.Equal(
				t,
				[]string{"one"},
				names(t, all.Where(ant.Has(
					&Clubs.Players,
					ant.SumRelated(&Players.Awards, &Awards.Points).Gt(1),
				))),
			)
		})

		t.Run("Include and IncludeJoined", func(t *testing.T) {
			clubs, err := all.Include(&Clubs.Players).OrderBy(&Clubs.ID).All(ctx)
			require.NoError(t, err)
			require.Len(t, clubs, 4)
			require.Len(t, clubs[0].Players, 1)
			require.Empty(t, clubs[2].Players)

			players, err := db.Players.IgnoreFilters().
				IncludeJoined(&Players.Club).
				OrderBy(&Players.ID).
				All(ctx)
			require.NoError(t, err)
			require.Len(t, players, 4)
			require.NotNil(t, players[0].Club)
			require.Nil(t, players[3].Club, "the club's filter hides it")
		})

		t.Run("writes", func(t *testing.T) {
			n, err := db.Players.Where(ant.Gt(&Players.Goals, 0)).
				Update(ctx, ant.Inc(&Players.Goals, 1))
			require.NoError(t, err)
			require.EqualValues(t, 2, n)

			n, err = all.Where(ant.Has(&Clubs.Players), ant.Eq(&Clubs.Name, "two")).
				Update(ctx, ant.Set(&Clubs.Name, "dos"))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})
	})
}

// A filter that reads its own model, through a relation to itself or a filter
// of another model that reads this one, built its SQL without end (#564). It is
// not applied again inside its own condition.
func TestConformanceFilterThroughItsOwnModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()

		db := openClubs(t, target)

		root := &Dir{Name: "root"}
		old := &Dir{Name: "old", Archived: true}
		require.NoError(t, db.Dirs.Insert(ctx, root, old))

		docs := &Dir{Name: "docs", ParentID: &root.ID}
		lost := &Dir{Name: "lost", ParentID: &old.ID}
		require.NoError(t, db.Dirs.Insert(ctx, docs, lost))

		// Only the parent is looked at: the filter does not go on to the parent's.
		deep := &Dir{Name: "deep", ParentID: &lost.ID}
		require.NoError(t, db.Dirs.Insert(ctx, deep))

		names := func(t *testing.T, q *ant.Query[Dir]) []string {
			t.Helper()

			out, err := ant.Pluck(ctx, q.OrderBy(&Dirs.ID), &Dirs.Name)
			require.NoError(t, err)

			return out
		}

		require.Equal(t, []string{"root", "old", "docs", "deep"}, names(t, db.Dirs.Query()))
		require.Len(t, names(t, db.Dirs.IgnoreFilters()), 5)

		// A condition of the caller's reads the model again, with its filter.
		require.Equal(t, []string{"docs"}, names(t, db.Dirs.Where(ant.HasOne(&Dirs.Parent))))

		require.Equal(
			t,
			[]string{"docs"},
			names(t, db.Dirs.Where(ant.InSub(
				&Dirs.ID,
				ant.SubOf(db.Dirs.Where(ant.Eq(&Dirs.Name, "docs")), &Dirs.ID),
			))),
		)

		got, err := db.Dirs.IncludeOne(&Dirs.Parent).Find(ctx, docs.ID)
		require.NoError(t, err)
		require.Equal(t, "root", got.Parent.Name)

		_, err = db.Dirs.Find(ctx, lost.ID)
		require.ErrorIs(t, err, ant.ErrNotFound)

		// Writes by key and in bulk build the filter as well.
		s := ant.Session(db)
		held, err := s.Dirs.Find(ctx, docs.ID)
		require.NoError(t, err)

		held.Name = "papers"

		require.NoError(t, s.SaveChanges(ctx))

		n, err := db.Dirs.Where(ant.Eq(&Dirs.Name, "papers")).Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}
