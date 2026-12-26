// Package testdb runs ant's integration tests against every database listed in
// ANT_TEST_DATABASES.
package testdb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql" // driver "mysql"
	_ "github.com/jackc/pgx/v5/stdlib"           // driver "pgx"
	_ "github.com/microsoft/go-mssqldb"          // driver "sqlserver"
	_ "modernc.org/sqlite"                       // driver "sqlite"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	_ "github.com/skudra-go/ant/dialect/postgres/pgxext" // PostgreSQL's queries through pgx
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/internal/exec"
)

// PostgreSQL's queries run on pgx itself, or, with this set, on database/sql, as
// they do for a program that does not import pgxext. CI runs both.
func init() {
	exec.ReadersOff = os.Getenv("ANT_TEST_DATABASE_SQL") != ""
}

const connectTimeout = 10 * time.Second

// Target is one database in the matrix.
type Target struct {
	Name    string
	Dialect dialect.Dialect
	DSN     string
	DB      *sql.DB // set by Connect
}

type spec struct {
	dialect    dialect.Dialect
	env        string
	defaultDSN string
}

// The default DSNs match docker-compose.yml. MySQL and MariaDB connect as root,
// since each test creates a database of its own.
var specs = map[string]spec{
	"postgres": {
		postgres.Dialect,
		"ANT_PG_DSN",
		"postgres://ant:ant@127.0.0.1:15432/ant_test?sslmode=disable",
	},
	"mysql": {
		mysql.Dialect,
		"ANT_MYSQL_DSN",
		"root:ant@tcp(127.0.0.1:13306)/ant_test?parseTime=true",
	},
	"mariadb": {
		mysql.MariaDB,
		"ANT_MARIADB_DSN",
		"root:ant@tcp(127.0.0.1:13307)/ant_test?parseTime=true",
	},
	"sqlite": {sqlite.Dialect, "", ""},
	"sqlserver": {
		sqlserver.Dialect,
		"ANT_MSSQL_DSN",
		"sqlserver://sa:Ant_test_1%21@127.0.0.1:11433?database=master&encrypt=disable",
	},
}

// Targets returns the databases named in ANT_TEST_DATABASES, a comma-separated
// list. An unknown name yields a target whose Connect fails the test.
func Targets() []Target {
	var out []Target

	for name := range strings.SplitSeq(os.Getenv("ANT_TEST_DATABASES"), ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}

		s := specs[name]

		dsn := s.defaultDSN

		if s.env != "" {
			if v := os.Getenv(s.env); v != "" {
				dsn = v
			}
		}

		out = append(out, Target{Name: name, Dialect: s.dialect, DSN: dsn})
	}

	return out
}

// ForEach runs fn once per target, each with a freshly reset schema. It skips
// when no databases are configured, so plain go test needs no database.
func ForEach(t *testing.T, fn func(t *testing.T, target Target)) {
	t.Helper()
	ForOnly(t, nil, fn)
}

// ForOnly is ForEach limited to the named databases, or all of them with no
// names. Each test gets a database of its own, so a top-level test runs in
// parallel with the others unless it called Serial first.
func ForOnly(t *testing.T, names []string, fn func(t *testing.T, target Target)) {
	t.Helper()

	targets := Targets()

	if len(names) > 0 {
		targets = slices.DeleteFunc(
			targets,
			func(target Target) bool { return !slices.Contains(names, target.Name) },
		)
	}

	if len(targets) == 0 {
		t.Skip("no database in ANT_TEST_DATABASES for this test")
	}

	Parallel(t)

	for _, target := range targets {
		t.Run(target.Name, func(t *testing.T) {
			target.Connect(t)
			target.ResetSchema(t)
			fn(t, target)
		})
	}
}

// serial and parallel hold the tests that called Serial and those already made
// parallel, so a test that reaches ForEach twice calls t.Parallel once.
var serial, parallel sync.Map

// Serial keeps t out of the parallel run, for a test that changes what the
// whole process shares, such as environment variables, slog's default logger,
// the keys of package secure, or ant's naming and conventions, or that checks
// something the whole server shares, such as its advisory locks. go test runs
// a package's serial tests first, before the parallel ones start. Call it
// before ForEach or ForOnly.
func Serial(t *testing.T) {
	serial.Store(t, true)
	t.Cleanup(func() { serial.Delete(t) })
}

// Parallel runs a top-level test in parallel with the others, unless it called
// Serial. A subtest is left as it is, since its parent may check what it did
// once it returns. Calling it again for the same test does nothing.
func Parallel(t *testing.T) {
	if strings.Contains(t.Name(), "/") {
		return
	}

	if _, ok := serial.Load(t); ok {
		return
	}

	if _, done := parallel.LoadOrStore(t, true); done {
		return
	}

	t.Cleanup(func() { parallel.Delete(t) })
	t.Parallel()
}

