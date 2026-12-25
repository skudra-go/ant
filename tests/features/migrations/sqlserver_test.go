package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
)

// What is particular to SQL Server. The tests in the other files run on it too.

// eachSQLServer is each on SQL Server alone.
func eachSQLServer(t *testing.T, fn func(t *testing.T, p *project)) {
	t.Helper()

	eachOf(t, []string{"sqlserver"}, fn)
}

// Gauge has a column an index, a unique constraint and a check use.
type Gauge struct {
	ID    int64
	Name  string
	Score int32
}

func (Gauge) Configure(b *ant.ModelBuilder[Gauge]) {
	b.Column(&Gauges.Name).Length(20).Unique()
	b.Index(&Gauges.Score)
	b.Check("gauges_score_check", "score >= 0")
}

var Gauges = ant.Fields[Gauge]()

type GaugeDB struct {
	ant.Context
	Gauges ant.Table[Gauge]
}

// Gauge2 widens both columns.
type Gauge2 struct {
	ID    int64
	Name  string
	Score int64
}

func (Gauge2) Configure(b *ant.ModelBuilder[Gauge2]) {
	b.Table("gauges")
	b.Column(&Gauge2s.Name).Length(40).Unique()
	b.Index(&Gauge2s.Score)
	b.Check("gauges_score_check", "score >= 0")
}

var Gauge2s = ant.Fields[Gauge2]()

type Gauge2DB struct {
	ant.Context
	Gauges ant.Table[Gauge2]
}

// SQL Server cannot change a column that an index, a key or a check uses
// (error 5074), so the migration drops them before the change and makes them
// again after it. The rows stay.
func TestSQLServerRebuildsWhatAColumnChangeTouches(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		must[GaugeDB](p, "diff", "start")
		must[GaugeDB](p, "up")
		p.sql("INSERT INTO gauges (name, score) VALUES (N'dial', 7)")

		must[Gauge2DB](p, "diff", "widen")
		text := p.read("versions/0002_widen.up.sql")

		order := []string{
			"DROP INDEX [gauges_score_idx] ON [gauges];",
			"ALTER TABLE [gauges] DROP CONSTRAINT [gauges_name_key];",
			"ALTER TABLE [gauges] DROP CONSTRAINT [gauges_score_check];",
			"ALTER TABLE [gauges] ALTER COLUMN [name] nvarchar(40) NOT NULL;",
			"ALTER TABLE [gauges] ALTER COLUMN [score] bigint NOT NULL;",
			"CREATE INDEX [gauges_score_idx] ON [gauges] ([score]);",
		}

		at := 0

		for _, want := range order {
			i := strings.Index(text[at:], want)
			require.GreaterOrEqual(t, i, 0, "%q is missing, or out of order, in:\n%s", want, text)

			at += i + len(want)
		}

		must[Gauge2DB](p, "up")
		require.Equal(t, "dial", scalar[string](p, "SELECT name FROM gauges"))
		require.Contains(t, must[Gauge2DB](p, "drift"), "No drift")
	})
}

// The enum is nvarchar with a CHECK, the sequence fills the column through a
// default, and the comments are the MS_Description that SQL Server's tools
// show. A new enum value changes the check.
func TestSQLServerEnumsSequencesAndComments(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		must[TicketDB](p, "diff", "start")
		text := p.read("versions/0001_start.up.sql")
		require.Contains(
			t,
			text,
			"CREATE SEQUENCE [ticket_numbers] AS bigint START WITH 1000 INCREMENT BY 1",
		)

		require.Contains(
			t,
			text,
			"[number] bigint NOT NULL DEFAULT (NEXT VALUE FOR [ticket_numbers])",
		)

		require.Contains(t, text, "CHECK ([status] IN (N'open', N'closed'))")

		require.Contains(
			t,
			text,
			"EXEC sp_addextendedproperty @name = N'MS_Description', @value = N'Support tickets'",
		)

		must[TicketDB](p, "up")

		db := open[TicketDB](p)
		ticket := &Ticket{Code: "abcd"}
		require.NoError(t, db.Tickets.Insert(t.Context(), ticket))
		require.EqualValues(t, 1000, ticket.Number)
		require.Equal(t, "open", ticket.Status)

		require.Equal(
			t,
			"Support tickets",
			scalar[string](
				p,
				"SELECT CAST(value AS nvarchar(max)) FROM sys.extended_properties WHERE major_id = OBJECT_ID('tickets') AND minor_id = 0",
			),
		)

		_, err := p.target.DB.ExecContext(
			t.Context(),
			"INSERT INTO tickets (code, status) VALUES (N'efgh', N'lost')",
		)
		require.ErrorContains(t, err, "CHECK constraint")
		require.Contains(t, must[TicketDB](p, "drift"), "No drift")

		t.Run("a new value changes the check", func(t *testing.T) {
			must[Ticket2DB](p, "diff", "add_pending")
			must[Ticket2DB](p, "up")
			p.sql("INSERT INTO tickets (code, status) VALUES (N'ijkl', N'pending')")
			require.Contains(t, must[Ticket2DB](p, "drift"), "No drift")
		})
	})
}

