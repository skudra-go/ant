package compare

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	SELECT o, (o * 7 + i) % 200 + 1, i, 100 FROM generate_series(1, 2000) o, generate_series(1, 5) i;
	ANALYZE ant_compare.customers; ANALYZE ant_compare.products; ANALYZE ant_compare.orders; ANALYZE ant_compare.items`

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
	// best reports the ten products that paid orders brought the most money.
	best(ctx context.Context) ([]Best, error)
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

func shops(tb testing.TB) (names []string, all map[string]shop, db *sql.DB) {
	l := setup(tb)

	if _, err := l.plain.ExecContext(context.Background(), shopDDL); err != nil {
		tb.Fatal(err)
	}

	antShop, untracked := newAntShops(tb, l)
	all = map[string]shop{
		"sql":         &sqlShop{l.plain},
		"ant":         antShop,
		"ant-notrack": untracked,
		"gorm":        &gormShop{l.gorm},
		"bun":         newBunShop(l.bun),
		"ent":         newEntShop(l.ent),
	}

	return []string{"sql", "ant", "ant-notrack", "gorm", "bun", "ent"}, all, l.plain
}

// TestShopsAgree checks that every library reads and writes the same.
func TestShopsAgree(t *testing.T) {
	names, all, db := shops(t)
	ctx := context.Background()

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
	)

	for _, name := range names {
		s := all[name]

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

		if !slices.Equal(bests[i], bests[0]) {
			t.Errorf("%s reported %v, want %v", name, bests[i], bests[0])
		}
	}
}

// eachShop runs f with every library. Only reads have a version of ant's with
// NoTracking.
func eachShop(b *testing.B, reads bool, f func(b *testing.B, s shop, i int)) {
	names, all, _ := shops(b)

	for _, name := range names {
		if name == "ant-notrack" && !reads {
			continue
		}

		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			i := 0

			for b.Loop() {
				f(b, all[name], i)
				i++
			}
		})
	}
}

// BenchmarkOrderPage reads a page of orders with all that belongs to them.
func BenchmarkOrderPage(b *testing.B) {
	eachShop(b, true, func(b *testing.B, s shop, i int) {
		n, _, err := s.page(context.Background(), i%3+1, false)
		check(b, n, pageSize, err)
	})
}

// BenchmarkCheckout places an order of five items.
func BenchmarkCheckout(b *testing.B) {
	eachShop(b, false, func(b *testing.B, s shop, i int) {
		from := int64(i % 190)

		_, err := s.checkout(
			context.Background(),
			int64(i%300)+1,
			[]int64{from + 1, from + 2, from + 3, from + 4, from + 5},
		)
		if err != nil {
			b.Fatal(err)
		}
	})
}

// BenchmarkEditOrder changes an order and its items.
func BenchmarkEditOrder(b *testing.B) {
	eachShop(b, false, func(b *testing.B, s shop, i int) {
		// The orders that are not soft-deleted.
		order := int64(i%1990) + 1
		if order%10 == 0 {
			order++
		}

		if err := s.edit(context.Background(), order, int64(i%7)+2); err != nil {
			b.Fatal(err)
		}
	})
}

// BenchmarkBestSellers joins three tables and adds them up. The database does
// nearly all of the work.
func BenchmarkBestSellers(b *testing.B) {
	eachShop(b, false, func(b *testing.B, s shop, _ int) {
		best, err := s.best(context.Background())
		check(b, len(best), 10, err)
	})
}
