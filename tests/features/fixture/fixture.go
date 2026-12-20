// Package fixture holds the models and setup shared by the feature examples.
package fixture

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
)

// User is the main example model.
type User struct {
	ant.Base
	Name  string
	Email string `ant:"unique"`
	Age   int
	Bio   *string
	Posts []Post
}

// Post is a model with a foreign key to User.
type Post struct {
	ant.Base
	UserID    int64
	Title     string
	Published bool
	User      *User
}

// AppDB is the example database context.
type AppDB struct {
	ant.Context
	Users ant.Table[User]
	Posts ant.Table[Post]
}

// Field probes for the example models.
var (
	Users = ant.Fields[User]()
	Posts = ant.Fields[Post]()
)

// Target is a database under test.
type Target = testdb.Target

// Each runs fn on every database in ANT_TEST_DATABASES. A feature a database
// lacks is skipped there, with Lacks, Only or Postgres, which name the gap
// docs/databases.md records; nothing else is skipped.
func Each(t *testing.T, fn func(t *testing.T, target testdb.Target)) {
	t.Helper()
	testdb.ForEach(t, fn)
}

// Lacks skips t on target when target's dialect lacks any of features, as
// docs/databases.md records.
func Lacks(t *testing.T, target testdb.Target, features ...dialect.Feature) {
	t.Helper()

	for _, f := range features {
		if !dialect.Supports(target.Dialect, f) {
			t.Skipf("%s lacks %s (docs/databases.md)", target.Name, f)
		}
	}
}

// TwoWriters skips t on SQLite, which has one writer at a time, for a test that
// writes in two transactions at once (docs/databases.md, "Writers at once on
// SQLite").
func TwoWriters(t *testing.T, target testdb.Target) {
	t.Helper()

	if target.Name == "sqlite" {
		t.Skip("sqlite has one writer at a time (docs/databases.md)")
	}
}

// SuppliedKeys skips t on SQL Server, which refuses a value for a generated key
// unless IDENTITY_INSERT is on, for a test that inserts a row whose generated
// key is already set (docs/databases.md, "Generated keys").
func SuppliedKeys(t *testing.T, target testdb.Target) {
	t.Helper()

	if target.Name == "sqlserver" {
		t.Skip("sqlserver refuses a value for a generated key (docs/databases.md)")
	}
}

// ManyWriters returns target set up for many connections writing at once. On
// SQLite, which has one writer at a time, that is WAL and a longer wait for the
// write lock, as docs/databases.md ("Writers at once on SQLite") advises; the
// other databases need nothing.
func ManyWriters(t *testing.T, target testdb.Target) testdb.Target {
	t.Helper()

	if target.Name == "sqlite" {
		_, err := target.DB.ExecContext(t.Context(), "PRAGMA journal_mode=WAL")
		require.NoError(t, err)

		target.DSN += "&_pragma=busy_timeout(20000)"
	}

	return target
}

// Only runs fn on the named databases, for a feature only they have, and skips
// the others with reason, which names the gap docs/databases.md records.
func Only(
	t *testing.T,
	reason string,
	databases []string,
	fn func(t *testing.T, target testdb.Target),
) {
	t.Helper()

	for _, target := range testdb.Targets() {
		if !slices.Contains(databases, target.Name) {
			t.Run(target.Name, func(t *testing.T) {
				t.Skipf("only on %s: %s (docs/databases.md)", strings.Join(databases, ", "), reason)
			})
		}
	}

	testdb.ForOnly(t, databases, fn)
}

// Postgres is Only on PostgreSQL, for what only it has: its types, its
// functions and its SQL in raw queries.
func Postgres(t *testing.T, reason string, fn func(t *testing.T, target testdb.Target)) {
	t.Helper()
	Only(t, reason, []string{"postgres"}, fn)
}

// Serial keeps t out of the parallel run, for a test that changes what the whole
// process shares. See testdb.Serial.
func Serial(t *testing.T) { testdb.Serial(t) }

// Parallel runs a top-level test in parallel with the others, for one that
// reaches the database only in subtests. See testdb.Parallel.
func Parallel(t *testing.T) { testdb.Parallel(t) }

// Open opens DB on target and closes it when the test ends. The examples read
// what the database holds, so tracking is off here unless a test asks for it.
func Open[DB any](t *testing.T, target testdb.Target, options ...ant.Option) *DB {
	t.Helper()

	db, err := ant.Open[DB](
		t.Context(),
		target.Dialect,
		target.DSN,
		append([]ant.Option{ant.WithTracking(false)}, options...)...)
	require.NoError(t, err)
	// Every test proves it left no connection in use, so a leaked rows or
	// transaction fails the test that caused it.
	h := any(db).(interface {
		Close() error
		DB() *sql.DB
	})

	t.Cleanup(func() {
		if inUse := h.DB().Stats().InUse; inUse != 0 {
			t.Errorf("%d connections still in use", inUse)
		}

		h.Close()
	})

	return db
}

