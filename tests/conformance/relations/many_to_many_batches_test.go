package relations

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Rack and Tag are many-to-many through conf_rack_tags.
type Rack struct {
	ID   int64
	Tags []Tag
}

func (Rack) Configure(b *ant.ModelBuilder[Rack]) {
	b.Table("conf_racks")
	b.ManyToMany(&Racks.Tags).Through("conf_rack_tags").PivotColumns("rack_id", "tag_id")
}

type Tag struct {
	ID int64
}

func (Tag) Configure(b *ant.ModelBuilder[Tag]) { b.Table("conf_tags") }

var Racks = ant.Fields[Rack]()

type RackDB struct {
	ant.Context
	Racks ant.Table[Rack]
	Tags  ant.Table[Tag]
}

// Link, Unlink, SyncLinks and Toggle take more targets than one statement can
// bind values for: SQL Server takes about 2,100, and a pair binds two (#731).
func TestConformanceManyToManyPastTheParameterLimit(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, ddl := range []string{
			`CREATE TABLE conf_racks (id BIGINT PRIMARY KEY)`,
			`CREATE TABLE conf_tags (id BIGINT PRIMARY KEY)`,
			`CREATE TABLE conf_rack_tags (rack_id BIGINT NOT NULL, tag_id BIGINT NOT NULL,
				PRIMARY KEY (rack_id, tag_id))`,
		} {
			_, err := target.DB.ExecContext(ctx, ddl)
			require.NoError(t, err)
		}

		t.Cleanup(func() {
			for _, table := range []string{"conf_rack_tags", "conf_tags", "conf_racks"} {
				_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE "+table)
			}
		})

		db, err := ant.Open[RackDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		const n = 2200

		tags := make([]*Tag, n)
		for i := range tags {
			tags[i] = &Tag{ID: int64(i + 1)}
		}

		require.NoError(t, db.Tags.Insert(ctx, tags...))

		rack := &Rack{ID: 1}
		require.NoError(t, db.Racks.Insert(ctx, rack))

		count := func() (links, first, last int64) {
			row := target.DB.QueryRowContext(
				ctx,
				"SELECT COUNT(*), COALESCE(MIN(tag_id), 0), COALESCE(MAX(tag_id), 0) "+
					"FROM conf_rack_tags WHERE rack_id = 1",
			)
			require.NoError(t, row.Scan(&links, &first, &last))

			return links, first, last
		}

		require.NoError(t, ant.Link(ctx, db, rack, &Racks.Tags, tags...))

		links, _, _ := count()
		require.EqualValues(t, n, links)

		require.NoError(t, ant.Unlink(ctx, db, rack, &Racks.Tags, tags[:2100]...))

		links, first, last := count()
		require.Equal(t, [3]int64{100, 2101, n}, [3]int64{links, first, last})

		// The first 2,150 tags: 2,100 are added and the 50 from 2,151 on go.
		require.NoError(t, ant.SyncLinks(ctx, db, rack, &Racks.Tags, tags[:2150]...))

		links, first, last = count()
		require.Equal(t, [3]int64{2150, 1, 2150}, [3]int64{links, first, last})

		// The first 2,150 go and the last 50 come.
		require.NoError(t, ant.Toggle(ctx, db, rack, &Racks.Tags, tags...))

		links, first, last = count()
		require.Equal(t, [3]int64{50, 2151, n}, [3]int64{links, first, last})
	})
}

// RosterTeam and RosterMember are many-to-many through conf_roster_links, whose
// join rows carry a note column and match member codes without case.
type RosterTeam struct {
	ID      int64
	Members []RosterMember
}

func (RosterTeam) Configure(b *ant.ModelBuilder[RosterTeam]) {
	b.Table("conf_roster_teams")

	b.ManyToMany(&RosterTeams.Members).
		Through("conf_roster_links").
		PivotColumns("team_id", "member_code")
}

type RosterMember struct {
	Code string
}

func (RosterMember) Configure(b *ant.ModelBuilder[RosterMember]) {
	b.Table("conf_roster_members")
	b.Key(&RosterMembers.Code)
}

type RosterLink struct {
	TeamID     int64
	MemberCode string
	Note       string
}

