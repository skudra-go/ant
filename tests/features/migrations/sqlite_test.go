package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
)

// What is particular to SQLite. The tests in the other files run on SQLite too.

// eachSQLite is each on SQLite alone.
func eachSQLite(t *testing.T, fn func(t *testing.T, p *project)) {
	t.Helper()

	eachOf(t, []string{"sqlite"}, fn)
}

// V4Account no longer keeps emails unique, which SQLite's ALTER TABLE cannot
// change: the table is made again.
type V4Account struct {
	ant.Base
	DisplayName string
	Email       string
	Bio         *string
	Age         int
	Notes       []V3Note
}

func (V4Account) Configure(b *ant.ModelBuilder[V4Account]) {
	b.Table("accounts")
	b.HasMany(&V4Accounts.Notes).ForeignKey(&V3Notes.AccountID).OnDelete(ant.Cascade)
}

var V4Accounts = ant.Fields[V4Account]()

type V4DB struct {
	ant.Context
	Accounts ant.Table[V4Account]
	Notes    ant.Table[V3Note]
}

// A change SQLite's ALTER TABLE cannot make rebuilds the table: the file makes
// it again, copies its rows, and swaps it in, with foreign keys checked once it
// has run. The notes that refer to an account keep their rows, which ON DELETE
// CASCADE would have deleted had the checks been on as the old table went.
func TestSQLiteRebuildsATable(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		must[V3DB](p, "diff", "start")
		must[V3DB](p, "up")

		p.sql(
			`INSERT INTO accounts (created_at, updated_at, display_name, email, age) VALUES (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, 'Ada', 'ada@example.com', 36)`,
		)

		p.sql(
			`INSERT INTO notes (created_at, updated_at, account_id, text) VALUES (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, 1, 'hi')`,
		)

		must[V4DB](p, "diff", "emails_repeat")
		text := p.read("versions/0002_emails_repeat.up.sql")

		require.Contains(t, text, schema.DeferForeignKeys)
		require.Contains(t, text, "https://www.sqlite.org/lang_altertable.html#otheralter")
		require.Contains(t, text, `CREATE TABLE "ant_new_accounts"`)
		require.Contains(t, text, `ALTER TABLE "ant_new_accounts" RENAME TO "accounts";`)

		must[V4DB](p, "up")
		require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM notes"))
		require.Equal(t, "Ada", scalar[string](p, "SELECT display_name FROM accounts"))
		require.Contains(t, must[V4DB](p, "drift"), "No drift")

		// The email is no longer unique.
		p.sql(
			`INSERT INTO accounts (created_at, updated_at, display_name, email, age) VALUES (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, 'Bo', 'ada@example.com', 1)`,
		)
	})
}

// A rebuild makes the table again from the models, so a trigger or an index
// made by hand would be gone, and drift would not see it. The file stops
// before the old table is dropped, and keeps every row, until it drops them
// first and makes them again after the rebuild (#470).
func TestSQLiteRebuildKeepsWhatModelsDoNotDescribe(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		must[V3DB](p, "diff", "start")
		must[V3DB](p, "up")

		p.sql(
			`INSERT INTO accounts (created_at, updated_at, display_name, email, age) VALUES (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, 'Ada', 'ada@example.com', 36)`,
		)

		trigger := `CREATE TRIGGER accounts_ai AFTER INSERT ON accounts BEGIN UPDATE accounts SET display_name = upper(NEW.display_name) WHERE id = NEW.id; END`
		p.sql(trigger)
		p.sql(`CREATE INDEX accounts_name_lower ON accounts (lower(display_name))`)

		must[V4DB](p, "diff", "emails_repeat")

		out, err := run[V4DB](p, "up")
		require.Error(t, err, out)
		require.ErrorContains(t, err, "the rebuilt table would lose a trigger")
		require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM accounts"))

		require.Equal(
			t,
			2,
			scalar[int](
				p,
				"SELECT count(*) FROM sqlite_master WHERE name IN ('accounts_ai', 'accounts_name_lower')",
			),
			"nothing was dropped",
		)

		// Dropped before the rebuild and made again after it, both stay.
		text := p.read("versions/0002_emails_repeat.up.sql")
		rebuild := strings.Index(text, "-- SQLite's ALTER TABLE cannot make this change")
		require.Positive(t, rebuild)

		p.write(
			"versions/0002_emails_repeat.up.sql",
			text[:rebuild]+"DROP TRIGGER accounts_ai;\nDROP INDEX accounts_name_lower;\n"+text[rebuild:]+
				"\n"+trigger+";\nCREATE INDEX accounts_name_lower ON accounts (lower(display_name));\n",
		)

		must[V4DB](p, "up")

		require.Equal(
			t,
			2,
			scalar[int](
				p,
				"SELECT count(*) FROM sqlite_master WHERE name IN ('accounts_ai', 'accounts_name_lower')",
			),
		)

		require.Equal(t, "Ada", scalar[string](p, "SELECT display_name FROM accounts"))
	})
}

