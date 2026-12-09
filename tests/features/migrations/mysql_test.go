package migrations

import (
	"testing"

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
