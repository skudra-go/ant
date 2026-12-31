package writing

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Tick is narrow, so many rows fit one statement's parameters.
type Tick struct {
	ID int64
	N  int
}

func (Tick) Configure(b *ant.ModelBuilder[Tick]) { b.Table("conf_ticks") }

type TickDB struct {
	ant.Context
	Ticks ant.Table[Tick]
}

// A batch larger than one VALUES list takes is split: SQL Server refuses more
// than 1000 rows in one (error 10738), whatever BatchSize says.
func TestInsertManyPastTheRowLimit(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[TickDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		rows := make([]*Tick, 1001)
		for i := range rows {
			rows[i] = &Tick{N: i}
		}

		n, err := db.Ticks.InsertMany(ctx, rows, ant.BatchSize(1500))
		require.NoError(t, err)
		require.EqualValues(t, len(rows), n)

		stored, err := db.Ticks.Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, len(rows), stored)
	})
}

// Pallet is seen through a filter that binds as many values as its context says.
type Pallet struct {
	ID   int64
	Name string
	Dock int
}

// Pallets is Pallet's probe.
var Pallets = ant.Fields[Pallet]()

type docksKey struct{}

// apartKey asks the filter for a condition per dock, which stays that many
// values where a long IN list becomes one array.
type apartKey struct{}

func (Pallet) Configure(b *ant.ModelBuilder[Pallet]) {
	b.Filter("docks", func(ctx context.Context) ant.Cond {
		n, _ := ctx.Value(docksKey{}).(int)
		docks := make([]int, n+1)

		for i := range docks {
			docks[i] = i
		}

		if ctx.Value(apartKey{}) != nil {
			conds := make([]ant.Cond, len(docks))

			for i, dock := range docks {
				conds[i] = ant.Eq(&Pallets.Dock, dock)
			}

			return ant.Or(conds...)
		}

		return ant.In(&Pallets.Dock, docks...)
	})
}

type PalletDB struct {
	ant.Context
	Pallets ant.Table[Pallet]
}

// insertCount counts the INSERT statements a context runs.
type insertCount struct{ n int }

func (c *insertCount) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if strings.HasPrefix(s.SQL, "INSERT") {
		c.n++
	}

	return ctx, nil
}

func (*insertCount) After(context.Context, *ant.Statement, ant.Outcome) {}

// An InsertMany that updates on conflict is split when the values the model's
// filters bind leave too little room for its rows, and only then (#739).
func TestInsertManyWithConflictLeavesRoomForFilters(t *testing.T) {
	// Each of the 199 rows binds its key, its name and its dock. SQLite takes 32,766
	// values, and PostgreSQL gets a list that would pass its limit as one array.
	cases := map[string][]struct{ docks, inserts int }{
		"sqlite":   {{1, 1}, {32169, 1}, {32170, 2}, {32500, 3}, {32763, 199}},
		"postgres": {{1, 1}, {65000, 1}, {65535, 1}, {70000, 1}},
	}

	testdb.ForOnly(
		t,
		[]string{"postgres", "sqlite"},
		func(t *testing.T, target testdb.Target) {
			seen := &insertCount{}

			db, err := ant.Open[PalletDB](
				t.Context(),
				target.Dialect,
				target.DSN,
				ant.WithInterceptor(seen),
			)
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			require.NoError(t, db.EnsureCreated(t.Context()))

			pallets := make([]*Pallet, 199)
			for i := range pallets {
				pallets[i] = &Pallet{ID: int64(i + 1), Name: "stored"}
			}

			// The last one is at a dock that no case's filter lists.
			pallets[198].Dock = 100_000

			_, err = db.Pallets.InsertMany(t.Context(), pallets)
			require.NoError(t, err)

			for _, c := range cases[target.Name] {
				ctx := context.WithValue(t.Context(), docksKey{}, c.docks-1)
				name := strconv.Itoa(c.docks)

				for _, p := range pallets {
					p.Name = name
				}

				seen.n = 0

				n, err := db.Pallets.InsertMany(
					ctx,
					pallets,
					ant.WithConflict(
						ant.OnConflict(&Pallets.ID).DoUpdate(ant.F(&Pallets.Name)),
					),
				)
				require.NoError(t, err, name)
				require.EqualValues(t, 198, n, name)
				require.Equal(t, c.inserts, seen.n, name)

				names, err := ant.Pluck(
					t.Context(),
					db.Pallets.IgnoreFilters().OrderBy(&Pallets.ID),
					&Pallets.Name,
				)
				require.NoError(t, err)
				require.Len(t, names, 199)

				for _, stored := range names[:198] {
					require.Equal(t, name, stored)
				}

				require.Equal(t, "stored", names[198], "the filter hides its row")
			}
		},
	)
}
