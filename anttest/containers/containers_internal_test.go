package containers

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"flag"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
)

type customer struct {
	ID   int64
	Name string
}

type shopDB struct {
	ant.Context
	Customers ant.Table[customer]
}

func init() {
	migrate.Register[shopDB](
		"0002_first_customer",
		func(ctx context.Context, tx *shopDB) error {
			return tx.Customers.Insert(ctx, &customer{Name: "Ada"})
		},
	)
}

// runFunc runs a function in place of the tests.
type runFunc func() int

func (f runFunc) Run() int { return f() }

var migrations = Migrate[shopDB](
	os.DirFS("testdata/migrations"),
	migrate.Config{PerDialect: true},
)

// needs skips t unless ANT_TEST_DATABASES names the database, as ant's own
// database tests do.
func needs(t *testing.T, name string) {
	t.Helper()

	if !slices.Contains(strings.Split(os.Getenv("ANT_TEST_DATABASES"), ","), name) {
		t.Skipf("ANT_TEST_DATABASES does not name %s", name)
	}
}

// long turns -short off for a test that calls run itself. TestMain sets it when
// ANT_TEST_DATABASES does not name PostgreSQL.
func long(t *testing.T) {
	t.Helper()

	if !testing.Short() {
		return
	}

	if err := flag.Set("test.short", "false"); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := flag.Set("test.short", "true"); err != nil {
			t.Error(err)
		}
	})
}

// Each database starts, takes its migrations, serves the tests, and is gone once
// run returns.
func TestRunDatabases(t *testing.T) {
	long(t)

	for _, db := range []Database{
		Postgres(""),
		MySQL(""),
		MariaDB(""),
		SQLServer(""),
	} {
		t.Run(db.name, func(t *testing.T) {
			needs(t, db.name)
			t.Parallel()

			var (
				slot   atomic.Pointer[instance]
				stderr bytes.Buffer
				seen   *instance
			)

			code := run(
				runFunc(func() int {
					seen = slot.Load()

					tx, err := ant.Begin(t.Context(), open(t, seen))
					if err != nil {
						t.Fatal(err)
					}

					defer tx.Rollback()

					if err := tx.Customers.Insert(
						t.Context(),
						&customer{Name: "Grace"},
					); err != nil {
						t.Fatal(err)
					}

					if n, err := tx.Customers.Count(t.Context()); err != nil || n != 2 {
						t.Fatalf("%d rows, %v; want the migration's and the test's", n, err)
					}

					return 0
				}),
				db,
				[]Option{migrations},
				&slot,
				&stderr,
			)

			if code != 0 {
				t.Fatalf("run returned %d: %s", code, stderr.String())
			}

			if slot.Load() != nil {
				t.Fatal("run left its database published")
			}

			gone(t, seen)
		})
	}
}

func open(t *testing.T, in *instance) *shopDB {
	t.Helper()

	db, err := ant.Open[shopDB](t.Context(), in.dialect, in.dsn)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { db.Close() })

	return db
}

// gone fails t if the database of in still answers.
func gone(t *testing.T, in *instance) {
	t.Helper()

	db, err := sql.Open(in.dialect.DriverName(), in.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err == nil {
		t.Fatalf("the %s container still answers", in.dialect.Name())
	}
}

// A panic in TestMain's goroutine still removes the container.
func TestRunRemovesContainerOnPanic(t *testing.T) {
	needs(t, "postgres")

	var (
		slot atomic.Pointer[instance]
		seen *instance
	)

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic did not reach run's caller")
			}
		}()

		run(
			runFunc(func() int {
				seen = slot.Load()

				panic("a panic in TestMain")
			}),
			Postgres(""),
			nil,
			&slot,
			new(bytes.Buffer),
		)
	}()

	gone(t, seen)
}

// A migration that fails stops Run before the tests, and removes the container.
func TestRunRemovesContainerWhenMigrationFails(t *testing.T) {
	needs(t, "postgres")

	before := sessionContainers(t)

	var stderr bytes.Buffer

	broken := Migrate[shopDB](fstest.MapFS{
		"versions/0001_broken.up.sql": {Data: []byte("CREATE TABLE")},
	})

	code := run(
		runFunc(func() int {
			t.Fatal("the tests ran on a database that failed to migrate")

			return 0
		}),
		Postgres(""),
		[]Option{broken},
		new(atomic.Pointer[instance]),
		&stderr,
	)

	if code != 1 || !strings.Contains(stderr.String(), "migrate postgres") {
		t.Fatalf("run returned %d: %q", code, stderr.String())
	}

	if after := sessionContainers(t); !slices.Equal(after, before) {
		t.Fatalf("containers %v, before %v", after, before)
	}
}

// sessionContainers lists the running containers this process started. It runs
// before the parallel tests, so only TestMain's and the reaper are there.
func sessionContainers(t *testing.T) []string {
	t.Helper()

	docker, err := testcontainers.NewDockerClientWithOpts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer docker.Close()

	list, err := docker.ContainerList(
		t.Context(),
		client.ContainerListOptions{
			Filters: make(client.Filters).Add(
				"label",
				"org.testcontainers.sessionId="+testcontainers.SessionID(),
			),
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	var ids []string

	for _, c := range list.Items {
		ids = append(ids, c.ID)
	}

	slices.Sort(ids)

	return ids
}

// Run twice in one process is refused, and leaves the first one's database.
func TestRunTwice(t *testing.T) {
	var stderr bytes.Buffer

	code := run(
		runFunc(func() int { return 0 }),
		Postgres(""),
		nil,
		&active,
		&stderr,
	)

	if code != 1 || !strings.Contains(stderr.String(), "called twice") {
		t.Fatalf("run returned %d: %q", code, stderr.String())
	}

	if active.Load() == nil {
		t.Fatal("the second Run took TestMain's database away")
	}
}

// Without Docker, Run fails before any test, and says what to do, also when
// testcontainers panics on not finding it.
func TestRunWithoutDocker(t *testing.T) {
	long(t)

	health := dockerHealth

	t.Cleanup(func() { dockerHealth = health })

	for name, fails := range map[string]func(context.Context) error{
		"error": func(context.Context) error { return errors.New("socket not found") },
		"panic": func(context.Context) error { panic("socket not found") },
	} {
		t.Run(name, func(t *testing.T) {
			dockerHealth = fails

			var stderr bytes.Buffer

			code := run(
				runFunc(func() int {
					t.Fatal("the tests ran without a database")

					return 0
				}),
				Postgres(""),
				nil,
				new(atomic.Pointer[instance]),
				&stderr,
			)

			for _, want := range []string{"Docker is not reachable", "socket not found", "go test -short"} {
				if code != 1 || !strings.Contains(stderr.String(), want) {
					t.Fatalf("run returned %d: %q, want %q in it", code, stderr.String(), want)
				}
			}
		})
	}
}

// With -short, Run starts nothing, and the tests that need the database skip.
func TestRunShort(t *testing.T) {
	output, code := child(t, "-test.short", "-test.run=^TestOpen$")

	if code != 0 || !strings.Contains(output, "--- SKIP: TestOpen") ||
		!strings.Contains(output, "-short starts no database") {
		t.Fatalf("exit %d:\n%s", code, output)
	}
}

// child runs this test binary again with the flags given.
func child(t *testing.T, flags ...string) (string, int) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), os.Args[0], append(flags, "-test.v")...)
	output, err := cmd.CombinedOutput()

	var exit *exec.ExitError

	switch {
	case err == nil:
		return string(output), 0
	case errors.As(err, &exit):
		return string(output), exit.ExitCode()
	}

	t.Fatal(err)

	return "", 0
}
