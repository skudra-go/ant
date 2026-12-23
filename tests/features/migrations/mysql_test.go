package migrations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
)

// What is particular to MySQL and MariaDB. The tests in the other files run on
// them too.

// eachMySQL is each on MySQL and MariaDB alone.
func eachMySQL(t *testing.T, fn func(t *testing.T, p *project)) {
	t.Helper()

	eachOf(t, []string{"mysql", "mariadb"}, fn)
}

// MySQL commits each statement that changes a table as it runs it, so no
// transaction can hold a migration that has one. diff writes such a file with
// -- ant:no-transaction, and says why.
func TestMySQLWritesDDLWithoutATransaction(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		must[V1DB](p, "diff", "start")

		text := p.read("versions/0001_start.up.sql")
		require.Contains(t, text, schema.NoTransaction+"\n")
		require.Contains(t, text, "commits each statement that changes a table as it runs it")
		require.Contains(t, text, "run repair")

		must[V1DB](p, "up")
		require.Contains(t, must[V1DB](p, "drift"), "No drift")
	})
}

// A file that fails after a statement that changed a table leaves that change:
// up records the file as failed, names the statement, and refuses to go on
// until someone has finished it by hand and run repair.
func TestMySQLFailurePartway(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		p.write("versions/0001_good.up.sql", "CREATE TABLE first (id int);")

		p.write(
			"versions/0002_bad.up.sql",
			"CREATE TABLE second (id int);\n\nINSERT INTO second (nope) VALUES (1);\n",
		)

		_, err := run[V1DB](p, "up")
		require.ErrorContains(t, err, "0002_bad failed partway, outside a transaction, at line 3")
		require.ErrorContains(t, err, "3 | INSERT INTO second (nope) VALUES (1);")

		t.Run("the table it made stays", func(t *testing.T) {
			require.NotEmpty(t, p.columns("second"))
		})

		t.Run("up refuses until someone has looked", func(t *testing.T) {
			_, err := run[V1DB](p, "up")
			require.ErrorIs(t, err, migrate.ErrFailed)
			require.Contains(t, must[V1DB](p, "status"), "failed")
		})

		t.Run("finished by hand, repair clears it", func(t *testing.T) {
			p.sql("DROP TABLE second")
			p.write("versions/0002_bad.up.sql", "CREATE TABLE second (id int);\n")

			require.Contains(t, must[V1DB](p, "repair"), "Cleared the failed run")
			must[V1DB](p, "up")
			require.NotEmpty(t, p.columns("second"))
		})
	})
}

// A file that only changes rows keeps its transaction, and a failure in it
// leaves nothing.
func TestMySQLRowsKeepTheirTransaction(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		p.write("versions/0001_items.up.sql", "CREATE TABLE items (id int);")

		p.write(
			"versions/0002_rows.up.sql",
			"INSERT INTO items (id) VALUES (1);\nINSERT INTO items (nope) VALUES (2);\n",
		)

		_, err := run[V1DB](p, "up")
		require.ErrorContains(t, err, "0002_rows failed and was rolled back, at line 2")
		require.Equal(t, 0, scalar[int](p, "SELECT count(*) FROM items"))
	})
}

// MySQLTicket's status is an enum, which MySQL holds in a column of type ENUM.
type MySQLTicket struct {
	ID     int64
	Status string
}

func (MySQLTicket) Configure(b *ant.ModelBuilder[MySQLTicket]) {
	b.Table("tickets")
	b.Column(&MySQLTickets.Status).Enum("ticket_status", "open", "closed")
}

var MySQLTickets = ant.Fields[MySQLTicket]()

type MySQLTicketDB struct {
	ant.Context
	Tickets ant.Table[MySQLTicket]
}

