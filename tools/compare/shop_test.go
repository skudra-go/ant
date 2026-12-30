package compare

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uptrace/bun"

	"github.com/skudra-go/ant"
)

// The benchmarks in this file do what a request of a shop does, rather than one
// statement: relations within relations, soft deletes, a JSON column, hooks, an
// optimistic lock, and transactions of several statements. Each library does it
// the way its documentation shows. "sql" is the same by hand, with the SQL that
// sqlc would be given, and as few statements as that allows.

// Customer buys things. Rows of every library but ent are read into these types.
type Customer struct {
	ID        int64     `gorm:"primaryKey" bun:",pk,autoincrement"`
	CreatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp"`
	Name      string
	Email     string
	Tier      string

	bun.BaseModel `bun:"table:customers" gorm:"-" ant:"-"`
}

// Attributes are kept as jsonb.
type Attributes struct {
	Color string   `json:"color"`
	Sizes []string `json:"sizes"`
}

// Product has a stock that checkout takes from.
type Product struct {
	ID         int64 `gorm:"primaryKey" bun:",pk,autoincrement"`
	SKU        string
	Name       string
	Price      int64
	Stock      int64
	Attributes Attributes `gorm:"serializer:json" bun:"type:jsonb"`

	bun.BaseModel `bun:"table:products" gorm:"-" ant:"-"`
}

