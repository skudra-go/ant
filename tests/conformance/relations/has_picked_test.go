package relations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type (
	// PickRegion has shops through nothing, and its best shop's row is picked.
	PickRegion struct {
		ID     int64
		Name   string
		Newest *PickShop
	}

	// PickShop is read through its last order, by a has-one of many.
	PickShop struct {
		ID       int64
		RegionID int64
		Name     string
		Last     *PickOrder
		LastPaid *PickOrder
		LastItem *PickItem // through its orders
		LastTag  *PickTag
	}

	// PickOrder follows another order, which a self-reference reads.
	PickOrder struct {
		ID       int64
		ShopID   int64
		AfterID  *int64
		Status   string
		Rank     int64
		Hidden   bool
		Followup *PickOrder
	}

	PickItem struct {
		ID      int64
		OrderID int64
		Name    string
	}

	// PickTag has no single-column key to name a row by.
	PickTag struct {
		ShopID int64
		Name   string
	}

	PickDB struct {
		ant.Context
		Regions ant.Table[PickRegion]
		Shops   ant.Table[PickShop]
		Orders  ant.Table[PickOrder]
		Items   ant.Table[PickItem]
		Tags    ant.Table[PickTag]
	}
)

var (
	PickRegions = ant.Fields[PickRegion]()
	PickShops   = ant.Fields[PickShop]()
	PickOrders  = ant.Fields[PickOrder]()
	PickItems   = ant.Fields[PickItem]()
	PickTags    = ant.Fields[PickTag]()
)

func (PickRegion) Configure(b *ant.ModelBuilder[PickRegion]) {
	b.Table("conf_pick_regions")
	b.Key(&PickRegions.ID).NotGenerated()
	b.HasOne(&PickRegions.Newest).ForeignKey(&PickShops.RegionID).Latest(&PickShops.ID)
}

func (PickShop) Configure(b *ant.ModelBuilder[PickShop]) {
	b.Table("conf_pick_shops")
	b.Key(&PickShops.ID).NotGenerated()
	b.HasOne(&PickShops.Last).ForeignKey(&PickOrders.ShopID).Latest(&PickOrders.Rank)

	b.HasOne(&PickShops.LastPaid).
		ForeignKey(&PickOrders.ShopID).
		Where(ant.Eq(&PickOrders.Status, "paid")).
		Latest(&PickOrders.Rank)

	b.HasOneThrough(&PickShops.LastItem, &PickOrders.ShopID, &PickItems.OrderID).
		Latest(&PickItems.ID)

	b.HasOne(&PickShops.LastTag).ForeignKey(&PickTags.ShopID).Latest(&PickTags.Name)
}

func (PickOrder) Configure(b *ant.ModelBuilder[PickOrder]) {
	b.Table("conf_pick_orders")
	b.Key(&PickOrders.ID).NotGenerated()
	b.HasOne(&PickOrders.Followup).ForeignKey(&PickOrders.AfterID).Latest(&PickOrders.Rank)
	b.Filter("shown", func(context.Context) ant.Cond { return ant.Eq(&PickOrders.Hidden, false) })
}

func (PickItem) Configure(b *ant.ModelBuilder[PickItem]) {
	b.Table("conf_pick_items")
	b.Key(&PickItems.ID).NotGenerated()
}

func (PickTag) Configure(b *ant.ModelBuilder[PickTag]) {
	b.Table("conf_pick_tags")
	b.CompositeKey(ant.F(&PickTags.ShopID), ant.F(&PickTags.Name))
}

