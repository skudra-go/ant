package developer_tooling

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"testing"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
	"github.com/stretchr/testify/require"
)

// tableLog records the table each statement names, keyed by its first word.
type tableLog struct {
	mu     sync.Mutex
	tables []string
}

func (l *tableLog) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	word, _, _ := strings.Cut(strings.TrimSpace(s.SQL), " ")
	l.tables = append(l.tables, strings.ToUpper(word)+" "+s.Table)

	return ctx, nil
}

func (*tableLog) After(context.Context, *ant.Statement, ant.Outcome) {}

// kept keeps the context Before is given for the first statement on users,
// as an interceptor that starts work of its own on it might.
type kept struct {
	once sync.Once
	ctx  context.Context
}

func (k *kept) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if s.Table == "users" {
		k.once.Do(func() { k.ctx = ctx })
	}

	return ctx, nil
}

func (*kept) After(context.Context, *ant.Statement, ant.Outcome) {}

func (l *tableLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	taken := l.tables
	l.tables = nil

	return taken
}

// An interceptor learns the one table a statement reads or writes, from the
// model ant built it for, and no table when there are several or none ant
// knows (#433).
func TestStatementTable(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		log := &tableLog{}
		db, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithTracking(true),
			ant.WithInterceptor(log),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		users := fixture.Users
		author := &fixture.User{Name: "author", Email: "author@x"}

		require.NoError(t, db.Users.Insert(ctx, author))
		require.Contains(t, log.take(), "INSERT users")

		require.NoError(t, db.Posts.Insert(ctx, &fixture.Post{UserID: author.ID, Title: "one"}))
		require.Contains(t, log.take(), "INSERT posts")

		_, err = db.Users.InsertMany(
			ctx,
			[]*fixture.User{{Name: "many", Email: "many@x"}},
		)
		require.NoError(t, err)
		require.Contains(t, log.take(), "INSERT users")

		_, err = db.Users.Where(ant.Eq(&users.Name, "author")).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT users"}, log.take())

		_, err = db.Users.Where(ant.Eq(&users.Name, "author")).Count(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT users"}, log.take())

		// Exists wraps its query in SELECT EXISTS (...), which has no FROM of
		// its own; it names the table the inner select reads (#570).
		found, err := db.Users.Where(ant.Eq(&users.Name, "author")).Exists(ctx)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, []string{"SELECT users"}, log.take())

		_, err = db.Users.Include(&users.Posts).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT users", "SELECT posts"}, log.take())

		_, err = db.Posts.IncludeJoined(&fixture.Posts.User).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT "}, log.take())

		_, err = db.Users.Where(ant.Eq(&users.Name, "many")).Update(ctx, ant.Set(&users.Age, 2))
		require.NoError(t, err)
		require.Contains(t, log.take(), "UPDATE users")

		tracked, err := db.Users.Where(ant.Eq(&users.Name, "author")).First(ctx)
		require.NoError(t, err)
		log.take()

		tracked.Age = 40

		require.NoError(t, db.SaveChanges(ctx))
		require.Contains(t, log.take(), "UPDATE users")

		_, err = ant.Raw[fixture.User](db, "SELECT * FROM users").All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT "}, log.take())

		_, err = db.Users.Where(ant.Eq(&users.Name, "many")).Delete(ctx)
		require.NoError(t, err)
		require.Contains(t, log.take(), "DELETE users")
	})
}

// A statement run on the context an interceptor was given names its own
// table, not the one of the statement the interceptor observed.
func TestStatementTableDoesNotLeakToNestedStatements(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		log := &tableLog{}
		keep := &kept{}
		db, err := ant.Open[fixture.AppDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(log),
			ant.WithInterceptor(keep),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		_, err = db.Users.Where(ant.Eq(&fixture.Users.Name, "x")).All(ctx)
		require.NoError(t, err)
		require.NotNil(t, keep.ctx)
		log.take()

		_, err = ant.Raw[fixture.User](db, "SELECT * FROM users").All(keep.ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT "}, log.take())
	})
}

// Stamped has a column the database fills, which a database without RETURNING
// reads back after the insert.
type Stamped struct {
	ID     int64
	Name   string
	Status string `ant:"default='new'"`
}

func (Stamped) Configure(b *ant.ModelBuilder[Stamped]) { b.Table("conf_stamped") }

// billingSchema is unique to the test process, as each test's own schema is,
// so runs that share a PostgreSQL database do not meet in it.
var billingSchema = "conf_billing_" + strings.ToLower(rand.Text())

// Billed lives in a schema of its own.
type Billed struct {
	ID   int64
	Note string
}

func (Billed) Configure(b *ant.ModelBuilder[Billed]) {
	b.Schema(billingSchema)
	b.Table("conf_billed")
}

type StampedDB struct {
	ant.Context
	Stamped ant.Table[Stamped]
}

type BilledDB struct {
	ant.Context
	Billed ant.Table[Billed]
}

// The read that brings back what the database filled, where there is no
// RETURNING, names the table of the row it reads (#433).
func TestStatementTableOfReadBack(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		log := &tableLog{}
		db, err := ant.Open[StampedDB](ctx, target.Dialect, target.DSN, ant.WithInterceptor(log))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		log.take()

		row := &Stamped{Name: "a"}

		require.NoError(t, db.Stamped.Insert(ctx, row))
		require.Equal(t, "new", row.Status)

		want := []string{"INSERT conf_stamped"}

		if !target.Dialect.SupportsReturning() {
			// The two are one transaction (decision 252).
			want = []string{"BEGIN ", "INSERT conf_stamped", "SELECT conf_stamped", "COMMIT "}
		}

		require.Equal(t, want, log.take())
	})
}

// A table in a schema is named with its schema, as schema.table (#433).
func TestStatementTableInASchema(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres", "sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(
				context.Background(),
				"DROP TABLE "+billingSchema+".conf_billed",
			)

			_, _ = target.DB.ExecContext(context.Background(), "DROP SCHEMA "+billingSchema)
		})

		log := &tableLog{}
		db, err := ant.Open[BilledDB](ctx, target.Dialect, target.DSN, ant.WithInterceptor(log))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		log.take()

		require.NoError(t, db.Billed.Insert(ctx, &Billed{Note: "one"}))
		require.Contains(t, log.take(), "INSERT "+billingSchema+".conf_billed")

		_, err = db.Billed.All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"SELECT " + billingSchema + ".conf_billed"}, log.take())
	})
}