// Connect opens a database of the test's own on the target: a temporary file
// on SQLite, a schema on PostgreSQL, and a database elsewhere, each dropped when
// the test ends. A database named in ANT_TEST_DATABASES that cannot be reached
// fails the test, so that a green run means it ran.
func (target *Target) Connect(t *testing.T) {
	t.Helper()

	if target.Dialect == nil {
		t.Fatalf("unknown database %q in ANT_TEST_DATABASES", target.Name)
	}

	if target.Name == "sqlite" {
		// A test that runs on the databases twice has a folder named with
		// #01, which a file: URI would read as the start of a fragment.
		path := uriPath.Replace(filepath.Join(t.TempDir(), "ant.db"))

		// SQLite has one writer at a time. Under load, the queue of the tests
		// that write from many goroutines took longer than 5 seconds (#559).
		target.DSN = "file:" + path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(60000)&_txlock=immediate"
	}

	switch target.Name {
	case "postgres":
		target.DB = target.isolate(t, target.admin(t))
	case "mysql", "mariadb", "sqlserver":
		target.DB = target.ownDatabase(t, target.admin(t))
	default:
		target.DB = target.open(t)
	}
}

// admins holds the pool of each database that creates and drops what the tests
// get for themselves, for as long as the process runs.
var admins sync.Map

// admin returns the pool that all tests of the package share to create and drop
// their schemas or databases. With one for each test, a run opened thousands of
// connections more, and Windows ran out of local ports: a closed connection
// keeps its port for two minutes.
func (target *Target) admin(t *testing.T) *sql.DB {
	t.Helper()

	open := sync.OnceValues(func() (*sql.DB, error) {
		db, err := sql.Open(target.Dialect.DriverName(), target.DSN)
		if err == nil {
			db.SetMaxIdleConns(4)
		}

		return db, err
	})

	shared, _ := admins.LoadOrStore(target.Name, open)

	db, err := shared.(func() (*sql.DB, error))()
	if err != nil {
		t.Fatalf("%s: %v", target.Name, err)
	}

	target.ping(t, db)

	return db
}

// uriPath escapes what a file: URI gives a meaning to in a path.
var uriPath = strings.NewReplacer("%", "%25", "#", "%23", "?", "%3F")

func (target *Target) open(t *testing.T) *sql.DB {
	t.Helper()

	db, err := sql.Open(target.Dialect.DriverName(), target.DSN)
	if err != nil {
		t.Fatalf("%s: %v", target.Name, err)
	}

	t.Cleanup(func() { db.Close() })
	target.ping(t, db)

	return db
}

func (target *Target) ping(t *testing.T, db *sql.DB) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), connectTimeout)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("%s unreachable: %v", target.Name, err)
	}
}

// isolate moves the test into its own PostgreSQL schema, so tests can run in
// parallel against one server.
func (target *Target) isolate(t *testing.T, admin *sql.DB) *sql.DB {
	t.Helper()

	schema := name()

	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	t.Cleanup(func() {
		if _, err := admin.ExecContext(
			context.Background(),
			"DROP SCHEMA "+schema+" CASCADE",
		); err != nil {
			t.Errorf("drop schema: %v", err)
		}
	})

	target.DSN += "&search_path=" + schema

	return target.open(t)
}

// ownDatabase moves the test into a database of its own on MySQL, MariaDB, or
// SQL Server, so tests can run in parallel against one server. Its user needs
// the right to create databases.
func (target *Target) ownDatabase(t *testing.T, admin *sql.DB) *sql.DB {
	t.Helper()

	database := name()
	drop := "DROP DATABASE " + database

	switch target.Name {
	case "sqlserver":
		// A connection the test left open would keep the database in use.
		drop = "ALTER DATABASE " + database + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; " + drop

		u, err := url.Parse(target.DSN)
		if err != nil {
			t.Fatalf("%s DSN: %v", target.Name, err)
		}

		query := u.Query()
		query.Set("database", database)
		u.RawQuery = query.Encode()
		target.DSN = u.String()
	default:
		cfg, err := mysqldriver.ParseDSN(target.DSN)
		if err != nil {
			t.Fatalf("%s DSN: %v", target.Name, err)
		}

		cfg.DBName = database
		target.DSN = cfg.FormatDSN()
	}

	if err := createDatabase(t.Context(), admin, database); err != nil {
		t.Fatalf("create database (the user needs the right to): %v", err)
	}

	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), drop); err != nil {
			t.Errorf("drop database: %v", err)
		}
	})

	return target.open(t)
}

// name returns a fresh name for a test's schema or database.
func name() string { return "ant_" + strings.ToLower(rand.Text()) }

// ResetSchema recreates the fixture tables.
func (target *Target) ResetSchema(t *testing.T) {
	t.Helper()

	for _, stmt := range schema(target.Name) {
		if _, err := target.DB.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("reset schema: %s: %v", stmt, err)
		}
	}
}

// createDatabase creates database. SQL Server copies its model database for each
// one, holding an exclusive lock on model while it does, so a CREATE DATABASE
// beside another, from a parallel test or package, fails with error 1807. That
// one is tried again, for up to a minute.
func createDatabase(ctx context.Context, admin *sql.DB, database string) error {
	deadline := time.Now().Add(time.Minute)

	for {
		_, err := admin.ExecContext(ctx, "CREATE DATABASE "+database)
		if err == nil || !strings.Contains(err.Error(), "(1807)") || time.Now().After(deadline) {
			return err
		}

		select {
		case <-ctx.Done():
			return err
		case <-time.After(200 * time.Millisecond):
		}
	}
}