func (RosterLink) Configure(b *ant.ModelBuilder[RosterLink]) {
	b.Table("conf_roster_links")
	b.CompositeKey(ant.F(&RosterLinks.TeamID), ant.F(&RosterLinks.MemberCode))
}

var (
	RosterTeams   = ant.Fields[RosterTeam]()
	RosterMembers = ant.Fields[RosterMember]()
	RosterLinks   = ant.Fields[RosterLink]()
)

type RosterDB struct {
	ant.Context
	Teams   ant.Table[RosterTeam]
	Members ant.Table[RosterMember]
	Links   ant.Table[RosterLink]
}

// SyncLinks past the parameter limit asks the database which linked keys match
// the targets so a case-insensitive column keeps an existing join row and its
// own columns instead of deleting and re-inserting it (#787).
func TestConformanceSyncLinksKeepsCaseDifferentKeyPastLimit(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlite", "sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var (
			codeType string
			n        int
		)

		switch target.Name {
		case "sqlite":
			codeType = "TEXT COLLATE NOCASE"
			n = 33000
		case "sqlserver":
			codeType = "NVARCHAR(64)"
			n = 2200
		}

		for _, ddl := range []string{
			`CREATE TABLE conf_roster_teams (id BIGINT PRIMARY KEY)`,
			fmt.Sprintf(`CREATE TABLE conf_roster_members (code %s PRIMARY KEY)`, codeType),
			fmt.Sprintf(
				`CREATE TABLE conf_roster_links (`+
					`team_id BIGINT NOT NULL, `+
					`member_code %s NOT NULL, `+
					`note VARCHAR(64) NOT NULL DEFAULT '', `+
					`PRIMARY KEY (team_id, member_code))`,
				codeType,
			),
		} {
			_, err := target.DB.ExecContext(ctx, ddl)
			require.NoError(t, err)
		}

		t.Cleanup(func() {
			for _, table := range []string{
				"conf_roster_links",
				"conf_roster_members",
				"conf_roster_teams",
			} {
				_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE "+table)
			}
		})

		db, err := ant.Open[RosterDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		team := &RosterTeam{ID: 1}
		require.NoError(t, db.Teams.Insert(ctx, team))

		require.NoError(
			t,
			db.Links.Insert(
				ctx,
				&RosterLink{TeamID: 1, MemberCode: "m0", Note: "keep me"},
				&RosterLink{TeamID: 1, MemberCode: "stale", Note: "drop me"},
			),
		)

		targets := make([]*RosterMember, n)
		for i := range targets {
			targets[i] = &RosterMember{Code: fmt.Sprintf("M%d", i)}
		}

		require.NoError(t, ant.SyncLinks(ctx, db, team, &RosterTeams.Members, targets...))

		var count int64

		require.NoError(
			t,
			target.DB.QueryRowContext(
				ctx,
				"SELECT COUNT(*) FROM conf_roster_links WHERE team_id = 1",
			).Scan(&count),
		)

		require.EqualValues(t, n, count)

		var storedCode, note string

		require.NoError(
			t,
			target.DB.QueryRowContext(
				ctx,
				"SELECT member_code, note FROM conf_roster_links "+
					"WHERE team_id = 1 AND member_code = 'm0'",
			).Scan(&storedCode, &note),
		)

		require.Equal(t, "m0", storedCode)
		require.Equal(t, "keep me", note)

		var staleCount int64

		require.NoError(
			t,
			target.DB.QueryRowContext(
				ctx,
				"SELECT COUNT(*) FROM conf_roster_links "+
					"WHERE team_id = 1 AND member_code = 'stale'",
			).Scan(&staleCount),
		)

		require.Zero(t, staleCount)
	})
}

// WideShelf, WideItem and WideLink exercise Link, Unlink, SyncLinks and Toggle
// when the join model's global filter binds many values (#787).
type WideShelf struct {
	ID    int64
	Items []WideItem
}

func (WideShelf) Configure(b *ant.ModelBuilder[WideShelf]) {
	b.Table("conf_wide_shelves")

	b.ManyToMany(&WideShelves.Items).
		Through("conf_wide_links").
		PivotColumns("shelf_id", "item_id")
}

type WideItem struct {
	ID int64
}

