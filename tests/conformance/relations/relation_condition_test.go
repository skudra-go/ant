package relations

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/testdb"
)

// Branch has relations with a condition on another relation of its own model.
// Busy comes before Children, whose key is not known yet when it is configured.
type Branch struct {
	ID       int64
	ParentID *int64
	Name     string
	Parent   *Branch
	Busy     []Branch
	Children []Branch
	Idle     []Branch
	Large    []Branch
	Deep     []Branch
}

var Branches = ant.Fields[Branch]()

func (Branch) Configure(b *ant.ModelBuilder[Branch]) {
	b.Table("condition_branches")
	b.Key(&Branches.ID).NotGenerated()
	b.HasMany(&Branches.Busy).ForeignKey(&Branches.ParentID).Where(ant.Has(&Branches.Children))
	b.HasMany(&Branches.Children).ForeignKey(&Branches.ParentID)
	b.HasMany(&Branches.Idle).ForeignKey(&Branches.ParentID).Where(ant.HasNone(&Branches.Children))

	b.HasMany(&Branches.Large).
		ForeignKey(&Branches.ParentID).
		Where(ant.CountRelated(&Branches.Children).Gt(1))

	b.HasMany(&Branches.Deep).
		ForeignKey(&Branches.ParentID).
		Where(ant.Has(&Branches.Children, ant.Has(&Branches.Children)))
}

type BranchDB struct {
	ant.Context
	Branches ant.Table[Branch]
}

// Novelist and Novel have a relation each with a condition on a plain relation of
// the other.
type Novelist struct {
	ID       int64
	Novels   []Novel
	Reviewed []Novel
}

type Novel struct {
	ID         int64
	NovelistID int64
	Novelist   *Novelist
	Critiques  []Critique
	Known      *Novelist
}

type Critique struct {
	ID      int64
	NovelID int64
}

var (
	Novelists = ant.Fields[Novelist]()
	Novels    = ant.Fields[Novel]()
	Critiques = ant.Fields[Critique]()
)

func (Novelist) Configure(b *ant.ModelBuilder[Novelist]) {
	b.Table("condition_novelists")
	b.Key(&Novelists.ID).NotGenerated()
	b.HasMany(&Novelists.Novels).ForeignKey(&Novels.NovelistID)
	b.HasMany(&Novelists.Reviewed).ForeignKey(&Novels.NovelistID).Where(ant.Has(&Novels.Critiques))
}

func (Novel) Configure(b *ant.ModelBuilder[Novel]) {
	b.Table("condition_novels")
	b.Key(&Novels.ID).NotGenerated()
	b.HasMany(&Novels.Critiques).ForeignKey(&Critiques.NovelID)
	b.BelongsTo(&Novels.Novelist).ForeignKey(&Novels.NovelistID)
	b.BelongsTo(&Novels.Known).ForeignKey(&Novels.NovelistID).Where(ant.Has(&Novelists.Reviewed))
}

func (Critique) Configure(b *ant.ModelBuilder[Critique]) {
	b.Table("condition_critiques")
	b.Key(&Critiques.ID).NotGenerated()
}

type LibraryDB struct {
	ant.Context
	Novelists ant.Table[Novelist]
	Novels    ant.Table[Novel]
	Critiques ant.Table[Critique]
}

func branchNames(rows []Branch) []string {
	out := make([]string, len(rows))

	for i, r := range rows {
		out[i] = r.Name
	}

	return out
}