// Run gives fn an AppDB with empty users and posts tables.
func Run(t *testing.T, fn func(t *testing.T, db *AppDB)) {
	t.Helper()

	Each(t, func(t *testing.T, target testdb.Target) {
		fn(t, Open[AppDB](t, target))
	})
}

// RunTracked is Run with change tracking on, as it is in applications.
func RunTracked(t *testing.T, fn func(t *testing.T, db *AppDB)) {
	t.Helper()

	Each(t, func(t *testing.T, target testdb.Target) {
		fn(t, Open[AppDB](t, target, ant.WithTracking(true)))
	})
}

// RunWith runs ddl, then gives fn an open DB. Use it for models with their own
// table. ddl is PostgreSQL's; on the other databases EnsureCreated makes the
// tables from the models instead.
func RunWith[DB any](t *testing.T, ddl string, fn func(t *testing.T, db *DB)) {
	t.Helper()
	runWith(t, ddl, fn)
}

// RunTrackedWith is RunWith with change tracking on.
func RunTrackedWith[DB any](t *testing.T, ddl string, fn func(t *testing.T, db *DB)) {
	t.Helper()
	runWith(t, ddl, fn, ant.WithTracking(true))
}

func runWith[DB any](
	t *testing.T,
	ddl string,
	fn func(t *testing.T, db *DB),
	options ...ant.Option,
) {
	t.Helper()

	Each(t, func(t *testing.T, target testdb.Target) {
		fn(t, OpenWith[DB](t, target, ddl, options...))
	})
}

// OpenWith is Open on a database with DB's tables. ddl is PostgreSQL's and
// makes them there; on the other databases EnsureCreated makes them from the
// models, as it does for an application. A test whose ddl holds what its models
// do not say, such as a cascade, declares it on the models too.
func OpenWith[DB any](t *testing.T, target testdb.Target, ddl string, options ...ant.Option) *DB {
	t.Helper()

	if target.Name == "postgres" {
		_, err := target.DB.ExecContext(t.Context(), ddl)
		require.NoError(t, err)
	}

	db := Open[DB](t, target, options...)

	if target.Name != "postgres" {
		require.NoError(t, any(db).(interface {
			EnsureCreated(ctx context.Context) error
		}).EnsureCreated(t.Context()))
	}

	return db
}

// Seed inserts Alice (30, no bio), Bob (17, no bio), and Carol (40, with a bio)
// and returns them.
func Seed(t *testing.T, db *AppDB) (alice, bob, carol *User) {
	t.Helper()

	alice = user("Alice", 30, nil)
	bob = user("Bob", 17, nil)
	carol = user("Carol", 40, new("Gopher"))
	require.NoError(t, db.Users.Insert(t.Context(), alice, bob, carol))

	return alice, bob, carol
}

func user(name string, age int, bio *string) *User {
	return &User{
		Name:  name,
		Email: fmt.Sprintf("%s@example.com", name),
		Age:   age,
		Bio:   bio,
	}
}

// Names returns the names of users, in order, from []*User or []User.
func Names[S ~[]E, E any](users S) []string {
	out := make([]string, 0, len(users))

	for _, u := range users {
		switch u := any(u).(type) {
		case *User:
			out = append(out, u.Name)
		case User:
			out = append(out, u.Name)
		}
	}

	return out
}

// HasChanges reports whether db has anything to save, failing the test on an
// error.
func HasChanges(t *testing.T, db ant.Handle) bool {
	t.Helper()

	changed, err := db.(interface {
		HasChanges(ctx context.Context) (bool, error)
	}).HasChanges(t.Context())
	require.NoError(t, err)

	return changed
}

// Entry returns an entity's tracking state, failing the test on an error.
func Entry[T any](t *testing.T, db ant.Handle, entity *T) *ant.EntityEntry[T] {
	t.Helper()

	entry, err := ant.Entry(t.Context(), db, entity)
	require.NoError(t, err)

	return entry
}

// Tracked returns the tracked entities of type T, failing the test on an error.
func Tracked[T any](t *testing.T, db ant.Handle) []*T {
	t.Helper()

	out, err := ant.Tracked[T](t.Context(), db)
	require.NoError(t, err)

	return out
}

// DebugTracked describes what db tracks, for a failure message.
func DebugTracked(t *testing.T, db ant.Handle) string {
	t.Helper()

	out, err := db.(interface {
		DebugTracked(ctx context.Context) (string, error)
	}).DebugTracked(t.Context())
	require.NoError(t, err)

	return out
}