// A default made by hand has a name SQL Server made up. A migration that
// changes it finds it by its column.
func TestSQLServerDropsADefaultItDidNotName(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		p.sql(`CREATE TABLE tickets (
			id bigint IDENTITY(1,1) NOT NULL CONSTRAINT tickets_pkey PRIMARY KEY,
			number bigint NOT NULL,
			status nvarchar(255) NOT NULL DEFAULT N'closed',
			code nchar(4) NOT NULL
		)`)

		before := &schema.Schema{
			Tables: []*schema.Table{{
				Name: "tickets",
				Columns: []*schema.Column{
					{Name: "id", Type: "bigint", Identity: true},
					{Name: "status", Type: "nvarchar(255)", Default: "N'closed'"},
				},
			}},
		}

		after := before.Clone()
		after.Tables[0].Columns[1].Default = "N'open'"

		plan, err := schema.Diff(before, after)
		require.NoError(t, err)

		script, err := schema.Script(p.migrations(), plan)
		require.NoError(t, err)

		p.write("versions/0001_default.up.sql", script)
		must[V1DB](p, "up")

		p.sql("INSERT INTO tickets (number, code) VALUES (1, N'abcd')")
		require.Equal(t, "open", scalar[string](p, "SELECT status FROM tickets"))
	})
}

// A column cannot gain or lose IDENTITY in SQL Server, so diff refuses, and
// says what to do instead.
func TestSQLServerRefusesAnIdentityChange(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		before := &schema.Schema{
			Tables: []*schema.Table{{
				Name:    "counters",
				Columns: []*schema.Column{{Name: "id", Type: "bigint"}},
			}},
		}

		after := before.Clone()
		after.Tables[0].Columns[0].Identity = true

		plan, err := schema.Diff(before, after)
		require.NoError(t, err)

		_, err = schema.Script(p.migrations(), plan)
		require.ErrorIs(t, err, schema.ErrUnsupported)
		require.ErrorContains(t, err, "cannot add IDENTITY to column counters.id")
	})
}

// A script from SQL Server's tools runs as they run it: GO ends a batch, a count
// repeats the whole batch, and a comment may follow. GO is the tools' own, so the
// server never sees it.
func TestSQLServerRunsGoLines(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		script := "CREATE TABLE marks (id int IDENTITY PRIMARY KEY, name nvarchar(10))\nGO -- the table\n" +
			"CREATE VIEW named AS SELECT name FROM marks;\nGO\n" +
			"INSERT INTO marks (name) VALUES (N'a'); INSERT INTO marks (name) VALUES (N'b')\nGO 3\n" +
			"DELETE FROM marks; DELETE FROM marks\nGO 0\n"

		p.write("versions/0001_marks.up.sql", script)
		must[TicketDB](p, "up")
		require.Equal(t, 6, scalar[int](p, "SELECT COUNT(*) FROM named"))
		require.Equal(t, 3, scalar[int](p, "SELECT COUNT(*) FROM named WHERE name = N'a'"))

		p.write(
			"versions/0002_bare.up.sql",
			"-- ant:no-transaction\nINSERT INTO marks (name) VALUES (N'c')\nGO 2\n",
		)

		must[TicketDB](p, "up")
		require.Equal(t, 2, scalar[int](p, "SELECT COUNT(*) FROM named WHERE name = N'c'"))

		p.write(
			"versions/0003_bad.up.sql",
			"INSERT INTO marks (name) VALUES (N'd')\nGO 2\nINSERT INTO nowhere (name) VALUES (N'e')\nGO\n",
		)

		_, err := run[TicketDB](p, "up")
		require.ErrorContains(t, err, "INSERT INTO nowhere")

		require.Zero(
			t,
			scalar[int](p, "SELECT COUNT(*) FROM named WHERE name = N'd'"),
			"rolled back",
		)
	})
}