// A relation's condition may read another relation of the same model, whose
// Configure is still running then (#778).
func TestRelationConditionReadsItsOwnModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		ctx := t.Context()
		db, err := ant.Wrap[BranchDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		// root has one (with two leaves), two (with none) and three (with a chain of two).
		_, err = db.Branches.InsertMany(ctx, []*Branch{
			{ID: 1, Name: "root"},
			{ID: 2, ParentID: new(int64(1)), Name: "one"},
			{ID: 3, ParentID: new(int64(1)), Name: "two"},
			{ID: 4, ParentID: new(int64(1)), Name: "three"},
			{ID: 5, ParentID: new(int64(2)), Name: "leaf a"},
			{ID: 6, ParentID: new(int64(2)), Name: "leaf b"},
			{ID: 7, ParentID: new(int64(4)), Name: "chain"},
			{ID: 8, ParentID: new(int64(7)), Name: "end"},
		})
		require.NoError(t, err)

		root, err := db.Branches.Query().
			Include(&Branches.Busy).
			Include(&Branches.Idle).
			Include(&Branches.Large).
			Include(&Branches.Deep).
			Include(&Branches.Children).
			Where(ant.Eq(&Branches.ID, 1)).
			Single(ctx)
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"one", "three"}, branchNames(root.Busy))
		require.ElementsMatch(t, []string{"two"}, branchNames(root.Idle))
		require.ElementsMatch(t, []string{"one"}, branchNames(root.Large))
		require.ElementsMatch(t, []string{"three"}, branchNames(root.Deep))
		require.ElementsMatch(t, []string{"one", "two", "three"}, branchNames(root.Children))

		ids := func(q *ant.Query[Branch]) []int64 {
			t.Helper()

			rows, err := q.All(ctx)
			require.NoError(t, err)

			out := []int64{}

			for _, r := range rows {
				out = append(out, r.ID)
			}

			return out
		}

		require.ElementsMatch(t, []int64{1, 4}, ids(db.Branches.Where(ant.Has(&Branches.Busy))))
		require.ElementsMatch(t, []int64{1}, ids(db.Branches.Where(ant.Has(&Branches.Deep))))

		require.ElementsMatch(
			t,
			[]int64{2, 3, 5, 6, 7, 8},
			ids(db.Branches.Where(ant.HasNone(&Branches.Busy))),
		)

		require.ElementsMatch(t, []int64{1}, ids(db.Branches.Where(
			ant.Has(&Branches.Busy, ant.Eq(&Branches.Name, "one")),
		)))

		require.ElementsMatch(t, []int64{1}, ids(db.Branches.Where(
			ant.CountRelated(&Branches.Busy).Eq(2),
		)))

		joined, err := db.Branches.Query().JoinMany(&Branches.Busy).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, joined)

		related, err := ant.Related(db, root, &Branches.Busy).All(ctx)
		require.NoError(t, err)
		require.Len(t, related, 2)

		below := ids(db.Branches.Where(ant.Eq(&Branches.ID, 1)).Recursive(&Branches.Busy))
		require.ElementsMatch(t, []int64{1, 2, 4, 7}, below)

		changed, err := db.Branches.Where(ant.Has(&Branches.Busy)).
			Update(ctx, ant.Set(&Branches.Name, "busy"))
		require.NoError(t, err)
		require.EqualValues(t, 2, changed)

		require.ElementsMatch(
			t,
			[]int64{1, 4},
			ids(db.Branches.Where(ant.Eq(&Branches.Name, "busy"))),
		)

		// The ends of the tree have no child, so no foreign key holds them.
		gone, err := db.Branches.Where(
			ant.HasNone(&Branches.Children),
			ant.HasNone(&Branches.Busy),
		).Delete(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 4, gone)
		require.ElementsMatch(t, []int64{1, 2, 4, 7}, ids(db.Branches.Query()))
	})
}

func TestRelationConditionsReadEachOthersModels(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		ctx := t.Context()
		db, err := ant.Wrap[LibraryDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		_, err = db.Novelists.InsertMany(ctx, []*Novelist{{ID: 1}, {ID: 2}})
		require.NoError(t, err)

		_, err = db.Novels.InsertMany(
			ctx,
			[]*Novel{{ID: 1, NovelistID: 1}, {ID: 2, NovelistID: 1}, {ID: 3, NovelistID: 2}},
		)
		require.NoError(t, err)
		require.NoError(t, db.Critiques.Insert(ctx, &Critique{ID: 1, NovelID: 2}))

		writers, err := db.Novelists.Query().
			Include(&Novelists.Reviewed).
			OrderBy(&Novelists.ID).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, writers[0].Reviewed, 1)
		require.EqualValues(t, 2, writers[0].Reviewed[0].ID)
		require.Empty(t, writers[1].Reviewed)

		for name, q := range map[string]*ant.Query[Novel]{
			"Include":       db.Novels.Query().IncludeOne(&Novels.Known),
			"IncludeJoined": db.Novels.Query().IncludeJoined(&Novels.Known),
		} {
			books, err := q.OrderBy(&Novels.ID).All(ctx)
			require.NoError(t, err, name)
			require.Len(t, books, 3, name)
			require.NotNil(t, books[0].Known, name)
			require.NotNil(t, books[1].Known, name)
			require.Nil(t, books[2].Known, name)
		}
	})
}

