package compare

import (
	"context"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/skudra-go/ant/tools/compare/ent"
	entcustomer "github.com/skudra-go/ant/tools/compare/ent/customer"
	entitem "github.com/skudra-go/ant/tools/compare/ent/item"
	entorder "github.com/skudra-go/ant/tools/compare/ent/order"
	entproduct "github.com/skudra-go/ant/tools/compare/ent/product"
	_ "github.com/skudra-go/ant/tools/compare/ent/runtime" // runs the hooks of the schema
	entschema "github.com/skudra-go/ant/tools/compare/ent/schema"
)

type entShop struct{ client *ent.Client }

func newEntShop(client *ent.Client) *entShop { return &entShop{client} }

func (s *entShop) page(ctx context.Context, number int, describe bool) (int, pageOf, error) {
	var out pageOf

	paid := s.client.Order.Query().
		Where(
			entorder.DeletedAtIsNil(),
			entorder.Status("paid"),
			entorder.HasCustomerWith(entcustomer.Tier("gold")),
		)

	total, err := paid.Clone().Count(ctx)
	if err != nil {
		return 0, out, err
	}

	found, err := paid.
		WithCustomer().
		WithItems(func(q *ent.ItemQuery) { q.WithProduct().Order(entitem.ByID()) }).
		Order(
			entorder.ByPlacedAt(entsql.OrderDesc()),
			entorder.ByID(entsql.OrderDesc()),
		).
		Limit(pageSize).
		Offset((number - 1) * pageSize).
		All(ctx)
	if err != nil {
		return 0, out, err
	}

	out.total = int64(total)

	if describe {
		for _, o := range found {
			out.add(o.ID, o.Edges.Customer.Name, o.Note)

			for _, i := range o.Edges.Items {
				a := i.Edges.Product.Attributes
				out.add(i.ID, i.Edges.Product.Name, a.Color+a.Sizes[2])
			}
		}
	}

	return len(found), out, nil
}

// inTx runs f in a transaction, as ent's documentation shows.
func (s *entShop) inTx(ctx context.Context, f func(tx *ent.Tx) error) error {
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return err
	}

	if err := f(tx); err != nil {
		tx.Rollback()

		return err
	}

	return tx.Commit()
}

func (s *entShop) checkout(ctx context.Context, customer int64, ids []int64) (int64, error) {
	var order *ent.Order

	err := s.inTx(ctx, func(tx *ent.Tx) error {
		c, err := tx.Customer.Get(ctx, customer)
		if err != nil {
			return err
		}

		found, err := tx.Product.Query().Where(entproduct.IDIn(ids...)).All(ctx)
		if err != nil {
			return err
		}

		byID := make(map[int64]*ent.Product, len(found))

		for _, p := range found {
			byID[p.ID] = p
		}

		// One UPDATE takes one of each.
		taken, err := tx.Product.Update().
			Where(entproduct.IDIn(ids...), entproduct.StockGTE(1)).
			AddStock(-1).
			Save(ctx)
		if err != nil {
			return err
		}

		if taken != len(ids) {
			return errOutOfStock
		}

		var total int64

		for _, id := range ids {
			total += byID[id].Price
		}

		order, err = tx.Order.Create().
			SetCustomerID(c.ID).
			SetStatus("new").
			SetPlacedAt(time.Now()).
			SetNote(" by hand ").
			SetTotal(total).
			Save(ctx)
		if err != nil {
			return err
		}

		lines := make([]*ent.ItemCreate, len(ids))

		for i, id := range ids {
			lines[i] = tx.Item.Create().
				SetOrderID(order.ID).
				SetProductID(id).
				SetQuantity(1).
				SetPrice(byID[id].Price)
		}

		return tx.Item.CreateBulk(lines...).Exec(ctx)
	})
	if err != nil {
		return 0, err
	}

	return order.ID, nil
}

