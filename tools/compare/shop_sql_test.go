package compare

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// sqlShop is the shop by hand, on database/sql.
type sqlShop struct{ db *sql.DB }

const (
	orderColumns   = "o.id, o.created_at, o.updated_at, o.deleted_at, o.customer_id, o.status, o.placed_at, o.total, o.note, o.version"
	productColumns = "id, sku, name, price, stock, attributes"
)

func scanOrder(row interface{ Scan(...any) error }, o *Order, more ...any) error {
	return row.Scan(append(
		[]any{
			&o.ID,
			&o.CreatedAt,
			&o.UpdatedAt,
			&o.DeletedAt,
			&o.CustomerID,
			&o.Status,
			&o.PlacedAt,
			&o.Total,
			&o.Note,
			&o.Version,
		},
		more...,
	)...)
}

func (s *sqlShop) page(ctx context.Context, number int, describe bool) (int, pageOf, error) {
	var out pageOf

	const from = ` FROM orders o JOIN customers c ON c.id = o.customer_id
		WHERE o.deleted_at IS NULL AND o.status = $1 AND c.tier = $2`

	if err := s.db.QueryRowContext(ctx, "SELECT count(*)"+from, "paid", "gold").
		Scan(&out.total); err != nil {
		return 0, out, err
	}

	rows, err := s.db.QueryContext(
		ctx,
		"SELECT "+orderColumns+", c.id, c.created_at, c.name, c.email, c.tier"+from+
			" ORDER BY o.placed_at DESC, o.id DESC LIMIT $3 OFFSET $4",
		"paid",
		"gold",
		pageSize,
		(number-1)*pageSize,
	)
	if err != nil {
		return 0, out, err
	}

	defer rows.Close()

	orders := make([]*Order, 0, pageSize)
	ids := make([]int64, 0, pageSize)
	byID := make(map[int64]*Order, pageSize)

	for rows.Next() {
		o, c := new(Order), new(Customer)
		if err := scanOrder(rows, o, &c.ID, &c.CreatedAt, &c.Name, &c.Email, &c.Tier); err != nil {
			return 0, out, err
		}

		o.Customer = c
		orders, ids = append(orders, o), append(ids, o.ID)
		byID[o.ID] = o
	}

	if err := rows.Err(); err != nil {
		return 0, out, err
	}

	rows, err = s.db.QueryContext(
		ctx,
		`SELECT i.id, i.order_id, i.product_id, i.quantity, i.price, p.id, p.sku, p.name, p.price, p.stock, p.attributes
		FROM items i JOIN products p ON p.id = i.product_id WHERE i.order_id = ANY($1) ORDER BY i.id`,
		ids,
	)
	if err != nil {
		return 0, out, err
	}

	defer rows.Close()

	for rows.Next() {
		var (
			i          Item
			p          Product
			attributes []byte
		)

		if err := rows.Scan(
			&i.ID,
			&i.OrderID,
			&i.ProductID,
			&i.Quantity,
			&i.Price,
			&p.ID,
			&p.SKU,
			&p.Name,
			&p.Price,
			&p.Stock,
			&attributes,
		); err != nil {
			return 0, out, err
		}

		if err := json.Unmarshal(attributes, &p.Attributes); err != nil {
			return 0, out, err
		}

		i.Product = &p
		o := byID[i.OrderID]
		o.Items = append(o.Items, i)
	}

	if err := rows.Err(); err != nil {
		return 0, out, err
	}

	if describe {
		out.describe(orders)
	}

	return len(orders), out, nil
}

// describe adds orders to p.
func (p *pageOf) describe(orders []*Order) {
	for _, o := range orders {
		p.add(o.ID, o.Customer.Name, o.Note)

		for _, i := range o.Items {
			p.add(i.ID, i.Product.Name, i.Product.Attributes.Color+i.Product.Attributes.Sizes[2])
		}
	}
}

func (s *sqlShop) products(
	ctx context.Context,
	tx *sql.Tx,
	ids []int64,
) (map[int64]*Product, error) {
	rows, err := tx.QueryContext(
		ctx,
		"SELECT "+productColumns+" FROM products WHERE id = ANY($1)",
		ids,
	)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	out := make(map[int64]*Product, len(ids))

	for rows.Next() {
		var (
			p          = new(Product)
			attributes []byte
		)

		if err := rows.Scan(&p.ID, &p.SKU, &p.Name, &p.Price, &p.Stock, &attributes); err != nil {
			return nil, err
		}

		if err := json.Unmarshal(attributes, &p.Attributes); err != nil {
			return nil, err
		}

		out[p.ID] = p
	}

	return out, rows.Err()
}