type Loop struct {
	ID       int64
	ParentID *int64
	Again    []Loop
}

var Loops = ant.Fields[Loop]()

func (Loop) Configure(b *ant.ModelBuilder[Loop]) {
	b.HasMany(&Loops.Again).ForeignKey(&Loops.ParentID).Where(ant.Has(&Loops.Again))
}

type LoopDB struct {
	ant.Context
	Loops ant.Table[Loop]
}

type Ping struct {
	ID     int64
	PongID *int64
	Pongs  []Pong
}

type Pong struct {
	ID     int64
	PingID *int64
	Pings  []Ping
}

var (
	Pings = ant.Fields[Ping]()
	Pongs = ant.Fields[Pong]()
)

func (Ping) Configure(b *ant.ModelBuilder[Ping]) {
	b.HasMany(&Pings.Pongs).ForeignKey(&Pongs.PingID).Where(ant.Has(&Pongs.Pings))
}

func (Pong) Configure(b *ant.ModelBuilder[Pong]) {
	b.HasMany(&Pongs.Pings).
		ForeignKey(&Pings.PongID).
		Where(ant.CountRelated(&Pings.Pongs).Gt(0))
}

type PingDB struct {
	ant.Context
	Pings ant.Table[Ping]
}

// A relation whose condition leads back to itself has no SQL, so the context
// does not open.
func TestRelationConditionThatLeadsBackIsRefused(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		_, err := ant.Wrap[LoopDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrBadSchema)
		require.ErrorContains(t, err, "Loop.Again")

		_, err = ant.Wrap[PingDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrBadSchema)
		require.ErrorContains(t, err, "Ping.Pongs")
		require.ErrorContains(t, err, "Pong.Pings")
	})
}

// Flag is a model with no relation, for subqueries inside a relation's condition.
type Flag struct {
	ID   int64
	Name string
}

var (
	Flags = ant.Fields[Flag]()
	flags ant.Table[Flag]
)

func (Flag) Configure(b *ant.ModelBuilder[Flag]) {
	b.Table("condition_flags")
	b.Key(&Flags.ID).NotGenerated()
}

// Nest has relations whose conditions lead back to themselves from inside a
// subquery that is not a relation's.
type Nest struct {
	ID       int64
	ParentID *int64
	Exists   []Nest
	Missing  []Nest
	Listed   []Nest
	Chosen   []Nest
	Grouped  []Nest
	Joined   []Nest
	Sorted   []Nest
	Inner    []Nest
	United   []Nest
}

var Nests = ant.Fields[Nest]()

func (Nest) Configure(b *ant.ModelBuilder[Nest]) {
	where := func(rel *[]Nest, c ant.Cond) {
		b.HasMany(rel).ForeignKey(&Nests.ParentID).Where(c)
	}

	where(&Nests.Exists, ant.Exists(flags.Where(ant.Has(&Nests.Exists))))
	where(&Nests.Missing, ant.NotExists(flags.Where(ant.Has(&Nests.Missing))))

	where(&Nests.Listed, ant.InSub(
		&Nests.ID,
		ant.SubOf(flags.Where(ant.Has(&Nests.Listed)), &Flags.ID),
	))

	where(&Nests.Chosen, ant.InSub(
		&Nests.ID,
		ant.SubExpr(flags.Query(), ant.CountRelated(&Nests.Chosen)),
	))

	where(&Nests.Grouped, ant.Exists(
		flags.Query().GroupBy(&Flags.Name).Having(ant.Has(&Nests.Grouped)),
	))

	where(&Nests.Joined, ant.Exists(
		flags.Query().JoinOn[Critique](ant.Has(&Nests.Joined)),
	))

	where(&Nests.Sorted, ant.Exists(
		flags.Query().Order(ant.CountRelated(&Nests.Sorted).Asc()).Limit(1),
	))

	where(&Nests.United, ant.Exists(
		flags.Query().Union(flags.Where(ant.Has(&Nests.United))),
	))

	where(&Nests.Inner, ant.Exists(
		flags.Where(ant.Exists(flags.Where(ant.Has(&Nests.Inner)))),
	))
}