// Ticket's status is an enum, which SQLite keeps as text with a CHECK.
type SQLiteTicket struct {
	ID     int64
	Status string
}

func (SQLiteTicket) Configure(b *ant.ModelBuilder[SQLiteTicket]) {
	b.Table("tickets")
	b.Column(&SQLiteTickets.Status).Enum("ticket_status", "open", "closed")
}

var SQLiteTickets = ant.Fields[SQLiteTicket]()

type SQLiteTicketDB struct {
	ant.Context
	Tickets ant.Table[SQLiteTicket]
}

// SQLite has no enum type, so an enum is text that a CHECK keeps to its values.
func TestSQLiteEnumsAreChecked(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		must[SQLiteTicketDB](p, "diff", "start")

		require.Contains(
			t,
			p.read("versions/0001_start.up.sql"),
			`CONSTRAINT "tickets_status_check" CHECK ("status" IN ('open', 'closed'))`,
		)

		must[SQLiteTicketDB](p, "up")
		p.sql("INSERT INTO tickets (status) VALUES ('open')")

		_, err := p.target.DB.ExecContext(
			t.Context(),
			"INSERT INTO tickets (status) VALUES ('lost')",
		)
		require.ErrorContains(t, err, "CHECK constraint failed")
		require.Contains(t, must[SQLiteTicketDB](p, "drift"), "No drift")
	})
}

// SQLite keeps no comments, so a change to one alone writes no migration: the
// snapshot records it, and there is nothing to apply.
func TestSQLiteCommentsWriteNoMigration(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		must[V1DB](p, "diff", "start")
		must[V1DB](p, "up")

		out := must[CommentedDB](p, "diff", "describe")
		require.Contains(t, out, "No migration: sqlite has nothing to run")
		require.False(t, p.exists("versions/0002_describe.up.sql"))
		require.Contains(t, must[CommentedDB](p, "diff", "again"), "No changes")
		require.Contains(t, must[CommentedDB](p, "up"), "Nothing to apply")
	})
}

// CommentedAccount is V1Account with comments.
type CommentedAccount struct {
	ant.Base
	Name  string
	Email string `ant:"unique"`
}

func (CommentedAccount) Configure(b *ant.ModelBuilder[CommentedAccount]) {
	b.Table("accounts")
	b.Comment("people who sign in")
	b.Column(&CommentedAccounts.Name).Comment("what they are called")
}

var CommentedAccounts = ant.Fields[CommentedAccount]()

type CommentedDB struct {
	ant.Context
	Accounts ant.Table[CommentedAccount]
}

// A database made by hand, as SQLite's own tools write tables, matches the
// models it was made for: types in any case, constraints without names, and an
// AUTOINCREMENT key that does not say NOT NULL.
func TestSQLiteAdoptsAHandMadeDatabase(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		p.sql(`CREATE TABLE accounts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			name TEXT NOT NULL,
			email TEXT NOT NULL UNIQUE
		)`)

		require.Contains(t, must[V1DB](p, "drift"), "matches the models")

		t.Run("and drift finds what was changed by hand", func(t *testing.T) {
			p.sql("ALTER TABLE accounts ADD COLUMN hotfix text")

			out, err := run[V1DB](p, "drift")
			require.ErrorIs(t, err, migrate.ErrDrift)
			require.Contains(t, out, "drop column accounts.hotfix")
		})
	})
}

type SQLiteCustomer struct {
	ID int64
}

