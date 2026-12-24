// Package containers starts a database in Docker for a package's tests, applies
// its migrations, and hands the tests a connection, so the tests need nothing but
// Docker to run. It is a module of its own, so ant itself does not depend on
// testcontainers-go.
//
// Run starts one database for the whole package from TestMain, and Open connects
// a test to it. anttest.Isolate then gives each test a transaction that rolls back:
//
//	func TestMain(m *testing.M) {
//		os.Exit(containers.Run(m, containers.Postgres("17"), containers.Migrate[AppDB](migrations.Files)))
//	}
//
//	func TestSignup(t *testing.T) {
//		db := anttest.Isolate(t, containers.Open[AppDB](t))
//		...
//	}
//
// The container is started once per test binary, so go test -count=5 runs every
// round against the same database, and go test ./... runs one container per
// package. It is removed when Run returns, also when the tests fail or TestMain
// panics. A test that panics, a -timeout, or an interrupt ends the process before
// Run returns: then testcontainers' reaper (Ryuk) removes the container once the
// process is gone, unless TESTCONTAINERS_RYUK_DISABLED turns it off.
//
// Without Docker, Run fails and names the cause. go test -short starts no
// container, and every test that asks for the database skips, so a CI job without
// Docker can still run the rest.
package containers

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync/atomic"
	"testing"

	_ "github.com/go-sql-driver/mysql"  // driver "mysql"
	_ "github.com/jackc/pgx/v5/stdlib"  // driver "pgx"
	_ "github.com/microsoft/go-mssqldb" // driver "sqlserver"
	"github.com/testcontainers/testcontainers-go"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/migrate"
)

// Option adjusts what Run does once the database is up.
type Option func(*settings)

type settings struct {
	migrations []func(ctx context.Context, d dialect.Dialect, dsn string) error
}

// Migrate applies the migrations in fsys with migrate.Up once the database is up,
// before any test runs. DB is the application's context type: it opens the
// connection, and the Go migrations registered for it with migrate.Register run in
// order with the SQL files. config adjusts the rest as it does for migrate.Up, such
// as PerDialect for a project with a folder per database; its FS is replaced by
// fsys. Each Migrate runs in the order given.
func Migrate[DB any](fsys fs.FS, config ...migrate.Config) Option {
	var c migrate.Config

	if len(config) > 0 {
		c = config[0]
	}

	c.FS = fsys

	return func(s *settings) {
		s.migrations = append(
			s.migrations,
			func(ctx context.Context, d dialect.Dialect, dsn string) error {
				db, err := ant.Open[DB](ctx, d, dsn, c.Options...)
				if err != nil {
					return err
				}

				err = migrate.Up(ctx, db, c)

				return errors.Join(err, any(db).(interface{ Close() error }).Close())
			},
		)
	}
}

// runner is what Run needs of *testing.M, so tests can give it another.
type runner interface {
	Run() int
}

// instance is the database the package's tests use.
type instance struct {
	dialect dialect.Dialect
	dsn     string
	// skip, when set, is why tests that need the database skip.
	skip string
}

// active is the instance Run published, read by Open, DSN and Dialect.
var active atomic.Pointer[instance]

// Run starts db, applies the migrations options give, runs the tests and removes
// the container. It returns the exit code for os.Exit: that of m.Run, or 1 when
// the database could not be started or migrated, or removed afterwards. Call it
// once, from TestMain.
//
// With -short it starts nothing and runs the tests, and those that call Open, DSN
// or Dialect skip.
func Run(m *testing.M, db Database, options ...Option) int {
	return run(m, db, options, &active, os.Stderr)
}