type NestDB struct {
	ant.Context
	Nests ant.Table[Nest]
	Flags ant.Table[Flag]
}

func TestRelationConditionThatLeadsBackThroughASubqueryIsRefused(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		_, err := ant.Wrap[NestDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrBadSchema)

		for _, name := range []string{
			"Exists", "Missing", "Listed", "Chosen", "Grouped", "Joined", "Sorted", "Inner", "United",
		} {
			require.ErrorContains(t, err, "the Where of Nest."+name+" reads")
		}
	})
}

// Porch reads a circle of two models that only its subquery names. No other test
// may use Knock and Answer, which a context would then have configured.
type Porch struct {
	ID       int64
	ParentID *int64
	Loud     []Porch
}

type Knock struct {
	ID       int64
	AnswerID *int64
	Answers  []Answer
}

type Answer struct {
	ID      int64
	KnockID *int64
	Knocks  []Knock
}

var (
	Porches = ant.Fields[Porch]()
	Knocks  = ant.Fields[Knock]()
	Answers = ant.Fields[Answer]()
	knocks  ant.Table[Knock]
)

func (Porch) Configure(b *ant.ModelBuilder[Porch]) {
	b.HasMany(&Porches.Loud).
		ForeignKey(&Porches.ParentID).
		Where(ant.Exists(knocks.Where(ant.Has(&Knocks.Answers))))
}

func (Knock) Configure(b *ant.ModelBuilder[Knock]) {
	b.HasMany(&Knocks.Answers).ForeignKey(&Answers.KnockID).Where(ant.Has(&Answers.Knocks))
}

func (Answer) Configure(b *ant.ModelBuilder[Answer]) {
	b.HasMany(&Answers.Knocks).ForeignKey(&Knocks.AnswerID).Where(ant.Has(&Knocks.Answers))
}

type PorchDB struct {
	ant.Context
	Porches ant.Table[Porch]
}

func TestRelationConditionThatReadsACircleElsewhereIsRefused(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		_, err := ant.Wrap[PorchDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrBadSchema)
		require.ErrorContains(t, err, "Porch.Loud")
	})
}

// Crate has the same subqueries, which read a relation that leads nowhere.
type Crate struct {
	ID       int64
	ParentID *int64
	Flagged  []Crate
	Listed   []Crate
	Chosen   []Crate
	Children []Crate
}

var Crates = ant.Fields[Crate]()

func (Crate) Configure(b *ant.ModelBuilder[Crate]) {
	b.Table("condition_crates")
	b.Key(&Crates.ID).NotGenerated()

	b.HasMany(&Crates.Flagged).
		ForeignKey(&Crates.ParentID).
		Where(ant.Exists(flags.Where(ant.Has(&Crates.Children))))

	b.HasMany(&Crates.Listed).
		ForeignKey(&Crates.ParentID).
		Where(ant.InSub(
			&Crates.ID,
			ant.SubExpr(flags.Where(ant.Has(&Crates.Children)), ant.Col(&Crates.ID)),
		))

	b.HasMany(&Crates.Chosen).
		ForeignKey(&Crates.ParentID).
		Where(ant.SubOf(flags.Where(ant.Has(&Crates.Children)), &Flags.Name).Expr().Eq("on"))

	b.HasMany(&Crates.Children).ForeignKey(&Crates.ParentID)
}

type CrateDB struct {
	ant.Context
	Crates ant.Table[Crate]
	Flags  ant.Table[Flag]
}