func (s *sqlShop) checkout(ctx context.Context, customer int64, products []int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}

	defer tx.Rollback()

	var c Customer
	if err := tx.QueryRowContext(ctx, "SELECT id, created_at, name, email, tier FROM customers WHERE id = $1", customer).
		Scan(&c.ID, &c.CreatedAt, &c.Name, &c.Email, &c.Tier); err != nil {
		return 0, err
	}

	found, err := s.products(ctx, tx, products)
	if err != nil {
		return 0, err
	}

	now := time.Now()
	o := Order{
		CustomerID: c.ID,
		Status:     "new",
		PlacedAt:   now,
		Note:       " by hand ",
		Version:    1,
	}

	quantities, prices := make([]int64, len(products)), make([]int64, len(products))

	for i, id := range products {
		quantities[i], prices[i] = 1, found[id].Price
		o.Total += found[id].Price
	}

	if err := checkOrder(o.CustomerID, o.Total, &o.Note); err != nil {
		return 0, err
	}

	taken, err := tx.ExecContext(
		ctx,
		`UPDATE products p SET stock = p.stock - v.quantity
		FROM unnest($1::bigint[], $2::bigint[]) AS v (id, quantity) WHERE p.id = v.id AND p.stock >= v.quantity`,
		products,
		quantities,
	)
	if err != nil {
		return 0, err
	}

	if n, err := taken.RowsAffected(); err != nil || n != int64(len(products)) {
		return 0, errOutOfStock
	}

	if err := tx.QueryRowContext(
		ctx,
		`INSERT INTO orders (created_at, updated_at, customer_id, status, placed_at, total, note, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		now,
		now,
		o.CustomerID,
		o.Status,
		o.PlacedAt,
		o.Total,
		o.Note,
		o.Version,
	).Scan(&o.ID); err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO items (order_id, product_id, quantity, price)
		SELECT $1, * FROM unnest($2::bigint[], $3::bigint[], $4::bigint[])`,
		o.ID,
		products,
		quantities,
		prices,
	); err != nil {
		return 0, err
	}

	return o.ID, tx.Commit()
}

func (s *sqlShop) edit(ctx context.Context, id, quantity int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	defer tx.Rollback()

	var o Order
	if err := scanOrder(
		tx.QueryRowContext(
			ctx,
			"SELECT "+orderColumns+" FROM orders o WHERE o.id = $1 AND o.deleted_at IS NULL",
			id,
		),
		&o,
	); err != nil {
		return err
	}

	rows, err := tx.QueryContext(
		ctx,
		"SELECT id, order_id, product_id, quantity, price FROM items WHERE order_id = $1 ORDER BY id",
		id,
	)
	if err != nil {
		return err
	}

	defer rows.Close()

	for rows.Next() {
		var i Item
		if err := rows.Scan(&i.ID, &i.OrderID, &i.ProductID, &i.Quantity, &i.Price); err != nil {
			return err
		}

		o.Items = append(o.Items, i)
	}

	if err := rows.Err(); err != nil {
		return err
	}

	first, last := &o.Items[0], o.Items[len(o.Items)-1]

	added := Item{
		OrderID:   id,
		ProductID: quantity,
		Quantity:  1,
		Price:     100,
	}

	first.Quantity = quantity
	o.Note = " edited "
	o.Total = added.Price

	for _, i := range o.Items[:len(o.Items)-1] {
		o.Total += i.Quantity * i.Price
	}

	if err := checkOrder(o.CustomerID, o.Total, &o.Note); err != nil {
		return err
	}

	saved, err := tx.ExecContext(
		ctx,
		"UPDATE orders SET updated_at = $1, total = $2, note = $3, version = version + 1 WHERE id = $4 AND version = $5",
		time.Now(),
		o.Total,
		o.Note,
		o.ID,
		o.Version,
	)
	if err != nil {
		return err
	}

	if n, err := saved.RowsAffected(); err != nil || n != 1 {
		return errStale
	}

	if _, err := tx.ExecContext(
		ctx,
		"UPDATE items SET quantity = $1 WHERE id = $2",
		first.Quantity,
		first.ID,
	); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM items WHERE id = $1", last.ID); err != nil {
		return err
	}

	if err := tx.QueryRowContext(
		ctx,
		"INSERT INTO items (order_id, product_id, quantity, price) VALUES ($1, $2, $3, $4) RETURNING id",
		added.OrderID,
		added.ProductID,
		added.Quantity,
		added.Price,
	).Scan(&added.ID); err != nil {
		return err
	}

	return tx.Commit()
}

