package migrations

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
	"github.com/skudra-go/ant/schema/schematest"
)

// lacking lists what each database's migrations leave out, which schematest
// then checks the DDL refuses, or, for Ignores, leaves out without a word.
var lacking = map[string][]schematest.Option{
	"sqlite":    {schematest.Lacks(schematest.Sequences), schematest.Ignores(schematest.Comments)},
	"mysql":     {schematest.Lacks(schematest.Sequences, schematest.PartialIndexes)},
	"sqlserver": {schematest.Lacks(schematest.ExpressionIndexes, schematest.IdentityChanges)},
	"mariadb": {
		schematest.Lacks(
			schematest.Sequences,
			schematest.PartialIndexes,
			schematest.ExpressionIndexes,
		),
	},
}

// Every database's migration support passes the same checks that a dialect of
// a project's own would run: each change a model goes through is written,
// applied to rows, and read back with nothing for drift to report.
func TestMigrationSupport(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		m, err := schema.Of(target.Dialect)
		require.NoError(t, err)

		schematest.Run(t, m, target.DB, lacking[target.Name]...)
	})
}

type TimestampEvent struct {
	ID        int64
	Name      string
	CreatedAt time.Time  `ant:"default=CURRENT_TIMESTAMP"`
	Recorded  *time.Time `ant:"default=CURRENT_TIMESTAMP"`
}

type TimestampDB struct {
	ant.Context
	Events ant.Table[TimestampEvent]
}

// Both a required time and a nullable time keep a working default after a
// round trip through MySQL's column definitions (#566).
func TestCurrentTimestampDefault(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[TimestampDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		event := &TimestampEvent{Name: "event"}
		require.NoError(t, db.Events.Insert(ctx, event))
		stored, err := db.Events.Find(ctx, event.ID)
		require.NoError(t, err)
		require.False(t, stored.CreatedAt.IsZero())
		require.NotNil(t, stored.Recorded)
		require.False(t, stored.Recorded.IsZero())

		var out bytes.Buffer

		config := migrate.Config{
			Dir:    t.TempDir(),
			DSN:    target.DSN,
			Out:    &out,
			Ignore: []string{"posts", "users"}, // created by testdb.ResetSchema
		}
		err = migrate.Run[TimestampDB](ctx, target.Dialect, []string{"drift"}, config)
		require.NoError(t, err, out.String())
		require.Contains(t, out.String(), "No drift")
	})
}

type Invoice struct {
	ID    int64
	Due   time.Time `ant:"default=CURRENT_DATE"`
	At    string    `ant:"default=CURRENT_TIME"`
	Token string    `ant:"default=UUID()"`
}

func (Invoice) Configure(b *ant.ModelBuilder[Invoice]) {
	fields := ant.Fields[Invoice]()
	b.Column(&fields.Due).Type("date")
	b.Column(&fields.At).Type("time")
}

type InvoiceDB struct {
	ant.Context
	Invoices ant.Table[Invoice]
}

// MySQL needs parentheses around expression defaults, even when they are
// written as a single keyword. The server's spelling must not drift (#738).
func TestExpressionDefaults(t *testing.T) {
	testdb.ForOnly(t, []string{"mysql", "mariadb"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[InvoiceDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		invoice := &Invoice{}
		require.NoError(t, db.Invoices.Insert(ctx, invoice))
		require.False(t, invoice.Due.IsZero())
		require.NotEmpty(t, invoice.At)
		require.NotEmpty(t, invoice.Token)

		var out bytes.Buffer

		config := migrate.Config{
			Dir:    t.TempDir(),
			DSN:    target.DSN,
			Out:    &out,
			Ignore: []string{"posts", "users"},
		}
		run := func(args ...string) string {
			t.Helper()
			out.Reset()

			err := migrate.Run[InvoiceDB](ctx, target.Dialect, args, config)
			require.NoError(t, err, out.String())

			return out.String()
		}
		run("diff", "create_invoices")
		require.Contains(t, run("diff", "unchanged"), "No changes")
		require.Contains(t, run("drift"), "No drift")
	})
}