func TestRelationConditionReadsARelationInASubquery(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		ctx := t.Context()
		db, err := ant.Wrap[CrateDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))
		require.NoError(t, db.Flags.Insert(ctx, &Flag{ID: 1, Name: "on"}))

		_, err = db.Crates.InsertMany(ctx, []*Crate{
			{ID: 1},
			{ID: 2, ParentID: new(int64(1))},
			{ID: 3, ParentID: new(int64(1))},
			{ID: 4, ParentID: new(int64(2))},
		})
		require.NoError(t, err)

		top, err := db.Crates.Query().
			Include(&Crates.Listed).
			Include(&Crates.Flagged).
			Where(ant.Eq(&Crates.ID, 1)).
			Single(ctx)
		require.NoError(t, err)
		require.Len(t, top.Listed, 1)
		require.EqualValues(t, 2, top.Listed[0].ID)
		require.Len(t, top.Flagged, 1)
		require.EqualValues(t, 2, top.Flagged[0].ID)

		for _, rel := range []*[]Crate{&Crates.Flagged, &Crates.Listed, &Crates.Chosen} {
			found, err := db.Crates.Where(ant.Has(rel)).Single(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, found.ID)
		}
	})
}

type LateralCrate struct {
	ID       int64
	ParentID *int64
	Marked   []LateralCrate
}

type LateralMark struct {
	ID      int64
	CrateID int64
}

var (
	LateralCrates = ant.Fields[LateralCrate]()
	LateralMarks  = ant.Fields[LateralMark]()
	lateralMarks  ant.Table[LateralMark]
)

func (LateralCrate) Configure(b *ant.ModelBuilder[LateralCrate]) {
	b.Key(&LateralCrates.ID).NotGenerated()
	marks := lateralMarks.Where(ant.EqCol(&LateralMarks.CrateID, &LateralCrates.ID))
	b.HasMany(&LateralCrates.Marked).ForeignKey(&LateralCrates.ParentID).
		Where(ant.Exists(ant.JoinLateral(flags.Query(), marks, ant.EqCol(&Flags.ID, &LateralMarks.ID))))
}

func (LateralMark) Configure(b *ant.ModelBuilder[LateralMark]) {
	b.Key(&LateralMarks.ID).NotGenerated()
}

type LateralCrateDB struct {
	ant.Context
	Crates ant.Table[LateralCrate]
	Marks  ant.Table[LateralMark]
	Flags  ant.Table[Flag]
}

func TestRelationConditionCorrelatesThroughLateralSource(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres", "mysql"}, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		ctx := t.Context()
		db, err := ant.Wrap[LateralCrateDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))
		require.NoError(t, db.Flags.Insert(ctx, &Flag{ID: 1}))
		require.NoError(t, db.Marks.Insert(ctx, &LateralMark{ID: 1, CrateID: 2}))

		_, err = db.Crates.InsertMany(ctx, []*LateralCrate{
			{ID: 1},
			{ID: 2, ParentID: new(int64(1))},
		})
		require.NoError(t, err)

		found, err := db.Crates.Where(ant.Has(&LateralCrates.Marked)).Single(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, found.ID)
	})
}

type JoinedFolder struct {
	ID       int64
	ParentID *int64
	Children []JoinedFolder
}

var JoinedFolders = ant.Fields[JoinedFolder]()

func (JoinedFolder) Configure(b *ant.ModelBuilder[JoinedFolder]) {
	b.HasMany(&JoinedFolders.Children).
		ForeignKey(&JoinedFolders.ParentID).
		Where(ant.Has(&JoinedFolders.Children))
}

type FolderJoinDB struct {
	ant.Context
	Flags ant.Table[Flag]
}

func TestRelationConditionCycleOnJoinedModelIsRefused(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		db, err := ant.Wrap[FolderJoinDB](target.Dialect, target.DB)
		require.NoError(t, err)

		_, _, err = db.Flags.
			JoinOn[JoinedFolder](ant.EqCol(&Flags.ID, &JoinedFolders.ID)).
			Where(ant.Has(&JoinedFolders.Children)).
			ToSQL(t.Context())
		require.ErrorIs(t, err, ant.ErrBadSchema)
	})
}