func (s *entShop) edit(ctx context.Context, id, quantity int64) error {
	return s.inTx(ctx, func(tx *ent.Tx) error {
		o, err := tx.Order.Query().
			Where(entorder.ID(id), entorder.DeletedAtIsNil()).
			WithItems(func(q *ent.ItemQuery) { q.Order(entitem.ByID()) }).
			Only(ctx)
		if err != nil {
			return err
		}

		lines := o.Edges.Items
		first, last := lines[0], lines[len(lines)-1]
		total := quantity*first.Price + 100

		for _, i := range lines[1 : len(lines)-1] {
			total += i.Quantity * i.Price
		}

		saved, err := tx.Order.Update().
			Where(entorder.ID(id), entorder.Version(o.Version)).
			SetTotal(total).
			SetNote(" edited ").
			AddVersion(1).
			Save(ctx)
		if err != nil {
			return err
		}

		if saved != 1 {
			return errStale
		}

		if err := tx.Item.Update().
			Where(entitem.ID(first.ID)).
			SetQuantity(quantity).
			Exec(ctx); err != nil {
			return err
		}

		if err := tx.Item.DeleteOne(last).Exec(ctx); err != nil {
			return err
		}

		return tx.Item.Create().
			SetOrderID(id).
			SetProductID(quantity).
			SetQuantity(1).
			SetPrice(100).
			Exec(ctx)
	})
}

// best takes SQL, as ent's grouping does not reach the columns of a second join.
func (s *entShop) best(ctx context.Context) ([]Best, error) {
	var out []Best

	rows, err := s.client.QueryContext(ctx, bestSQL)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	return out, entsql.ScanSlice(rows, &out)
}

// list loads the customers, as ent reads a relation, with only their names.
func (s *entShop) list(ctx context.Context, f filter) ([]Line, error) {
	q := s.client.Order.Query().Where(entorder.DeletedAtIsNil())

	if f.status != "" {
		q = q.Where(entorder.Status(f.status))
	}

	if f.least > 0 {
		q = q.Where(entorder.TotalGTE(f.least))
	}

	if f.customer != "" {
		q = q.Where(entorder.HasCustomerWith(entcustomer.NameContains(f.customer)))
	}

	q = q.WithCustomer(func(q *ent.CustomerQuery) { q.Select(entcustomer.FieldName) }).
		Order(
			entorder.ByPlacedAt(entsql.OrderDesc()),
			entorder.ByID(entsql.OrderDesc()),
		).
		Limit(pageSize)

	q.Select(entorder.FieldTotal, entorder.FieldPlacedAt, entorder.FieldCustomerID)

	found, err := q.All(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]Line, len(found))

	for i, o := range found {
		out[i] = Line{o.ID, o.Edges.Customer.Name, o.Total, o.PlacedAt}
	}

	return out, nil
}

func (s *entShop) creates(products []*Product) []*ent.ProductCreate {
	out := make([]*ent.ProductCreate, len(products))

	for i, p := range products {
		out[i] = s.client.Product.Create().
			SetSku(p.SKU).
			SetName(p.Name).
			SetPrice(p.Price).
			SetStock(p.Stock).
			SetAttributes(entschema.Attributes(p.Attributes))
	}

	return out
}

func (s *entShop) upsert(ctx context.Context, products []*Product) error {
	return s.client.Product.CreateBulk(s.creates(products)...).
		OnConflictColumns(entproduct.FieldSku).
		Update(func(u *ent.ProductUpsert) { u.UpdatePrice() }).
		Exec(ctx)
}

// reprice is an upsert too, since ent has no update of many rows with a value each.
func (s *entShop) reprice(ctx context.Context, price func(id int64) int64) error {
	found, err := s.client.Product.Query().Where(entproduct.IDLTE(batch)).All(ctx)
	if err != nil {
		return err
	}

	rows := make([]*ent.ProductCreate, len(found))

	for i, p := range found {
		rows[i] = s.client.Product.Create().
			SetID(p.ID).
			SetSku(p.Sku).
			SetName(p.Name).
			SetPrice(price(p.ID)).
			SetStock(p.Stock).
			SetAttributes(p.Attributes)
	}

	return s.client.Product.CreateBulk(rows...).
		OnConflictColumns(entproduct.FieldID).
		Update(func(u *ent.ProductUpsert) { u.UpdatePrice() }).
		Exec(ctx)
}