func openPicked(t *testing.T, target testdb.Target) *PickDB {
	t.Helper()

	ctx := t.Context()

	db, err := ant.Open[PickDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	require.NoError(t, db.EnsureCreated(ctx))

	first := int64(1)

	require.NoError(t, db.Regions.Insert(ctx, &PickRegion{ID: 1, Name: "north"}))

	require.NoError(t, db.Shops.Insert(
		ctx,
		&PickShop{ID: 1, RegionID: 1, Name: "one"},
		&PickShop{ID: 2, RegionID: 1, Name: "two"},
		&PickShop{ID: 3, RegionID: 1, Name: "empty"},
	))

	// Shop 1's last order by rank is 2, canceled, as the later one is hidden. Shop
	// 2's are 5 and 4, tied, and the lower key is first.
	require.NoError(t, db.Orders.Insert(
		ctx,
		&PickOrder{
			ID:     1,
			ShopID: 1,
			Status: "paid",
			Rank:   1,
		},
		&PickOrder{
			ID:      2,
			ShopID:  1,
			Status:  "canceled",
			Rank:    5,
			AfterID: &first,
		},
		&PickOrder{
			ID:     3,
			ShopID: 1,
			Status: "paid",
			Rank:   9,
			Hidden: true,
		},
		&PickOrder{
			ID:     4,
			ShopID: 2,
			Status: "paid",
			Rank:   7,
		},
		&PickOrder{
			ID:     5,
			ShopID: 2,
			Status: "open",
			Rank:   7,
		},
		&PickOrder{
			ID:      6,
			ShopID:  2,
			Status:  "open",
			Rank:    2,
			AfterID: &first,
		},
	))

	require.NoError(t, db.Items.Insert(
		ctx,
		&PickItem{ID: 1, OrderID: 1, Name: "tea"},
		&PickItem{ID: 2, OrderID: 2, Name: "jam"},
		&PickItem{ID: 3, OrderID: 4, Name: "tea"},
	))

	return db
}

// HasOne asks about the row that Latest or Oldest picks, the one IncludeOne
// loads, not about any of the rows it picks from.
func TestConformanceHasOneReadsThePickedRow(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openPicked(t, target)
		ctx := t.Context()

		status := func(s string) ant.Cond { return ant.Eq(&PickOrders.Status, s) }

		for name, tt := range map[string]struct {
			cond ant.Cond
			want []int64
		}{
			"the picked row":            {ant.HasOne(&PickShops.Last, status("canceled")), []int64{1}},
			"a row that is not picked":  {ant.HasOne(&PickShops.Last, status("open")), []int64{}},
			"the key breaks a tie":      {ant.HasOne(&PickShops.Last, status("paid")), []int64{2}},
			"negated":                   {ant.Not(ant.HasOne(&PickShops.Last, status("paid"))), []int64{1, 3}},
			"no condition":              {ant.HasOne(&PickShops.Last), []int64{1, 2}},
			"of the scoped rows":        {ant.HasOne(&PickShops.LastPaid, ant.Eq(&PickOrders.Rank, 1)), []int64{1}},
			"through another table":     {ant.HasOne(&PickShops.LastItem, ant.Eq(&PickItems.Name, "jam")), []int64{1}},
			"through, not the last one": {ant.HasOne(&PickShops.LastItem, ant.Eq(&PickItems.Name, "tea")), []int64{2}},
		} {
			t.Run(name, func(t *testing.T) {
				got, err := ant.Pluck(
					ctx,
					db.Shops.Where(tt.cond).OrderBy(&PickShops.ID),
					&PickShops.ID,
				)
				require.NoError(t, err)
				require.ElementsMatch(t, tt.want, got)
			})
		}

		// Order 1 is followed by 2 and 6, and 2 has the higher rank.
		t.Run("of its own table", func(t *testing.T) {
			for s, want := range map[string][]int64{"canceled": {1}, "open": nil} {
				got, err := ant.Pluck(
					ctx,
					db.Orders.Where(ant.HasOne(&PickOrders.Followup, status(s))),
					&PickOrders.ID,
				)
				require.NoError(t, err)
				require.ElementsMatch(t, want, got, s)
			}
		})

		t.Run("one inside another", func(t *testing.T) {
			region := func(cond ant.Cond) int64 {
				n, err := db.Regions.Where(ant.HasOne(&PickRegions.Newest, cond)).Count(ctx)
				require.NoError(t, err)

				return n
			}

			require.Zero(
				t,
				region(ant.HasOne(&PickShops.Last, status("canceled"))),
				"shop 3 is newest",
			)

			_, err := db.Shops.Where(ant.Eq(&PickShops.ID, 3)).Delete(ctx)
			require.NoError(t, err)

			require.EqualValues(t, 1, region(ant.HasOne(&PickShops.Last, status("paid"))))
			require.Zero(t, region(ant.HasOne(&PickShops.Last, status("open"))))

			require.NoError(t, db.Shops.Insert(ctx, &PickShop{ID: 3, RegionID: 1, Name: "empty"}))
		})

		t.Run("a composite key", func(t *testing.T) {
			_, err := db.Shops.Where(ant.HasOne(&PickShops.LastTag, ant.Eq(&PickTags.Name, "a"))).
				All(ctx)
			require.ErrorIs(t, err, ant.ErrNotImplemented)
			require.ErrorContains(t, err, "PickShop.LastTag")

			_, err = db.Shops.Where(ant.HasOne(&PickShops.LastTag)).All(ctx)
			require.NoError(t, err, "whether there is a row needs no key")
		})
	})
}