// Early is only used by the test that builds a condition before a context opens.
type Early struct {
	ID       int64
	ParentID *int64
	Children []Early
}

var Earlies = ant.Fields[Early]()

func (Early) Configure(b *ant.ModelBuilder[Early]) {
	b.Table("condition_earlies")
	b.Key(&Earlies.ID).NotGenerated()
	b.HasMany(&Earlies.Children).ForeignKey(&Earlies.ParentID)
}

type EarlyDB struct {
	ant.Context
	Earlies ant.Table[Early]
}

// hasGrandchild is built before any context configures its model.
var hasGrandchild = ant.Has(&Earlies.Children, ant.Has(&Earlies.Children))

func TestConditionBuiltBeforeItsModelIsConfigured(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		ctx := t.Context()
		db, err := ant.Wrap[EarlyDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		_, err = db.Earlies.InsertMany(ctx, []*Early{
			{ID: 1},
			{ID: 2, ParentID: new(int64(1))},
			{ID: 3, ParentID: new(int64(2))},
		})
		require.NoError(t, err)

		found, err := db.Earlies.Where(hasGrandchild).Single(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, found.ID)
	})

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)
		db, err := ant.Wrap[LibraryDB](target.Dialect, target.DB)
		require.NoError(t, err)

		_, err = db.Novels.Where(hasGrandchild).All(t.Context())
		require.ErrorIs(t, err, ant.ErrWrongModel)
	})
}

// Ledger's newest entry can't be named, as an entry has a key of two columns.
type Ledger struct {
	ID       int64
	ParentID *int64
	Newest   *Entry
	Settled  []Ledger
}

type Entry struct {
	LedgerID int64
	Line     int64
	Paid     bool
}

var (
	Ledgers = ant.Fields[Ledger]()
	Entries = ant.Fields[Entry]()
)

func (Entry) Configure(b *ant.ModelBuilder[Entry]) {
	b.CompositeKey(ant.F(&Entries.LedgerID), ant.F(&Entries.Line))
}

func (Ledger) Configure(b *ant.ModelBuilder[Ledger]) {
	b.HasOne(&Ledgers.Newest).ForeignKey(&Entries.LedgerID).Latest(&Entries.Line)

	b.HasMany(&Ledgers.Settled).
		ForeignKey(&Ledgers.ParentID).
		Where(ant.HasOne(&Ledgers.Newest, ant.Eq(&Entries.Paid, true)))
}

type LedgerDB struct {
	ant.Context
	Ledgers ant.Table[Ledger]
}

func TestMistakeInARelationConditionShowsAtOpen(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		_, err := ant.Wrap[LedgerDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrNotImplemented)
		require.ErrorContains(t, err, "Ledger.Settled")
	})
}

// Drawer has a relation whose condition is a subquery over its own model. No other
// test may use Drawer, Spool and Thread, which a context would then have configured.
type Drawer struct {
	ID        int64
	ParentID  *int64
	Locked    bool
	DeletedAt ant.DeletedAt
	Children  []Drawer
	Open      []Drawer
}

var (
	Drawers = ant.Fields[Drawer]()
	drawers ant.Table[Drawer]
)

func (Drawer) Configure(b *ant.ModelBuilder[Drawer]) {
	b.HasMany(&Drawers.Children).ForeignKey(&Drawers.ParentID)

	b.HasMany(&Drawers.Open).
		ForeignKey(&Drawers.ParentID).
		Where(ant.InSub(
			&Drawers.ID,
			ant.SubOf(drawers.Where(ant.Eq(&Drawers.Locked, false)), &Drawers.ID),
		))

	// The subquery above was made before this is known.
	b.Table("cabinet_drawers")
}

type DrawerDB struct {
	ant.Context
	Drawers ant.Table[Drawer]
}

// Spool and Thread have a relation each whose condition is a subquery over the
// other.
type Spool struct {
	ID       int64
	ThreadID *int64
	Threads  []Thread
}