func (SQLiteCustomer) Configure(b *ant.ModelBuilder[SQLiteCustomer]) {
	f := ant.Fields[SQLiteCustomer]()

	b.Table("customers")
	b.Key(&f.ID).NotGenerated()
}

type SQLiteCustomerDB struct {
	ant.Context
	Customers ant.Table[SQLiteCustomer]
}

func TestSQLiteDriftWithPragmaIndexListTable(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		p.sql("CREATE TABLE customers (id INTEGER PRIMARY KEY)")
		p.sql("CREATE TABLE pragma_index_list (note TEXT)")
		p.config.Ignore = []string{"pragma_index_list"}

		require.Contains(t, must[SQLiteCustomerDB](p, "drift"), "matches the models")
	})
}

// Rebuilding a table cannot make its rowid take NULL, even if an older
// snapshot marks the key as nullable.
func TestSQLiteDriftWithOlderRowidSnapshot(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		p.sql("CREATE TABLE customers (id INTEGER PRIMARY KEY)")

		saved, err := ant.SchemaOf[SQLiteCustomerDB](p.target.Dialect)
		require.NoError(t, err)

		saved.Table(schema.Ref{Name: "customers"}).Column("id").Nullable = true
		data, err := saved.Encode()
		require.NoError(t, err)
		p.write("versions/schema.snapshot.json", string(data))

		require.Contains(t, must[SQLiteCustomerDB](p, "drift", "--sql"), "matches the snapshot")

		t.Run("a broken view replaces the ignored table", func(t *testing.T) {
			p.sql("DROP TABLE customers")
			p.sql("CREATE VIEW customers AS SELECT id FROM gone")
			p.config.Ignore = []string{"customers"}

			out, err := run[SQLiteCustomerDB](p, "drift", "--sql")
			require.NoError(t, err)
			require.Contains(t, out, "matches the snapshot")
		})
	})
}

func TestSQLiteDriftPreservesNullablePrimaryKey(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		p.sql("CREATE TABLE customers (id INTEGER PRIMARY KEY DESC)")
		p.sql("INSERT INTO customers (id) VALUES (NULL)")
		require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM customers WHERE id IS NULL"))

		out, err := run[SQLiteCustomerDB](p, "drift")
		require.ErrorIs(t, err, migrate.ErrDrift)
		require.Contains(t, out, "change column customers.id: require a value")

		// A saved nullable INTEGER key can describe an inline PRIMARY KEY DESC.
		saved, err := ant.SchemaOf[SQLiteCustomerDB](p.target.Dialect)
		require.NoError(t, err)

		saved.Table(schema.Ref{Name: "customers"}).Column("id").Nullable = true
		data, err := saved.Encode()
		require.NoError(t, err)
		p.write("versions/schema.snapshot.json", string(data))

		require.Contains(t, must[SQLiteCustomerDB](p, "drift", "--sql"), "matches the snapshot")
	})
}

// SQLite has no IF block, so it cannot write a script that runs each migration
// only once: script says so, and migrate up is the way.
func TestSQLiteHasNoIdempotentScript(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		must[V1DB](p, "diff", "start")

		_, err := run[V1DB](p, "script")
		require.ErrorIs(t, err, schema.ErrUnsupported)
		require.ErrorContains(t, err, "run migrate up")
	})
}

// A history table whose applied_at is text, as in a STRICT table, which has no
// date type, still reads: SQLite's driver turns text into a time only for a
// column declared as one, and history reads the text the way a model's time
// field does.
func TestSQLiteHistoryWithTextTimes(t *testing.T) {
	eachSQLite(t, func(t *testing.T, p *project) {
		p.sql(`CREATE TABLE ant_migrations (
			kind TEXT NOT NULL,
			version TEXT NOT NULL,
			name TEXT NOT NULL,
			checksum TEXT NOT NULL,
			applied_at TEXT NOT NULL,
			duration_ms INTEGER NOT NULL,
			success INTEGER NOT NULL,
			error TEXT,
			PRIMARY KEY (kind, version)
		) STRICT`)

		must[V1DB](p, "diff", "start")
		must[V1DB](p, "up")

		require.Contains(t, must[V1DB](p, "status"), "applied")
		require.Contains(t, must[V1DB](p, "up"), "Nothing to apply")
	})
}