func (WideItem) Configure(b *ant.ModelBuilder[WideItem]) { b.Table("conf_wide_items") }

type WideLink struct {
	ShelfID int64
	ItemID  int64
	Kind    int
}

type wideKindsKey struct{}

func (WideLink) Configure(b *ant.ModelBuilder[WideLink]) {
	b.Table("conf_wide_links")
	b.CompositeKey(ant.F(&WideLinks.ShelfID), ant.F(&WideLinks.ItemID))

	b.Filter("kinds", func(ctx context.Context) ant.Cond {
		n, _ := ctx.Value(wideKindsKey{}).(int)
		if n <= 0 {
			return ant.Cond{}
		}

		kinds := make([]int, n)
		for i := range kinds {
			kinds[i] = i
		}

		return ant.In(&WideLinks.Kind, kinds...)
	})
}

var (
	WideShelves = ant.Fields[WideShelf]()
	WideLinks   = ant.Fields[WideLink]()
)

type WideShelfDB struct {
	ant.Context
	Shelves ant.Table[WideShelf]
	Items   ant.Table[WideItem]
	Links   ant.Table[WideLink]
}

// A join model filter that binds many values leaves less room for targets in
// each statement: Link, Unlink, Toggle and SyncLinks split by the real
// parameter count (#787).
func TestConformanceManyToManyWithWideJoinFilter(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, ddl := range []string{
			`CREATE TABLE conf_wide_shelves (id BIGINT PRIMARY KEY)`,
			`CREATE TABLE conf_wide_items (id BIGINT PRIMARY KEY)`,
			`CREATE TABLE conf_wide_links (` +
				`shelf_id BIGINT NOT NULL, ` +
				`item_id BIGINT NOT NULL, ` +
				`kind INT NOT NULL DEFAULT 0, ` +
				`PRIMARY KEY (shelf_id, item_id))`,
		} {
			_, err := target.DB.ExecContext(ctx, ddl)
			require.NoError(t, err)
		}

		t.Cleanup(func() {
			for _, table := range []string{
				"conf_wide_links",
				"conf_wide_items",
				"conf_wide_shelves",
			} {
				_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE "+table)
			}
		})

		db, err := ant.Open[WideShelfDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		var kindCount, targetCount int

		switch target.Name {
		case "sqlite":
			kindCount = 32500
			targetCount = 400
		default:
			kindCount = 401
			targetCount = 2200
		}

		items := make([]*WideItem, targetCount)
		for i := range items {
			items[i] = &WideItem{ID: int64(i + 1)}
		}

		shelf := &WideShelf{ID: 1}
		require.NoError(t, db.Shelves.Insert(ctx, shelf))

		filtered := context.WithValue(ctx, wideKindsKey{}, kindCount)

		count := func() (links, first, last int64) {
			row := target.DB.QueryRowContext(
				ctx,
				"SELECT COUNT(*), COALESCE(MIN(item_id), 0), COALESCE(MAX(item_id), 0) "+
					"FROM conf_wide_links WHERE shelf_id = 1",
			)
			require.NoError(t, row.Scan(&links, &first, &last))

			return links, first, last
		}

		require.NoError(t, ant.Link(filtered, db, shelf, &WideShelves.Items, items...))

		links, _, _ := count()
		require.EqualValues(t, targetCount, links)

		half := targetCount - 50
		require.NoError(t, ant.Unlink(filtered, db, shelf, &WideShelves.Items, items[:half]...))

		links, first, last := count()
		require.Equal(
			t,
			[3]int64{50, int64(half + 1), int64(targetCount)},
			[3]int64{links, first, last},
		)

		keep := targetCount - 20
		require.NoError(t, ant.SyncLinks(filtered, db, shelf, &WideShelves.Items, items[:keep]...))

		links, first, last = count()
		require.Equal(t, [3]int64{int64(keep), 1, int64(keep)}, [3]int64{links, first, last})

		require.NoError(t, ant.Toggle(filtered, db, shelf, &WideShelves.Items, items...))

		links, first, last = count()
		require.Equal(
			t,
			[3]int64{20, int64(keep + 1), int64(targetCount)},
			[3]int64{links, first, last},
		)
	})
}