type Thread struct {
	ID      int64
	SpoolID *int64
	Spools  []Spool
}

var (
	Spools  = ant.Fields[Spool]()
	Threads = ant.Fields[Thread]()
	spools  ant.Table[Spool]
	threads ant.Table[Thread]
)

func (Spool) Configure(b *ant.ModelBuilder[Spool]) {
	b.HasMany(&Spools.Threads).
		ForeignKey(&Threads.SpoolID).
		Where(ant.Exists(threads.Where(ant.IsNull(&Threads.SpoolID))))
}

func (Thread) Configure(b *ant.ModelBuilder[Thread]) {
	b.HasMany(&Threads.Spools).
		ForeignKey(&Spools.ThreadID).
		Where(ant.Exists(spools.Where(ant.IsNull(&Spools.ThreadID))))
}

type SpoolDB struct {
	ant.Context
	Spools ant.Table[Spool]
}

// opens fails the test if open does not return: a model that waits for its own
// Configure waits without end.
func opens(t *testing.T, open func() error) {
	t.Helper()

	done := make(chan error, 1)

	go func() { done <- open() }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the context does not open: a model waits for its own Configure")
	}
}

// A relation's condition may be a subquery over the same model, whose Configure
// is still running then (#812).
func TestRelationConditionIsASubqueryOverItsOwnModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		var db *DrawerDB

		opens(t, func() (err error) {
			db, err = ant.Wrap[DrawerDB](target.Dialect, target.DB)

			return err
		})

		ctx := t.Context()
		require.NoError(t, db.EnsureCreated(ctx))

		root := &Drawer{}
		require.NoError(t, db.Drawers.Insert(ctx, root))

		open := &Drawer{ParentID: &root.ID}
		require.NoError(t, db.Drawers.Insert(ctx, open))
		require.NoError(t, db.Drawers.Insert(ctx, &Drawer{ParentID: &root.ID, Locked: true}))

		gone := &Drawer{ParentID: &root.ID}
		require.NoError(t, db.Drawers.Insert(ctx, gone))
		require.NoError(t, db.Drawers.DeleteByID(ctx, gone.ID))

		read, err := db.Drawers.Include(&Drawers.Open).Find(ctx, root.ID)
		require.NoError(t, err)
		require.Len(t, read.Open, 1)
		require.Equal(t, open.ID, read.Open[0].ID)

		n, err := db.Drawers.Where(ant.Has(&Drawers.Open)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		n, err = db.Drawers.LeftJoinMany(&Drawers.Open).
			Where(ant.Eq(&Drawers.ID, root.ID)).
			Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		n, err = db.Drawers.Where(ant.Has(&Drawers.Open)).
			Update(ctx, ant.Set(&Drawers.Locked, true))
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}

func TestRelationConditionsAreSubqueriesOverEachOthersModels(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		opens(t, func() error {
			_, err := ant.Wrap[SpoolDB](target.Dialect, target.DB)

			return err
		})
	})
}

// Coil asks, while it is being configured, for a join that needs it configured.
type Coil struct {
	ID       int64
	ParentID *int64
	Parent   *Coil
	Children []Coil
}

var (
	Coils = ant.Fields[Coil]()
	coils ant.Table[Coil]
)

func (Coil) Configure(b *ant.ModelBuilder[Coil]) {
	b.HasMany(&Coils.Children).
		ForeignKey(&Coils.ParentID).
		Where(ant.Exists(coils.Join(&Coils.Parent)))
}

type CoilDB struct {
	ant.Context
	Coils ant.Table[Coil]
}

// What cannot be left for later says so, and does not hang (#812).
func TestModelThatWaitsForItselfIsRefused(t *testing.T) {
	testdb.Serial(t)

	limit := meta.ConfigureLimit
	meta.ConfigureLimit = 20 * time.Millisecond

	defer func() { meta.ConfigureLimit = limit }()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		target.Connect(t)

		_, err := ant.Wrap[CoilDB](target.Dialect, target.DB)
		require.ErrorIs(t, err, ant.ErrBadSchema)
		require.ErrorContains(t, err, "Coil.Configure waits for itself")
	})
}
