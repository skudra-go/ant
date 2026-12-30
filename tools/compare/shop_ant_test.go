package compare

import (
	"context"
	"time"

	"github.com/skudra-go/ant"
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
	lines     = ant.Fields[Line]()
)

// BeforeInsert and BeforeUpdate are ant's hooks.
func (o *Order) BeforeInsert(context.Context) error {
	return checkOrder(o.CustomerID, o.Total, &o.Note)
}

func (o *Order) BeforeUpdate(context.Context) error {
	return checkOrder(o.CustomerID, o.Total, &o.Note)
}

// antShop loads, edits and calls SaveChanges, on a session that tracks.
type antShop struct{ db *ShopDB }

// antPlainShop tracks nothing and says what to write, as the other libraries do.
// What reads or writes no entity is the same in both.
type antPlainShop struct{ antShop }

func (s *antShop) page(ctx context.Context, number int, describe bool) (int, pageOf, error) {
	return pageFrom(ctx, ant.Session(s.db).Orders.Query(), number, describe)
}

func (s *antPlainShop) page(ctx context.Context, number int, describe bool) (int, pageOf, error) {
	return pageFrom(ctx, s.db.Orders.NoTracking(), number, describe)
}

func pageFrom(
	ctx context.Context,
	q *ant.Query[Order],
	number int,
	describe bool,
) (int, pageOf, error) {
	var out pageOf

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

func (s *antPlainShop) checkout(ctx context.Context, customer int64, ids []int64) (int64, error) {
	var order *Order

	err := s.db.Tx(
		ctx,
		func(tx *ShopDB) error {
			c, err := tx.Customers.NoTracking().Find(ctx, customer)
			if err != nil {
				return err
			}

			found, err := tx.Products.NoTracking().Where(ant.In(&products.ID, ids...)).All(ctx)
			if err != nil {
				return err
			}

			byID := make(map[int64]*Product, len(found))

			for _, p := range found {
				byID[p.ID] = p
			}

			// One UPDATE takes one of each.
			taken, err := tx.Products.
				Where(ant.In(&products.ID, ids...), ant.Gte(&products.Stock, 1)).
				Update(ctx, ant.Inc(&products.Stock, -1))
			if err != nil {
				return err
			}

			if taken != int64(len(ids)) {
				return errOutOfStock
			}

			order = &Order{
				CustomerID: c.ID,
				Status:     "new",
				PlacedAt:   time.Now(),
				Note:       " by hand ",
			}

			added := make([]*Item, len(ids))

			for i, id := range ids {
				order.Total += byID[id].Price
				added[i] = &Item{ProductID: id, Quantity: 1, Price: byID[id].Price}
			}

			if err := tx.Orders.Insert(ctx, order); err != nil {
				return err
			}

			for _, i := range added {
				i.OrderID = order.ID
			}

			_, err = tx.Items.InsertMany(ctx, added)

			return err
		},
		ant.AllOrNothing(),
	)
	if err != nil {
		return 0, err
	}

	return order.ID, nil
}

func (s *antPlainShop) edit(ctx context.Context, id, quantity int64) error {
	return s.db.Tx(
		ctx,
		func(tx *ShopDB) error {
			o, err := tx.Orders.
				NoTracking().
				Include(&orders.Items, func(q *ant.Query[Item]) *ant.Query[Item] {
					return q.OrderBy(&items.ID)
				}).
				Find(ctx, id)
			if err != nil {
				return err
			}

			first, last := o.Items[0], o.Items[len(o.Items)-1]

			added := Item{
				OrderID:   id,
				ProductID: quantity,
				Quantity:  1,
				Price:     100,
			}

			o.Items[0].Quantity = quantity
			o.Items[len(o.Items)-1] = added
			o.Note = " edited "
			o.Total = 0

			for _, i := range o.Items {
				o.Total += i.Quantity * i.Price
			}

			// Writes the order alone, runs its hook and checks its version.
			if err := tx.Orders.Update(ctx, o); err != nil {
				return err
			}

			if _, err := tx.Items.
				Where(ant.Eq(&items.ID, first.ID)).
				Update(ctx, ant.Set(&items.Quantity, quantity)); err != nil {
				return err
			}

			if err := tx.Items.DeleteByID(ctx, last.ID); err != nil {
				return err
			}

			return tx.Items.Insert(ctx, &added)
		},
		ant.AllOrNothing(),
	)
}

func (s *antShop) list(ctx context.Context, f filter) ([]Line, error) {
	q := s.db.Orders.
		OrderByDesc(&orders.PlacedAt).
		ThenByDesc(&orders.ID).
		Limit(pageSize).
		Join(&orders.Customer)

	if f.status != "" {
		q = q.Where(ant.Eq(&orders.Status, f.status))
	}

	if f.least > 0 {
		q = q.Where(ant.Gte(&orders.Total, f.least))
	}

	if f.customer != "" {
		q = q.Where(ant.Contains(&customers.Name, f.customer))
	}

	return ant.Project[Line](
		q,
		ant.Into(&lines.ID, &orders.ID),
		ant.Into(&lines.Customer, &customers.Name),
		ant.Into(&lines.Total, &orders.Total),
		ant.Into(&lines.PlacedAt, &orders.PlacedAt),
	).All(ctx)
}

func (s *antShop) upsert(ctx context.Context, rows []*Product) error {
	_, err := s.db.Products.InsertMany(
		ctx,
		rows,
		ant.WithConflict(ant.OnConflict(&products.SKU).DoUpdate(ant.F(&products.Price))),
	)

	return err
}

func (s *antShop) reprice(ctx context.Context, price func(id int64) int64) error {
	db := ant.Session(s.db)

	found, err := db.Products.Where(ant.Lte(&products.ID, batch)).All(ctx)
	if err != nil {
		return err
	}

	for _, p := range found {
		p.Price = price(p.ID)
	}

	return db.SaveChanges(ctx)
}

func (s *antPlainShop) reprice(ctx context.Context, price func(id int64) int64) error {
	found, err := s.db.Products.NoTracking().Where(ant.Lte(&products.ID, batch)).All(ctx)
	if err != nil {
		return err
	}

	for _, p := range found {
		p.Price = price(p.ID)
	}

	_, err = s.db.Products.UpdateMany(ctx, found, ant.F(&products.Price))

	return err
}