// bestSQL is the report, for the libraries that take it as SQL too.
const bestSQL = `SELECT p.name, sum(i.quantity) AS units, sum(i.quantity * i.price) AS revenue
	FROM items i JOIN orders o ON o.id = i.order_id JOIN products p ON p.id = i.product_id
	WHERE o.deleted_at IS NULL AND o.status = 'sent'
	GROUP BY p.id, p.name ORDER BY revenue DESC, p.name LIMIT 10`

func (s *sqlShop) best(ctx context.Context) ([]Best, error) {
	rows, err := s.db.QueryContext(ctx, bestSQL)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	out := make([]Best, 0, 10)

	for rows.Next() {
		var b Best
		if err := rows.Scan(&b.Name, &b.Units, &b.Revenue); err != nil {
			return nil, err
		}

		out = append(out, b)
	}

	return out, rows.Err()
}

func (s *sqlShop) list(ctx context.Context, f filter) ([]Line, error) {
	var (
		query strings.Builder
		args  []any
	)

	query.WriteString(`SELECT o.id, c.name, o.total, o.placed_at
		FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.deleted_at IS NULL`)

	and := func(condition string, arg any) {
		args = append(args, arg)
		query.WriteString(" AND " + condition + " $" + strconv.Itoa(len(args)))
	}

	if f.status != "" {
		and("o.status =", f.status)
	}

	if f.least > 0 {
		and("o.total >=", f.least)
	}

	if f.customer != "" {
		and("c.name LIKE", "%"+f.customer+"%")
	}

	query.WriteString(" ORDER BY o.placed_at DESC, o.id DESC LIMIT 20")

	rows, err := s.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	out := make([]Line, 0, pageSize)

	for rows.Next() {
		var l Line
		if err := rows.Scan(&l.ID, &l.Customer, &l.Total, &l.PlacedAt); err != nil {
			return nil, err
		}

		out = append(out, l)
	}

	return out, rows.Err()
}

func (s *sqlShop) upsert(ctx context.Context, products []*Product) error {
	var (
		skus       = make([]string, len(products))
		names      = make([]string, len(products))
		prices     = make([]int64, len(products))
		stocks     = make([]int64, len(products))
		attributes = make([]string, len(products))
	)

	for i, p := range products {
		text, err := json.Marshal(p.Attributes)
		if err != nil {
			return err
		}

		skus[i], names[i], prices[i], stocks[i], attributes[i] = p.SKU, p.Name, p.Price, p.Stock, string(
			text,
		)
	}

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO products (sku, name, price, stock, attributes)
		SELECT sku, name, price, stock, attributes::jsonb
		FROM unnest($1::text[], $2::text[], $3::bigint[], $4::bigint[], $5::text[]) AS v (sku, name, price, stock, attributes)
		ON CONFLICT (sku) DO UPDATE SET price = excluded.price`,
		skus,
		names,
		prices,
		stocks,
		attributes,
	)

	return err
}

func (s *sqlShop) reprice(ctx context.Context, price func(id int64) int64) error {
	rows, err := s.db.QueryContext(
		ctx,
		"SELECT "+productColumns+" FROM products WHERE id <= $1",
		batch,
	)
	if err != nil {
		return err
	}

	defer rows.Close()

	ids, prices := make([]int64, 0, batch), make([]int64, 0, batch)

	for rows.Next() {
		var (
			p          Product
			attributes []byte
		)

		if err := rows.Scan(&p.ID, &p.SKU, &p.Name, &p.Price, &p.Stock, &attributes); err != nil {
			return err
		}

		if err := json.Unmarshal(attributes, &p.Attributes); err != nil {
			return err
		}

		ids, prices = append(ids, p.ID), append(prices, price(p.ID))
	}

	if err := rows.Err(); err != nil {
		return err
	}

	_, err = s.db.ExecContext(
		ctx,
		`UPDATE products p SET price = v.price
		FROM unnest($1::bigint[], $2::bigint[]) AS v (id, price) WHERE p.id = v.id`,
		ids,
		prices,
	)

	return err
}