func run(
	m runner,
	db Database,
	options []Option,
	slot *atomic.Pointer[instance],
	stderr io.Writer,
) (code int) {
	if !slot.CompareAndSwap(nil, &instance{skip: "containers: the database is starting"}) {
		fmt.Fprintln(stderr, "containers: Run was called twice; call it once, from TestMain")

		return 1
	}

	defer slot.Store(nil)

	// testing.Short reads the flags, which m.Run would parse only later.
	if !flag.Parsed() {
		flag.Parse()
	}

	if testing.Short() {
		slot.Store(&instance{skip: "containers: -short starts no database"})

		return m.Run()
	}

	var s settings

	for _, option := range options {
		option(&s)
	}

	ctx := context.Background()

	started, err := start(ctx, db, s)
	if err != nil {
		fmt.Fprintf(stderr, "containers: %v\n", err)

		return 1
	}

	// Deferred, so a panic in TestMain's goroutine removes the container too.
	defer func() {
		if err := started.stop(context.WithoutCancel(ctx)); err != nil {
			fmt.Fprintf(stderr, "containers: remove the %s container: %v\n", db.name, err)

			if code == 0 {
				code = 1
			}
		}
	}()

	slot.Store(&instance{dialect: db.dialect, dsn: started.dsn})

	return m.Run()
}

// start checks Docker, starts db, and migrates it. On an error it leaves no
// container behind.
func start(ctx context.Context, db Database, s settings) (_ *started, err error) {
	if db.start == nil {
		return nil, errors.New("no database: give Run one such as containers.Postgres(\"17\")")
	}

	// testcontainers panics on some failures to find Docker.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("start %s: %v", db.name, r)
		}
	}()

	if err := dockerReachable(ctx); err != nil {
		return nil, err
	}

	up, err := db.start(ctx, db.image)
	if err != nil {
		if up != nil {
			err = errors.Join(err, up.stop(context.WithoutCancel(ctx)))
		}

		return nil, fmt.Errorf("start %s: %w", db.name, err)
	}

	for _, apply := range s.migrations {
		if err := apply(ctx, db.dialect, up.dsn); err != nil {
			return nil, errors.Join(
				fmt.Errorf("migrate %s: %w", db.name, err),
				up.stop(context.WithoutCancel(ctx)),
			)
		}
	}

	return up, nil
}

// dockerReachable reports, as an error that says what to do, a Docker that is
// not running or cannot be found.
func dockerReachable(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}

		if err != nil {
			err = fmt.Errorf(
				"Docker is not reachable: %w; start Docker, or run go test -short to skip the tests that need a database",
				err,
			)
		}
	}()

	return dockerHealth(ctx)
}

// dockerHealth asks Docker for its state. Tests replace it, as a Docker that
// is not there cannot be arranged in a process that also uses one.
var dockerHealth = func(ctx context.Context) error {
	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		return err
	}

	return provider.Health(ctx)
}

// Open connects to the package's database and closes the connection when t ends.
// DB is the application's context type, a struct that embeds ant.Context, and
// options are those the application gives ant.Open. Each call opens a pool of its
// own, so a test that wants a transaction it rolls back passes the result to
// anttest.Isolate.
//
// It skips t under -short, and fails it if Run was not called from TestMain.
func Open[DB any](t testing.TB, options ...ant.Option) *DB {
	t.Helper()

	in := current(t)

	db, err := ant.Open[DB](t.Context(), in.dialect, in.dsn, options...)
	if err != nil {
		t.Fatalf("containers: open: %v", err)
	}

	t.Cleanup(func() {
		if err := any(db).(interface{ Close() error }).Close(); err != nil {
			t.Errorf("containers: close: %v", err)
		}
	})

	return db
}

// DSN returns the data source name of the package's database, for a test that
// connects in its own way. It skips and fails t as Open does.
func DSN(t testing.TB) string {
	t.Helper()

	return current(t).dsn
}

// Dialect returns the dialect of the package's database. It skips and fails t as
// Open does.
func Dialect(t testing.TB) dialect.Dialect {
	t.Helper()

	return current(t).dialect
}

func current(t testing.TB) *instance {
	t.Helper()

	in := active.Load()

	switch {
	case in == nil:
		t.Fatal("containers: no database; call containers.Run from TestMain")
	case in.skip != "":
		t.Skip(in.skip)
	}

	return in
}