// Join and LeftJoin through a has-one with Latest or Oldest give each owner once,
// with the row IncludeOne loads.
func TestConformanceJoinReadsThePickedRow(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openPicked(t, target)
		ctx := t.Context()

		type pair struct{ Shop, Other int64 }

		pairs := func(t *testing.T, q *ant.Join2[PickShop, PickOrder]) []pair {
			t.Helper()

			out, err := q.Select(func(s *PickShop, o *PickOrder) pair {
				if o == nil {
					return pair{Shop: s.ID}
				}

				return pair{s.ID, o.ID}
			}).All(ctx)
			require.NoError(t, err)

			return out
		}

		shops := db.Shops.OrderBy(&PickShops.ID)

		require.Equal(t, []pair{{1, 2}, {2, 4}}, pairs(t, shops.Join(&PickShops.Last)))
		require.Equal(t, []pair{{1, 2}, {2, 4}, {3, 0}}, pairs(t, shops.LeftJoin(&PickShops.Last)))
		require.Equal(t, []pair{{1, 1}, {2, 4}}, pairs(t, shops.Join(&PickShops.LastPaid)))

		require.Equal(
			t,
			[]pair{{1, 3}, {2, 4}},
			pairs(t, shops.IgnoreFilters().Join(&PickShops.Last)),
			"with no filters, the hidden order is the last one",
		)

		t.Run("through another table", func(t *testing.T) {
			got, err := shops.LeftJoin(&PickShops.LastItem).
				Select(func(s *PickShop, i *PickItem) pair {
					if i == nil {
						return pair{Shop: s.ID}
					}

					return pair{s.ID, i.ID}
				}).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []pair{{1, 2}, {2, 3}, {3, 0}}, got, "each shop once")
		})

		t.Run("of its own table", func(t *testing.T) {
			n, err := db.Orders.Query().Join(&PickOrders.Followup).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("a composite key", func(t *testing.T) {
			_, err := shops.Join(&PickShops.LastTag).Count(ctx)
			require.ErrorIs(t, err, ant.ErrNotImplemented)
		})
	})
}

// A polymorphic type column on the owner is read from the owner, also where the
// relation is to the owner's own table.
func TestConformanceHasAndJoinReadAnOwnersMorphType(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		fixture.JrTables(t, target)

		db, err := ant.Open[fixture.JrDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		one := int64(1)

		// Note 2 is about note 1, and note 3 about essay 1.
		require.NoError(t, db.JrNotes.Insert(
			ctx,
			&fixture.JrNote{ID: 1, OwnerType: "essay", OwnerID: 1},
			&fixture.JrNote{
				ID:         2,
				OwnerType:  "essay",
				OwnerID:    1,
				ParentType: "note",
				ParentID:   &one,
			},
			&fixture.JrNote{
				ID:         3,
				OwnerType:  "essay",
				OwnerID:    1,
				ParentType: "essay",
				ParentID:   &one,
			},
		))

		got, err := ant.Pluck(
			ctx,
			db.JrNotes.Where(ant.HasOne(&fixture.JrNotes.Parent)),
			&fixture.JrNotes.ID,
		)
		require.NoError(t, err)
		require.Equal(t, []int64{2}, got)

		n, err := db.JrNotes.Query().Join(&fixture.JrNotes.Parent).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	})
}
