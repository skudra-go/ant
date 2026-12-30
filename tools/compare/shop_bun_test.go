package compare

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// BunOrder is an Order with Bun's soft delete.
type BunOrder struct {
	bun.BaseModel `bun:"table:orders,alias:o"`

	ID         int64     `bun:",pk,autoincrement"`
	CreatedAt  time.Time `bun:",nullzero,notnull,default:current_timestamp"`
	UpdatedAt  time.Time `bun:",nullzero,notnull,default:current_timestamp"`
	DeletedAt  time.Time `bun:",soft_delete,nullzero"`
	CustomerID int64
	Customer   *Customer `bun:"rel:belongs-to,join:customer_id=id"`
	Status     string
	PlacedAt   time.Time
	Total      int64
	Note       string
	Version    int
	Items      []Item `bun:"rel:has-many,join:id=order_id"`
}

// BeforeAppendModel is Bun's hook for every query on the model.
func (o *BunOrder) BeforeAppendModel(_ context.Context, query bun.Query) error {
	switch query.(type) {
	case *bun.InsertQuery, *bun.UpdateQuery:
		return checkOrder(o.CustomerID, o.Total, &o.Note)
	}

	return nil
}

type bunShop struct{ db *bun.DB }

func newBunShop(db *bun.DB) *bunShop { return &bunShop{db} }

func (s *bunShop) page(ctx context.Context, number int, describe bool) (int, pageOf, error) {
	var (
		out   pageOf
		found []*BunOrder
	)

	// Customer is a belongs-to relation, which Bun joins, so it can be a condition.
	total, err := s.db.NewSelect().
		Model(&found).
		Relation("Customer").
		Relation("Items", func(q *bun.SelectQuery) *bun.SelectQuery { return q.Order("item.id") }).
		Relation("Items.Product").
		Where("o.status = ?", "paid").
		Where("customer.tier = ?", "gold").
		Order("o.placed_at DESC", "o.id DESC").
		Limit(pageSize).
		Offset(int64(number-1) * pageSize).
		ScanAndCount(ctx)
	if err != nil {
		return 0, out, err
	}

	out.total = int64(total)

	if describe {
		for _, o := range found {
			out.describe([]*Order{{
				ID:       o.ID,
				Customer: o.Customer,
				Note:     o.Note,
				Items:    o.Items,
			}})
		}
	}

	return len(found), out, nil
}

func (s *bunShop) checkout(ctx context.Context, customer int64, ids []int64) (int64, error) {
	var order BunOrder

	err := s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var c Customer
		if err := tx.NewSelect().Model(&c).Where("id = ?", customer).Scan(ctx); err != nil {
			return err
		}

		var found []*Product
		if err := tx.NewSelect().
			Model(&found).
			Where("id IN (?)", bun.In(ids)).
			Scan(ctx); err != nil {
			return err
		}

		byID := make(map[int64]*Product, len(found))

		for _, p := range found {
			byID[p.ID] = p
		}

		order = BunOrder{
			CustomerID: c.ID,
			Status:     "new",
			PlacedAt:   time.Now(),
			Note:       " by hand ",
			Version:    1,
		}

		// One UPDATE takes one of each.
		taken, err := tx.NewUpdate().
			Model((*Product)(nil)).
			Set("stock = stock - 1").
			Where("id IN (?)", bun.In(ids)).
			Where("stock >= 1").
			Exec(ctx)
		if err != nil {
			return err
		}

		if n, err := taken.RowsAffected(); err != nil || n != int64(len(ids)) {
			return errOutOfStock
		}

		lines := make([]Item, len(ids))

		for i, id := range ids {
			order.Total += byID[id].Price
			lines[i] = Item{ProductID: id, Quantity: 1, Price: byID[id].Price}
		}

		if _, err := tx.NewInsert().Model(&order).Exec(ctx); err != nil {
			return err
		}

		for i := range lines {
			lines[i].OrderID = order.ID
		}

		_, err = tx.NewInsert().Model(&lines).Exec(ctx)

		return err
	})

	return order.ID, err
}

func (s *bunShop) edit(ctx context.Context, id, quantity int64) error {
	return s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var o BunOrder
		if err := tx.NewSelect().
			Model(&o).
			Relation("Items", func(q *bun.SelectQuery) *bun.SelectQuery {
				return q.Order("item.id")
			}).
			Where("o.id = ?", id).
			Scan(ctx); err != nil {
			return err
		}

		last := o.Items[len(o.Items)-1]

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

		read := o.Version
		o.Version++
		o.UpdatedAt = time.Now()

		saved, err := tx.NewUpdate().
			Model(&o).
			Column("total", "note", "version", "updated_at").
			WherePK().
			Where("version = ?", read).
			Exec(ctx)
		if err != nil {
			return err
		}

		if n, err := saved.RowsAffected(); err != nil || n != 1 {
			return errStale
		}

		if _, err := tx.NewUpdate().
			Model(&o.Items[0]).
			Column("quantity").
			WherePK().
			Exec(ctx); err != nil {
			return err
		}

		if _, err := tx.NewDelete().Model(&last).WherePK().Exec(ctx); err != nil {
			return err
		}

		_, err = tx.NewInsert().Model(&added).Exec(ctx)

		return err
	})
}

func (s *bunShop) best(ctx context.Context) ([]Best, error) {
	var out []Best

	err := s.db.NewSelect().
		Model((*Item)(nil)).
		ColumnExpr("p.name, sum(item.quantity) AS units, sum(item.quantity * item.price) AS revenue").
		Join("JOIN orders AS o ON o.id = item.order_id AND o.deleted_at IS NULL").
		Join("JOIN products AS p ON p.id = item.product_id").
		Where("o.status = ?", "sent").
		Group("p.id", "p.name").
		OrderExpr("revenue DESC, p.name").
		Limit(10).
		Scan(ctx, &out)

	return out, err
}

func (s *bunShop) list(ctx context.Context, f filter) ([]Line, error) {
	q := s.db.NewSelect().
		Model((*BunOrder)(nil)).
		ColumnExpr("o.id, c.name AS customer, o.total, o.placed_at").
		Join("JOIN customers AS c ON c.id = o.customer_id")

	if f.status != "" {
		q = q.Where("o.status = ?", f.status)
	}

	if f.least > 0 {
		q = q.Where("o.total >= ?", f.least)
	}

	if f.customer != "" {
		q = q.Where("c.name LIKE ?", "%"+f.customer+"%")
	}

	var out []Line

	err := q.Order("o.placed_at DESC", "o.id DESC").Limit(pageSize).Scan(ctx, &out)

	return out, err
}

func (s *bunShop) upsert(ctx context.Context, products []*Product) error {
	_, err := s.db.NewInsert().
		Model(&products).
		On("CONFLICT (sku) DO UPDATE").
		Set("price = EXCLUDED.price").
		Exec(ctx)

	return err
}

func (s *bunShop) reprice(ctx context.Context, price func(id int64) int64) error {
	var found []*Product
	if err := s.db.NewSelect().Model(&found).Where("id <= ?", batch).Scan(ctx); err != nil {
		return err
	}

	for _, p := range found {
		p.Price = price(p.ID)
	}

	_, err := s.db.NewUpdate().Model(&found).Column("price").Bulk().Exec(ctx)

	return err
}