// Order is soft-deleted, and has a version that an edit checks. ant and the SQL by
// hand use this type. GORM and Bun set that up with types of their own.
type Order struct {
	ID         int64 `gorm:"primaryKey"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
	DeletedAt  ant.DeletedAt
	CustomerID int64
	Customer   *Customer
	Status     string
	PlacedAt   time.Time
	Total      int64
	Note       string
	Version    int `ant:"version"`
	Items      []Item
}

// Item is one line of an order.
type Item struct {
	ID        int64 `gorm:"primaryKey" bun:",pk,autoincrement"`
	OrderID   int64
	ProductID int64
	Product   *Product `bun:"rel:belongs-to,join:product_id=id"`
	Quantity  int64
	Price     int64

	bun.BaseModel `bun:"table:items" gorm:"-" ant:"-"`
}

// Best is a row of the report.
type Best struct {
	Name    string
	Units   int64
	Revenue int64
}

const shopDDL = `
	CREATE TABLE ant_compare.customers (id BIGSERIAL PRIMARY KEY, created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		name TEXT NOT NULL, email TEXT NOT NULL, tier TEXT NOT NULL);
	CREATE TABLE ant_compare.products (id BIGSERIAL PRIMARY KEY, sku TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
		price BIGINT NOT NULL, stock BIGINT NOT NULL, attributes JSONB NOT NULL);
	CREATE TABLE ant_compare.orders (id BIGSERIAL PRIMARY KEY, created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), deleted_at TIMESTAMPTZ,
		customer_id BIGINT NOT NULL REFERENCES ant_compare.customers (id), status TEXT NOT NULL, placed_at TIMESTAMPTZ NOT NULL,
		total BIGINT NOT NULL, note TEXT NOT NULL, version BIGINT NOT NULL);
	CREATE TABLE ant_compare.items (id BIGSERIAL PRIMARY KEY, order_id BIGINT NOT NULL REFERENCES ant_compare.orders (id),
		product_id BIGINT NOT NULL REFERENCES ant_compare.products (id), quantity BIGINT NOT NULL, price BIGINT NOT NULL);
	CREATE INDEX ON ant_compare.orders (status, placed_at DESC, id DESC);
	CREATE INDEX ON ant_compare.orders (customer_id);
	CREATE INDEX ON ant_compare.items (order_id);
	INSERT INTO ant_compare.customers (name, email, tier)
	SELECT 'customer ' || n, 'c' || n || '@example.com', (ARRAY['gold', 'silver', 'bronze'])[n % 3 + 1] FROM generate_series(1, 300) n;
	INSERT INTO ant_compare.products (sku, name, price, stock, attributes)
	SELECT 'sku-' || n, 'product ' || n, 100 + n, 1000000000, '{"color": "red", "sizes": ["s", "m", "l"]}' FROM generate_series(1, 200) n;
	INSERT INTO ant_compare.orders (deleted_at, customer_id, status, placed_at, total, note, version)
	SELECT CASE WHEN n % 10 = 0 THEN now() END, n % 300 + 1, (ARRAY['paid', 'sent', 'new', 'paid'])[n % 4 + 1],
		'2026-01-01'::timestamptz + n * interval '1 minute', 1000, 'as usual', 1 FROM generate_series(1, 2000) n;
	INSERT INTO ant_compare.items (order_id, product_id, quantity, price)
	SELECT o, (o * 7 + i) % 200 + 1, i, 100 FROM generate_series(1, 2000) o, generate_series(1, 5) i`

// pageOf describes a page of orders and their items, so that the libraries' pages can be compared.
type pageOf struct {
	rows  []string
	total int64
}

func (p *pageOf) add(id int64, customer, note string) {
	p.rows = append(p.rows, fmt.Sprint(id, " ", customer, " ", note))
}

// shop is the work, as one library does it. The results say what was read, and are
// built only if asked for, so that a benchmark measures the library.
type shop interface {
	// page reads the page of paid orders by gold customers, the newest first, 20
	// a page, with the customer, the items and their products, and the number of
	// such orders.
	page(ctx context.Context, number int, describe bool) (orders int, out pageOf, err error)
	// checkout places an order for one of each product, in a transaction: it
	// reads the customer and the products, takes the products from the stock, and
	// inserts the order and its items. A hook checks the order.
	checkout(ctx context.Context, customer int64, products []int64) (order int64, err error)
	// edit loads an order with its items, changes the first item, drops the last,
	// adds one, and saves the order with its new total, if its version is still
	// the one it read. A hook checks the order.
	edit(ctx context.Context, order int64, quantity int64) error
	// list reads the 20 newest orders that f lets through, with the name of the
	// customer, for a table on a screen.
	list(ctx context.Context, f filter) ([]Line, error)
	// upsert writes products by their SKU, with a new price: a stored one gets the
	// price, and a new one is inserted.
	upsert(ctx context.Context, products []*Product) error
	// reprice loads the products with a key up to batch and gives each a price of
	// its own.
	reprice(ctx context.Context, price func(id int64) int64) error
	// best reports the ten products that paid orders brought the most money.
	best(ctx context.Context) ([]Best, error)
}

// filter is what a visitor of the list picked. Only what is set is a condition.
type filter struct {
	status   string
	least    int64  // of the total
	customer string // a part of the name
}

var filters = []filter{
	{status: "paid"},
	{status: "sent", least: 500},
	{customer: "mer 1"},
	{status: "paid", least: 500, customer: "mer 2"},
}

// picked returns the filter of a turn, with a least total that it shares with few
// others, as each visitor picks something else.
func picked(turn int) filter {
	f := filters[turn%len(filters)]
	f.least = int64(turn%997) + 1

	return f
}

// Line is a row of the list.
type Line struct {
	ID       int64
	Customer string
	Total    int64
	PlacedAt time.Time
}

const pageSize = 20

var (
	errEmptyOrder = errors.New("an order needs a customer and a total")
	errOutOfStock = errors.New("out of stock")
	errStale      = errors.New("someone else changed the order")
)

// checkOrder is what each library's hook does.
func checkOrder(customer, total int64, note *string) error {
	if customer == 0 || total <= 0 {
		return errEmptyOrder
	}

	*note = strings.TrimSpace(*note)

	return nil
}

// shopOf returns the shop as a library does it, by the name of its benchmark.
func shopOf(tb testing.TB, l *libraries, name string) shop {
	tb.Helper()

	switch name {
	case "sql":
		return &sqlShop{l.plain}
	case "gorm":
		return &gormShop{l.gorm}
	case "bun":
		return newBunShop(l.bun)
	case "ent":
		return newEntShop(l.ent)
	case "ant":
		return &antShop{l.shop}
	case "ant-notrack":
		return &antPlainShop{antShop{l.shop}}
	}

	tb.Fatalf("no shop is called %q", name)

	return nil
}

var shopNames = []string{"sql", "gorm", "bun", "ent", "ant-notrack", "ant"}

// TestShopsAgree checks that every library reads and writes the same.
func TestShopsAgree(t *testing.T) {
	l, names := setup(t), shopNames
	db, ctx := l.plain, context.Background()

	// state describes an order and the stock of the products it can have.
	state := func(t *testing.T, order int64) string {
		t.Helper()

		var out string

		err := db.QueryRowContext(
			ctx,
			`
			SELECT concat_ws(' ', o.customer_id, o.status, o.total, o.note, o.version, o.deleted_at IS NULL,
				(SELECT string_agg(concat_ws(':', i.product_id, i.quantity, i.price), ',' ORDER BY i.id) FROM items i WHERE i.order_id = o.id))
			FROM orders o WHERE o.id = $1`,
			order,
		).Scan(&out)
		if err != nil {
			t.Fatal(err)
		}

		return out
	}

	products := func(t *testing.T) string {
		t.Helper()

		var out string

		if err := db.QueryRowContext(ctx, `
			SELECT count(*) || ' ' || string_agg(concat_ws(':', sku, name, price, stock, attributes), ',' ORDER BY sku)
			FROM products`).Scan(&out); err != nil {
			t.Fatal(err)
		}

		return out
	}

	stock := func(t *testing.T) (sum int64) {
		t.Helper()

		if err := db.QueryRowContext(ctx, "SELECT sum(stock) FROM products").
			Scan(&sum); err != nil {
			t.Fatal(err)
		}

		return sum
	}

	var (
		pages          []pageOf
		bests          [][]Best
		placed, edited []string
		lists, priced  [][]string
	)

	for _, name := range names {
		s := shopOf(t, l, name)

		_, page, err := s.page(ctx, 2, true)
		if err != nil {
			t.Fatal(name, err)
		}

		best, err := s.best(ctx)
		if err != nil {
			t.Fatal(name, err)
		}

		before := stock(t)

		order, err := s.checkout(ctx, 7, []int64{3, 1, 9, 4, 5})
		if err != nil {
			t.Fatal(name, err)
		}

		if took := before - stock(t); took != 5 {
			t.Errorf("%s: took %d from the stock, want 5", name, took)
		}

		// Order 3 is as it was for each of them.
		const target = 3

		if _, err := db.ExecContext(ctx, `
			UPDATE orders SET total = 1000, note = 'as usual', version = 1 WHERE id = 3;
			DELETE FROM items WHERE order_id = 3;
			INSERT INTO items (order_id, product_id, quantity, price) SELECT 3, 21 + i, i, 100 FROM generate_series(1, 5) i`,
		); err != nil {
			t.Fatal(err)
		}

		if err := s.edit(ctx, target, 8); err != nil {
			t.Fatal(name, err)
		}

		var list []string

		for _, f := range append(slices.Clone(filters), picked(2), picked(990)) {
			lines, err := s.list(ctx, f)
			if err != nil {
				t.Fatal(name, err)
			}

			for _, l := range lines {
				list = append(list, fmt.Sprint(l.ID, l.Customer, l.Total, l.PlacedAt.UTC()))
			}
		}

		if err := s.reprice(ctx, func(id int64) int64 { return id * 3 }); err != nil {
			t.Fatal(name, err)
		}

		prices := []string{products(t)}

		if err := s.upsert(ctx, stocked(7)); err != nil {
			t.Fatal(name, err)
		}

		prices = append(prices, products(t))

		if _, err := db.ExecContext(
			ctx,
			"DELETE FROM products WHERE sku LIKE 'new-%'; UPDATE products SET price = 100 + id, stock = 1000000000",
		); err != nil {
			t.Fatal(err)
		}

		lists, priced = append(lists, list), append(priced, prices)
		pages, bests = append(pages, page), append(bests, best)
		placed = append(placed, state(t, order))
		edited = append(edited, state(t, target))

		if _, err := db.ExecContext(
			ctx,
			"DELETE FROM items WHERE order_id = $1",
			order,
		); err != nil {
			t.Fatal(err)
		}
	}

	if len(lists[0]) != (len(filters)+2)*pageSize || len(priced[0]) != 2 ||
		priced[0][0] == priced[0][1] {
		t.Fatalf(
			"the list and the prices are not as expected: %d lines, %v",
			len(lists[0]),
			priced[0],
		)
	}

	if len(pages[0].rows) != pageSize*6 || pages[0].total < 100 || len(bests[0]) != 10 {
		t.Fatalf("the shop is not as expected: %+v %v", pages[0], bests[0])
	}

	for i, name := range names {
		if !slices.Equal(pages[i].rows, pages[0].rows) || pages[i].total != pages[0].total {
			t.Errorf("%s read another page:\n%v\nwant\n%v", name, pages[i], pages[0])
		}

		if placed[i] != placed[0] {
			t.Errorf("%s placed %s, want %s", name, placed[i], placed[0])
		}

		if edited[i] != edited[0] {
			t.Errorf("%s left %s, want %s", name, edited[i], edited[0])
		}

		if !slices.Equal(lists[i], lists[0]) {
			t.Errorf("%s listed\n%v\nwant\n%v", name, lists[i], lists[0])
		}

		if !slices.Equal(priced[i], priced[0]) {
			t.Errorf("%s left the products\n%v\nwant\n%v", name, priced[i], priced[0])
		}

		if !slices.Equal(bests[i], bests[0]) {
			t.Errorf("%s reported %v, want %v", name, bests[i], bests[0])
		}
	}
}

// eachShop is work that every library does in the shop. f gets the number of the
// call, which counts on from the warm-up. Only without skip is there a version of
// ant with SaveChanges.
func eachShop(f func(b *testing.B, s shop, turn int), skip ...string) work {
	w := work{}

	for _, name := range shopNames {
		if slices.Contains(skip, name) {
			continue
		}

		var (
			of   *libraries
			s    shop
			turn atomic.Int64
		)

		w[name] = func(b *testing.B, l *libraries) {
			// The first call of a run is in its warm-up, on one goroutine.
			if of != l {
				of, s = l, shopOf(b, l, name)
			}

			f(b, s, int(turn.Add(1)))
		}
	}

	return w
}

func readPage(b *testing.B, s shop, turn int) {
	n, _, err := s.page(context.Background(), turn%3+1, false)
	check(b, n, pageSize, err)
}

// BenchmarkOrderPage reads a page of orders with all that belongs to them.
func BenchmarkOrderPage(b *testing.B) { compare(b, eachShop(readPage)) }

// BenchmarkOrderPageBusy is BenchmarkOrderPage with 16 requests at once, on 8
// connections.
func BenchmarkOrderPageBusy(b *testing.B) { compareBusy(b, eachShop(readPage)) }

// BenchmarkOrderList reads three columns of two tables, with one of four filters.
func BenchmarkOrderList(b *testing.B) {
	compare(b, eachList(func(turn int) filter { return filters[turn%len(filters)] }))
}

// BenchmarkOrderListVaried is BenchmarkOrderList with other values each time, as
// BenchmarkFindVaried is to BenchmarkFindOne.
func BenchmarkOrderListVaried(b *testing.B) { compare(b, eachList(picked)) }

func eachList(of func(turn int) filter) work {
	// Nothing is tracked in a list of columns, so ant has one way.
	return eachShop(
		func(b *testing.B, s shop, turn int) {
			lines, err := s.list(context.Background(), of(turn))
			check(b, len(lines), pageSize, err)
		},
		"ant",
	)
}

// BenchmarkCheckout places an order of five items.
func BenchmarkCheckout(b *testing.B) {
	compare(b, eachShop(func(b *testing.B, s shop, turn int) {
		from := int64(turn % 190)

		_, err := s.checkout(
			context.Background(),
			int64(turn%300)+1,
			[]int64{from + 1, from + 2, from + 3, from + 4, from + 5},
		)
		if err != nil {
			b.Fatal(err)
		}
	}))
}

// edited returns the order that a turn of BenchmarkEditOrder edits, one that is not
// soft-deleted, and the quantity it gets, which is not the one it has.
func edited(turn int) (order, quantity int64) {
	order = int64(turn%1990) + 1
	if order%10 == 0 {
		order++
	}

	return order, int64(turn%191) + 2
}

// BenchmarkEditOrder changes an order and its items.
func BenchmarkEditOrder(b *testing.B) {
	compare(b, eachShop(func(b *testing.B, s shop, turn int) {
		order, quantity := edited(turn)

		if err := s.edit(context.Background(), order, quantity); err != nil {
			b.Fatal(err)
		}
	}))
}

// BenchmarkReprice loads 100 products and gives each another price.
func BenchmarkReprice(b *testing.B) {
	compare(b, eachShop(func(b *testing.B, s shop, turn int) {
		if err := s.reprice(
			context.Background(),
			func(id int64) int64 { return id + int64(turn%1000) + 1 },
		); err != nil {
			b.Fatal(err)
		}
	}))
}

// stocked returns 100 products of a supplier, half of which the shop has.
func stocked(price int64) []*Product {
	out := make([]*Product, batch)

	for i := range out {
		sku := fmt.Sprint("sku-", i+1)

		if i >= batch/2 {
			sku = fmt.Sprint("new-", i+1)
		}

		out[i] = &Product{
			SKU:        sku,
			Name:       "from the supplier",
			Price:      price + int64(i),
			Stock:      1,
			Attributes: Attributes{Color: "red", Sizes: []string{"s", "m", "l"}},
		}
	}

	return out
}

// BenchmarkUpsertMany writes 100 products by their SKU.
func BenchmarkUpsertMany(b *testing.B) {
	// An upsert loads nothing, so ant has one way.
	compare(b, eachShop(
		func(b *testing.B, s shop, turn int) {
			if err := s.upsert(context.Background(), stocked(int64(turn%1000)+1)); err != nil {
				b.Fatal(err)
			}
		},
		"ant",
	))
}

// BenchmarkBestSellers joins three tables and adds them up. The database does
// nearly all of the work.
func BenchmarkBestSellers(b *testing.B) {
	compare(b, eachShop(
		func(b *testing.B, s shop, _ int) {
			best, err := s.best(context.Background())
			check(b, len(best), 10, err)
		},
		"ant",
	))
}
