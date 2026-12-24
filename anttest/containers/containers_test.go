package containers_test

import (
	"context"
	"embed"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/anttest"
	"github.com/skudra-go/ant/anttest/containers"
	"github.com/skudra-go/ant/migrate"
)

// Customer and ShopDB are the application's model and context.
type Customer struct {
	ID   int64
	Name string
}

type ShopDB struct {
	ant.Context
	Customers ant.Table[Customer]
}

// Files holds the SQL migrations, a folder per database.
//
//go:embed testdata/migrations
var Files embed.FS

// A Go migration, which Migrate runs because it names ShopDB.
func init() {
	migrate.Register[ShopDB](
		"0002_first_customer",
		func(ctx context.Context, tx *ShopDB) error {
			return tx.Customers.Insert(ctx, &Customer{Name: "Ada"})
		},
	)
}

// TestMain starts PostgreSQL once for the package and migrates it. As ant's own
// database tests do, those here skip unless ANT_TEST_DATABASES names it.
func TestMain(m *testing.M) {
	flag.Parse()

	if !slices.Contains(strings.Split(os.Getenv("ANT_TEST_DATABASES"), ","), "postgres") {
		if err := flag.Set("test.short", "true"); err != nil {
			panic(err)
		}
	}

	os.Exit(containers.Run(
		m,
		containers.Postgres("17"),
		containers.Migrate[ShopDB](
			Files,
			migrate.Config{
				Dir:        "testdata/migrations",
				PerDialect: true,
			},
		),
	))
}

// A test opens the migrated database, and Isolate rolls back what it writes.
func TestOpen(t *testing.T) {
	ctx := t.Context()
	shared := containers.Open[ShopDB](t)

	t.Run("a test writes in a transaction of its own", func(t *testing.T) {
		db := anttest.Isolate(t, shared)

		if err := db.Customers.Insert(ctx, &Customer{Name: "Grace"}); err != nil {
			t.Fatal(err)
		}

		count(t, db, 2)
	})

	// The row from the Go migration stays, and the test's row is gone, also on
	// the second round of go test -count=2, which reuses the container.
	count(t, shared, 1)
}

// DSN and Dialect serve a test that connects in its own way.
func TestDSN(t *testing.T) {
	db, err := ant.Open[ShopDB](t.Context(), containers.Dialect(t), containers.DSN(t))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { db.Close() })

	if name := containers.Dialect(t).Name(); name != "postgres" {
		t.Fatalf("dialect %s, want postgres", name)
	}

	count(t, db, 1)
}

func count(t *testing.T, db *ShopDB, want int64) {
	t.Helper()

	got, err := db.Customers.Count(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if got != want {
		t.Fatalf("%d customers, want %d", got, want)
	}
}