// An enum is the column's type, ENUM('open','closed'), which refuses any
// other value.
func TestMySQLEnumsAreAColumnType(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		must[MySQLTicketDB](p, "diff", "start")

		require.Contains(
			t,
			p.read("versions/0001_start.up.sql"),
			"`status` enum('open','closed') NOT NULL",
		)

		must[MySQLTicketDB](p, "up")
		p.sql("INSERT INTO tickets (status) VALUES ('open')")

		_, err := p.target.DB.ExecContext(
			t.Context(),
			"INSERT INTO tickets (status) VALUES ('lost')",
		)
		require.ErrorContains(t, err, "Data truncated")
		require.Contains(t, must[MySQLTicketDB](p, "drift"), "No drift")
	})
}

// A database made by hand matches the models it was made for, however it spells
// its types: in capitals, or with the display widths MariaDB still shows.
// Constraint names count, as MySQL can rename them.
func TestMySQLAdoptsAHandMadeDatabase(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		p.sql(`CREATE TABLE accounts (
			id BIGINT(20) NOT NULL AUTO_INCREMENT,
			created_at DATETIME(6) NOT NULL,
			updated_at DATETIME(6) NOT NULL,
			name VARCHAR(255) NOT NULL,
			email VARCHAR(255) NOT NULL,
			PRIMARY KEY (id),
			UNIQUE KEY accounts_email_key (email)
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

// MySQL runs IF only inside a stored routine, so it cannot write a script that
// runs each migration only once: script says so, and migrate up is the way.
func TestMySQLHasNoIdempotentScript(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		must[V1DB](p, "diff", "start")

		_, err := run[V1DB](p, "script")
		require.ErrorIs(t, err, schema.ErrUnsupported)
		require.ErrorContains(t, err, "run migrate up")
	})
}

// Membership is a link between a user and a group, at three points in time: with
// a number of its own for a key, with the pair for a key, and with the pair but
// still carrying the number as a plain column.

type MembershipV1 struct {
	ID      int64
	UserID  int64
	GroupID int64
}

func (MembershipV1) Configure(b *ant.ModelBuilder[MembershipV1]) { b.Table("memberships") }

type MembershipV1DB struct {
	ant.Context
	Memberships ant.Table[MembershipV1]
}

type MembershipV2 struct {
	UserID  int64
	GroupID int64
}

func (MembershipV2) Configure(b *ant.ModelBuilder[MembershipV2]) {
	b.Table("memberships")
	b.CompositeKey(ant.F(&MembershipV2s.UserID), ant.F(&MembershipV2s.GroupID))
}

type MembershipV2DB struct {
	ant.Context
	Memberships ant.Table[MembershipV2]
}

var MembershipV2s = ant.Fields[MembershipV2]()

type MembershipV3 struct {
	ID      int64
	UserID  int64
	GroupID int64
}

func (MembershipV3) Configure(b *ant.ModelBuilder[MembershipV3]) {
	b.Table("memberships")
	b.CompositeKey(ant.F(&MembershipV3s.UserID), ant.F(&MembershipV3s.GroupID))
}

type MembershipV3DB struct {
	ant.Context
	Memberships ant.Table[MembershipV3]
}

var MembershipV3s = ant.Fields[MembershipV3]()

// MySQL refuses an AUTO_INCREMENT column with no key on it, for even a moment, so
// a migration that replaced its key failed at DROP PRIMARY KEY (#463).
func TestReplacingANumberedKey(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[MembershipV1DB](p, "diff", "start")
		must[MembershipV1DB](p, "up")
		p.sql("INSERT INTO memberships (user_id, group_id) VALUES (1, 10), (2, 20)")

		t.Run("with a pair, and the number goes", func(t *testing.T) {
			must[MembershipV2DB](p, "diff", "pair")
			must[MembershipV2DB](p, "up")
			require.ElementsMatch(t, []string{"user_id", "group_id"}, p.columns("memberships"))
			require.Contains(t, must[MembershipV2DB](p, "drift"), "No drift")
		})

		t.Run("back with a new number for each row", func(t *testing.T) {
			must[MembershipV1DB](p, "diff", "number")
			must[MembershipV1DB](p, "up")
			require.Contains(t, must[MembershipV1DB](p, "drift"), "No drift")

			m := &MembershipV1{UserID: 3, GroupID: 30}
			require.NoError(t, open[MembershipV1DB](p).Memberships.Insert(t.Context(), m))
			require.EqualValues(t, 3, m.ID)
		})
	})
}

// SQL Server cannot take IDENTITY from a column, so it is not among these.
func TestKeepingANumberThatIsNoLongerTheKey(t *testing.T) {
	eachOf(t, []string{"postgres", "mysql", "mariadb", "sqlite"}, func(t *testing.T, p *project) {
		must[MembershipV1DB](p, "diff", "start")
		must[MembershipV1DB](p, "up")
		p.sql("INSERT INTO memberships (user_id, group_id) VALUES (1, 10), (2, 20)")

		must[MembershipV3DB](p, "diff", "pair")
		must[MembershipV3DB](p, "up")
		require.Contains(t, must[MembershipV3DB](p, "drift"), "No drift")
		require.Equal(t, 2, scalar[int](p, "SELECT max(id) FROM memberships"))

		t.Run("and making it the key again numbers new rows", func(t *testing.T) {
			must[MembershipV1DB](p, "diff", "number")
			must[MembershipV1DB](p, "up")
			require.Contains(t, must[MembershipV1DB](p, "drift"), "No drift")

			m := &MembershipV1{UserID: 3, GroupID: 30}
			require.NoError(t, open[MembershipV1DB](p).Memberships.Insert(t.Context(), m))
			require.EqualValues(t, 3, m.ID)
		})
	})
}

// The keys diff refuses are ones the server refuses, and those it writes are ones
// the server takes (#476).
func TestMySQLRefusesTheKeysTheServerDoes(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		d := p.migrations()

		for name, table := range map[string]*schema.Table{
			"a unique varchar(1000)": {
				Columns: []*schema.Column{{Name: "c", Type: "varchar(1000)"}},
				Uniques: []*schema.Key{{Name: "k", Columns: []string{"c"}}},
			},
			"a unique text": {
				Columns: []*schema.Column{{Name: "c", Type: "text"}},
				Uniques: []*schema.Key{{Name: "k", Columns: []string{"c"}}},
			},
			"an index on text": {
				Columns: []*schema.Column{{Name: "c", Type: "text"}},
				Indexes: []*schema.Index{{Name: "k", Parts: []schema.IndexPart{{Column: "c"}}}},
			},
			"an index on varchar(1000)": {
				Columns: []*schema.Column{{Name: "c", Type: "varchar(1000)"}},
				Indexes: []*schema.Index{{Name: "k", Parts: []schema.IndexPart{{Column: "c"}}}},
			},
			"an index on two columns": {
				Columns: []*schema.Column{
					{Name: "c", Type: "varchar(600)"},
					{Name: "e", Type: "varchar(600)"},
				},
				Indexes: []*schema.Index{{
					Name:  "k",
					Parts: []schema.IndexPart{{Column: "c"}, {Column: "e"}},
				}},
			},
			"an index on text and a varchar": {
				Columns: []*schema.Column{
					{Name: "c", Type: "text"},
					{Name: "e", Type: "varchar(10)"},
				},
				Indexes: []*schema.Index{{
					Name:  "k",
					Parts: []schema.IndexPart{{Column: "c"}, {Column: "e"}},
				}},
			},
			"a primary key on varchar(1000)": {
				Columns:    []*schema.Column{{Name: "c", Type: "varchar(1000)"}},
				PrimaryKey: &schema.Key{Name: "k", Columns: []string{"c"}},
			},
			"an index on varchar(768)": {
				Columns: []*schema.Column{{Name: "c", Type: "varchar(768)"}},
				Indexes: []*schema.Index{{Name: "k", Parts: []schema.IndexPart{{Column: "c"}}}},
			},
		} {
			table.Name = "keyed"

			plan, err := schema.Diff(nil, &schema.Schema{Tables: []*schema.Table{table}})
			require.NoError(t, err)

			_, refused := schema.Statements(d, plan)

			// The statements as they are without the check.
			var failed error

			for _, change := range plan.Changes {
				statements, err := d.Statements(change)
				require.NoError(t, err)

				for _, statement := range statements {
					if _, err := p.target.DB.ExecContext(t.Context(), statement); err != nil {
						failed = err
					}
				}
			}

			p.sql("DROP TABLE IF EXISTS keyed")

			assert.Equal(
				t,
				failed != nil,
				refused != nil,
				"%s: the server says %v, diff says %v",
				name,
				failed,
				refused,
			)
		}
	})
}

// Fare has what only MySQL and MariaDB allow: a default that reads another
// column, and a generated column that reads a generated one.
type Fare struct {
	ID     int64
	Price  int64
	Net    int64
	Gross  int64
	Quoted int64
}

func (Fare) Configure(b *ant.ModelBuilder[Fare]) {
	b.Table("fares")
	b.Column(&Fares.Net).Generated("price * 2")
	b.Column(&Fares.Gross).Generated("net + 1")
	b.Column(&Fares.Quoted).Default("(price * 3)")
	b.Check("fares_price_check", "price >= 0")
}

type FareDB struct {
	ant.Context
	Fares ant.Table[Fare]
}

var Fares = ant.Fields[Fare]()

// Fare2 is Fare with two of its columns renamed.
type Fare2 struct {
	ID     int64
	Cost   int64
	Total  int64
	Gross  int64
	Quoted int64
}

func (Fare2) Configure(b *ant.ModelBuilder[Fare2]) {
	b.Table("fares")
	b.Column(&Fare2s.Total).Generated("cost * 2")
	b.Column(&Fare2s.Gross).Generated("total + 1")
	b.Column(&Fare2s.Quoted).Default("(cost * 3)")
	b.Check("fares_price_check", "cost >= 0")
}

type Fare2DB struct {
	ant.Context
	Fares ant.Table[Fare2]
}

var Fare2s = ant.Fields[Fare2]()

// MySQL refuses to rename a column that anything reads, unless the same statement
// writes that again, and MariaDB follows the rename by itself (#644).
func TestMySQLRenamesAColumnThatOthersRead(t *testing.T) {
	eachMySQL(t, func(t *testing.T, p *project) {
		must[FareDB](p, "diff", "start")
		must[FareDB](p, "up")
		p.sql("INSERT INTO fares (price) VALUES (5)")

		must[Fare2DB](
			p,
			"diff",
			"rename",
			"--rename",
			"fares.price=cost",
			"--rename",
			"fares.net=total",
		)

		must[Fare2DB](p, "up")
		require.Contains(t, must[Fare2DB](p, "drift"), "No drift")

		p.sql("INSERT INTO fares (cost) VALUES (7)")

		rows, err := open[Fare2DB](p).Fares.OrderBy(&Fare2s.ID).All(t.Context())
		require.NoError(t, err)

		require.Equal(
			t,
			[]*Fare2{
				{
					ID:     1,
					Cost:   5,
					Total:  10,
					Gross:  11,
					Quoted: 15,
				},
				{
					ID:     2,
					Cost:   7,
					Total:  14,
					Gross:  15,
					Quoted: 21,
				},
			},
			rows,
		)

		if p.target.Name == "mysql" {
			text := p.read("versions/0002_rename.up.sql")
			require.Contains(t, text, "ALTER TABLE `fares`\n    DROP CHECK `fares_price_check`,\n")
			require.Contains(t, text, "    RENAME COLUMN `price` TO `cost`,\n")
		}
	})
}