// script writes each migration inside IF NOT EXISTS, which a database can run
// again and again. Each statement runs in a batch of its own, as up runs it:
// so two can declare the same variable, and one can make a view.
func TestSQLServerScriptRunsTwice(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		must[TicketDB](p, "diff", "start")

		p.write(
			"code/view.sql",
			"CREATE OR ALTER VIEW open_tickets AS SELECT code FROM tickets WHERE status = N'open'",
		)

		text := must[TicketDB](p, "script")
		require.Contains(t, text, "IF NOT EXISTS (SELECT 1 FROM [ant_migrations]")

		for range 2 {
			for _, statement := range p.migrations().Runner.Split(p.migrations(), text) {
				p.sql(statement)
			}
		}

		require.Contains(t, must[TicketDB](p, "status"), "applied")
		require.NotEmpty(t, p.columns("open_tickets"))
		_, err := run[TicketDB](p, "drift")
		require.NotErrorIs(t, err, migrate.ErrDrift)

		t.Run("a migration that fails leaves nothing behind", func(t *testing.T) {
			p.write(
				"versions/0002_half.up.sql",
				"CREATE TABLE half (n int);\nINSERT INTO half (n) VALUES (N'not a number');\n",
			)

			var failed error

			for _, statement := range p.migrations().Runner.Split(p.migrations(), must[TicketDB](p, "script")) {
				if _, err := p.target.DB.ExecContext(t.Context(), statement); err != nil {
					failed = err
				}
			}

			require.ErrorContains(t, failed, "not a number")
			require.Empty(t, p.columns("half"))

			require.Equal(
				t,
				0,
				scalar[int](p, "SELECT count(*) FROM ant_migrations WHERE version = N'0002'"),
			)
		})
	})
}

// SQL Server's tools read GO as the end of a batch, which a view and a procedure
// must start. Such a file ran as one string in its transaction, GO and all
// (#565).
func TestSQLServerRunsBatchesInATransaction(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		p.write(
			"versions/0001_init.up.sql",
			"SET ANSI_NULLS ON\r\nGO\r\nCREATE TABLE orders (id bigint PRIMARY KEY, total decimal(10,2) NOT NULL);\r\n"+
				"GO\r\nCREATE VIEW big_orders AS SELECT id, total FROM orders WHERE total > 100;\r\nGO\r\n",
		)

		must[V1DB](p, "up")
		require.NotEmpty(t, p.columns("big_orders"))

		p.write(
			"versions/0002_more.up.sql",
			"CREATE TABLE more (id int)\ngo\n-- a batch of its own\nINSERT INTO more (nope) VALUES (1)\nGO\n",
		)

		_, err := run[V1DB](p, "up")
		require.ErrorContains(t, err, "0002_more failed and was rolled back, at line 4")
		require.ErrorContains(t, err, "4 | INSERT INTO more (nope) VALUES (1)")
		require.Empty(t, p.columns("more"))
	})
}

// Office has defaults with letters outside the database's code page, one from
// Default and one from the default= tag.
type Office struct {
	ID      int64
	City    string
	Country string `ant:"default='Latvija – Rīga'"`
}

func (Office) Configure(b *ant.ModelBuilder[Office]) {
	b.Column(&Offices.City).Length(50).Default("'Rīga'")
	b.Column(&Offices.Country).Length(50)
}

var Offices = ant.Fields[Office]()

type OfficeDB struct {
	ant.Context
	Offices ant.Table[Office]
}

// A text default keeps its accents: without N, SQL Server would store 'Rīga'
// in the database's code page as 'Riga', and diff and drift would report it
// every time (#737).
func TestSQLServerKeepsTheAccentsOfATextDefault(t *testing.T) {
	eachSQLServer(t, func(t *testing.T, p *project) {
		must[OfficeDB](p, "diff", "start")
		must[OfficeDB](p, "up")

		p.sql("INSERT INTO offices DEFAULT VALUES")
		require.Equal(t, "Rīga", scalar[string](p, "SELECT city FROM offices"))
		require.Equal(t, "Latvija – Rīga", scalar[string](p, "SELECT country FROM offices"))

		require.Contains(t, must[OfficeDB](p, "diff", "again"), "No changes")
		require.Contains(t, must[OfficeDB](p, "drift"), "No drift")
	})
}
