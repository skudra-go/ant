package compare

import (
	"context"
	"testing"
	"time"

	"github.com/skudra-go/ant"
	antpg "github.com/skudra-go/ant/dialect/postgres"
)

// ShopDB is ant's context for the shop.
type ShopDB struct {
	ant.Context
	Customers ant.Table[Customer]
	Products  ant.Table[Product]
	Orders    ant.Table[Order]
	Items     ant.Table[Item]
}

var (
	customers = ant.Fields[Customer]()
	products  = ant.Fields[Product]()
	orders    = ant.Fields[Order]()
	items     = ant.Fields[Item]()
	bests     = ant.Fields[Best]()
)

// BeforeInsert and BeforeUpdate are ant's hooks.
func (o *Order) BeforeInsert(context.Context) error {
	return checkOrder(o.CustomerID, o.Total, &o.Note)
}

func (o *Order) BeforeUpdate(context.Context) error {
	return checkOrder(o.CustomerID, o.Total, &o.Note)
}

// antShop loads, edits and saves. Untracked reads the page with NoTracking.
type antShop struct {
	db        *ShopDB
	untracked bool
}

func newAntShops(tb testing.TB, l *libraries) (tracked, untracked shop) {
	db, err := ant.Wrap[ShopDB](antpg.Dialect, l.plain)
	if err != nil {
		tb.Fatal(err)
	}

	return &antShop{db: db}, &antShop{db: db, untracked: true}
}

func (s *antShop) page(ctx context.Context, number int, describe bool) (int, pageOf, error) {
	var out pageOf

	q := ant.Session(s.db).Orders.Query()

	if s.untracked {
		q = s.db.Orders.NoTracking()
	}

	page, err := q.
		Where(
			ant.Eq(&orders.Status, "paid"),
			ant.HasOne(&orders.Customer, ant.Eq(&customers.Tier, "gold")),
		).
		IncludeJoined(&orders.Customer).
		Include(&orders.Items, func(q *ant.Query[Item]) *ant.Query[Item] {
			return q.IncludeJoined(&items.Product).OrderBy(&items.ID)
		}).
		OrderByDesc(&orders.PlacedAt).
		ThenByDesc(&orders.ID).
		Page(ctx, number, pageSize)
	if err != nil {
		return 0, out, err
	}

	out.total = page.Total

	if describe {
		out.describe(page.Items)
	}

	return len(page.Items), out, nil
}

func (s *antShop) checkout(ctx context.Context, customer int64, ids []int64) (int64, error) {
	var order *Order

	err := s.db.Tx(
		ctx,
		func(tx *ShopDB) error {
			s := ant.Session(tx)

			c, err := s.Customers.Find(ctx, customer)
			if err != nil {
				return err
			}

			found, err := s.Products.Where(ant.In(&products.ID, ids...)).ForUpdate().All(ctx)
			if err != nil {
				return err
			}

			byID := make(map[int64]*Product, len(found))

			for _, p := range found {
				byID[p.ID] = p
			}

			order = &Order{
				CustomerID: c.ID,
				Status:     "new",
				PlacedAt:   time.Now(),
				Note:       " by hand ",
				Items:      make([]Item, 0, len(ids)),
			}

			for _, id := range ids {
				p := byID[id]
				if p.Stock < 1 {
					return errOutOfStock
				}

				p.Stock--
				order.Total += p.Price
				order.Items = append(order.Items, Item{ProductID: id, Quantity: 1, Price: p.Price})
			}

			if err := ant.Add(ctx, s, order); err != nil {
				return err
			}

			return s.SaveChanges(ctx)
		},
		ant.AllOrNothing(),
	)
	if err != nil {
		return 0, err
	}

	return order.ID, nil
}

func (s *antShop) edit(ctx context.Context, id, quantity int64) error {
	db := ant.Session(s.db)

	o, err := db.Orders.
		Include(&orders.Items, func(q *ant.Query[Item]) *ant.Query[Item] {
			return q.OrderBy(&items.ID)
		}).
		Find(ctx, id)
	if err != nil {
		return err
	}

	o.Items[0].Quantity = quantity
	o.Items[len(o.Items)-1] = Item{ProductID: quantity, Quantity: 1, Price: 100}
	o.Note = " edited "
	o.Total = 0

	for _, i := range o.Items {
		o.Total += i.Quantity * i.Price
	}

	return db.SaveChanges(ctx)
}

func (s *antShop) best(ctx context.Context) ([]Best, error) {
	revenue := ant.SumExpr(ant.Col(&items.Quantity).TimesExpr(ant.Col(&items.Price)))

	return ant.Project[Best](
		ant.Then(
			s.db.Items.
				Join(&items.Product).
				JoinOn[Order](ant.EqCol(&orders.ID, &items.OrderID)).
				Where(ant.Eq(&orders.Status, "sent")).
				GroupBy(&products.ID),
			&products.Name,
		).
			Order(revenue.Desc(), ant.Col(&products.Name).Asc()).
			Limit(10),
		ant.Into(&bests.Name, &products.Name),
		ant.IntoExpr(&bests.Units, ant.Sum(&items.Quantity)),
		ant.IntoExpr(&bests.Revenue, revenue),
	).All(ctx)
}
