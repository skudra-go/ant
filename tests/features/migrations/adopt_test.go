package migrations

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
)

// Legacy is the kind of model that adopts an existing table. Its names and types
// are whatever the database already uses.
type Legacy struct {
	ID       int32
	FullName string
	Status   string
	Created  string
}

func (Legacy) Configure(b *ant.ModelBuilder[Legacy]) {
	b.Table("tbl_customer")
	b.KeyName("pk_customer")
	b.NoTimestamps()
	b.Column(&Legacies.FullName).Type("varchar(120)").Unique("uq_customer_name")
	b.Column(&Legacies.Status).Type("varchar(10)").Default("'new'")
	b.Column(&Legacies.Created).Type("date").Default("CURRENT_DATE")
	b.Check("ck_customer_status", "status IN ('new', 'gone')")
	b.Index(&Legacies.Status).Name("ix_customer_status")
}

// LegacyDB holds Legacy.
type LegacyDB struct {
	ant.Context
	Customers ant.Table[Legacy]
}

// Legacies is Legacy's probe.
var Legacies = ant.Fields[Legacy]()

const legacySchema = `
	CREATE TABLE tbl_customer (
		id serial CONSTRAINT pk_customer PRIMARY KEY,
		full_name character varying(120) NOT NULL CONSTRAINT uq_customer_name UNIQUE,
		status varchar(10) NOT NULL DEFAULT 'new' CONSTRAINT ck_customer_status CHECK (status IN ('new', 'gone')),
		created date NOT NULL DEFAULT CURRENT_DATE
	);
	CREATE INDEX ix_customer_status ON tbl_customer (status);
	INSERT INTO tbl_customer (full_name) VALUES ('Existing Row');`

// A database with history joins by baseline: its tables stay, and its existing
// state counts as the first migration. New databases run that migration.
func TestAdoptingAnExistingDatabase(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		p.sql(legacySchema)

		t.Run("drift proves the models describe what is there", func(t *testing.T) {
			require.Contains(t, must[LegacyDB](p, "drift"), "No drift")
		})

		must[LegacyDB](p, "diff", "baseline")

		t.Run("baseline records it without running it", func(t *testing.T) {
			out := must[LegacyDB](p, "baseline")
			require.Contains(t, out, "Recorded 0001_baseline as applied, without running it")
			require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM tbl_customer"))
			require.Contains(t, must[LegacyDB](p, "up"), "Nothing to apply")
		})

		t.Run("the models then work on the old table", func(t *testing.T) {
			db := open[LegacyDB](p)
			row, err := db.Customers.First(t.Context())
			require.NoError(t, err)
			require.Equal(t, "Existing Row", row.FullName)
		})

		t.Run("the next change is an ordinary migration", func(t *testing.T) {
			p.sql("ALTER TABLE tbl_customer ADD COLUMN extra text")
			must[LegacyDB](p, "diff", "--empty", "later")
			p.write("versions/0002_later.up.sql", "ALTER TABLE tbl_customer DROP COLUMN extra;")
			must[LegacyDB](p, "up")
			require.Contains(t, must[LegacyDB](p, "drift"), "No drift")
		})
	})
}

// KeyedLegacy is Legacy with the default of its serial key spelled out, as a
// dump shows it. ant generates the key either way.
type KeyedLegacy struct {
	ID       int32
	FullName string
	Status   string
	Created  string
}

func (KeyedLegacy) Configure(b *ant.ModelBuilder[KeyedLegacy]) {
	b.Table("tbl_customer")
	b.KeyName("pk_customer")
	b.NoTimestamps()
	b.Column(&KeyedLegacies.ID).Default("nextval('tbl_customer_id_seq'::regclass)")
	b.Column(&KeyedLegacies.FullName).Type("varchar(120)").Unique("uq_customer_name")
	b.Column(&KeyedLegacies.Status).Type("varchar(10)").Default("'new'")
	b.Column(&KeyedLegacies.Created).Type("date").Default("CURRENT_DATE")
	b.Check("ck_customer_status", "status IN ('new', 'gone')")
	b.Index(&KeyedLegacies.Status).Name("ix_customer_status")
}

// KeyedLegacyDB holds KeyedLegacy.
type KeyedLegacyDB struct {
	ant.Context
	Customers ant.Table[KeyedLegacy]
}

// KeyedLegacies is KeyedLegacy's probe.
var KeyedLegacies = ant.Fields[KeyedLegacy]()

// A serial key's nextval default is how the database generates it, as an
// identity is, so adding or removing it in the model is no change: dropping it
// would make every insert fail.
func TestSerialKeyDefault(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		p.sql(legacySchema)

		require.Contains(t, must[KeyedLegacyDB](p, "drift"), "No drift")
		must[KeyedLegacyDB](p, "diff", "baseline")
		must[KeyedLegacyDB](p, "baseline")

		t.Run("removing it from the model", func(t *testing.T) {
			require.Contains(t, must[LegacyDB](p, "diff", "drop_key_default"), "No changes")
			require.False(t, p.exists("versions/0002_drop_key_default.up.sql"))
			must[LegacyDB](p, "check")
			require.Contains(t, must[LegacyDB](p, "drift"), "No drift")

			db := open[LegacyDB](p)
			row := &Legacy{FullName: "New Row", Status: "new", Created: "2026-01-01"}
			require.NoError(t, db.Customers.Insert(t.Context(), row))
			require.NotZero(t, row.ID)
		})
	})

	// The other way round: a snapshot without it, and a model that adds it.
	eachPostgres(t, func(t *testing.T, p *project) {
		p.sql(legacySchema)

		must[LegacyDB](p, "diff", "baseline")
		must[LegacyDB](p, "baseline")

		require.Contains(t, must[KeyedLegacyDB](p, "diff", "add_key_default"), "No changes")
		must[KeyedLegacyDB](p, "check")
	})
}

// A model that only nearly matches is exactly what drift is for: each difference
// is named, so the loop with a person or an assistant ends.
func TestDriftGuidesAdoption(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		p.sql(`CREATE TABLE accounts (
			id bigint PRIMARY KEY, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL,
			name varchar(50) NOT NULL, email text NOT NULL, age int)`)

		out, err := run[V1DB](p, "drift")
		require.Error(t, err)
		require.Contains(t, out, "change column accounts.id: add identity")
		require.Contains(t, out, "change column accounts.name: type character varying(50) to text")
		require.Contains(t, out, "add unique accounts_email_key on accounts")
		require.Contains(t, out, "drop column accounts.age")
	})
}

// A trimmed copy of what pg_dump --schema-only writes today. The \restrict lines
// are psql commands, and the settings would otherwise leak into what runs next.
const dump = `--
-- PostgreSQL database dump
--

\restrict abc123

SET statement_timeout = 0;
SET client_encoding = 'UTF8';
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;

CREATE TYPE %[1]s.mood AS ENUM ('sad', 'ok');

CREATE TABLE %[1]s.tbl_customer (
    id integer NOT NULL,
    full_name character varying(120) NOT NULL,
    status character varying(10) DEFAULT 'new'::character varying NOT NULL,
    created date DEFAULT CURRENT_DATE NOT NULL,
    CONSTRAINT ck_customer_status CHECK (((status)::text = ANY ((ARRAY['new'::character varying, 'gone'::character varying])::text[])))
);

CREATE SEQUENCE %[1]s.tbl_customer_id_seq AS integer START WITH 1 INCREMENT BY 1 NO MINVALUE NO MAXVALUE CACHE 1;
ALTER SEQUENCE %[1]s.tbl_customer_id_seq OWNED BY %[1]s.tbl_customer.id;
ALTER TABLE ONLY %[1]s.tbl_customer ALTER COLUMN id SET DEFAULT nextval('%[1]s.tbl_customer_id_seq'::regclass);
ALTER TABLE ONLY %[1]s.tbl_customer ADD CONSTRAINT pk_customer PRIMARY KEY (id);
ALTER TABLE ONLY %[1]s.tbl_customer ADD CONSTRAINT uq_customer_name UNIQUE (full_name);
CREATE INDEX ix_customer_status ON %[1]s.tbl_customer USING btree (status);

CREATE FUNCTION %[1]s.share() RETURNS void LANGUAGE plpgsql AS $$
BEGIN
GRANT SELECT ON TABLE %[1]s.tbl_customer TO PUBLIC;
END
$$;

ALTER TYPE %[1]s.mood OWNER TO ant_dumped_owner;
ALTER TABLE %[1]s.tbl_customer OWNER TO ant_dumped_owner;
GRANT SELECT ON TABLE %[1]s.tbl_customer TO ant_dumped_reader;
REVOKE ALL ON TABLE %[1]s.tbl_customer FROM PUBLIC;

--
-- PostgreSQL database dump complete
--

\unrestrict abc123
`

// adopt starts from a dump of the schema, so new databases get everything, and
// existing ones record it as done. The models become the snapshot.
func TestAdoptFromADump(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		current := scalar[string](p, "SELECT current_schema()")
		file := filepath.Join(t.TempDir(), "schema.sql")
		require.NoError(t, os.WriteFile(file, []byte(fmt.Sprintf(dump, current)), 0o644))
		out := must[LegacyDB](p, "adopt", file)
		require.Contains(t, out, "0001_baseline.up.sql")

		t.Run("psql commands are gone, and the rest is the file you gave", func(t *testing.T) {
			text := p.read("versions/0001_baseline.up.sql")
			require.NotContains(t, text, "restrict")
			require.Contains(t, text, "CREATE TYPE")
			require.Contains(t, text, "OWNED BY", "a sequence's column is no role")
		})

		// They name the roles of the database dumped, which another database
		// need not have, so the baseline could not run there (#191).
		t.Run("ownership and grants are gone, and adopt says so", func(t *testing.T) {
			text := p.read("versions/0001_baseline.up.sql")
			require.NotContains(t, text, "OWNER TO")
			require.NotContains(t, text, "TO ant_dumped_reader")
			require.NotContains(t, text, "REVOKE")
			require.Contains(t, text, "GRANT SELECT ON TABLE", "a function's body stays as it is")
			require.Contains(t, out, "Left out 4 statements")
			require.Contains(t, out, "run: baseline 0001")
		})

		t.Run("check passes straight away", func(t *testing.T) {
			must[LegacyDB](p, "check")
		})

		t.Run("a new database runs it, and models match the result", func(t *testing.T) {
			must[LegacyDB](p, "up")
			require.NotEmpty(t, p.columns("tbl_customer"))
			p.sql("INSERT INTO tbl_customer (full_name) VALUES ('Ada')")
			require.Contains(t, must[LegacyDB](p, "drift"), "No drift")
		})

		t.Run("what runs after a dump still works", func(t *testing.T) {
			p.write("versions/0002_after.up.sql", "CREATE TABLE after_dump (id int);")
			must[LegacyDB](p, "up")
			require.NotEmpty(t, p.columns("after_dump"))
		})

		t.Run("a project with migrations uses baseline instead", func(t *testing.T) {
			_, err := run[LegacyDB](p, "adopt", file)
			require.ErrorContains(t, err, "already has migrations")
		})
	})
}

// mysqlDump is what mysqldump and mariadb-dump write for a table and a view over
// it: each is dropped first, and the view is a placeholder until the end.
const mysqlDump = "DROP TABLE IF EXISTS `named`;\n" +
	"/*!50001 DROP VIEW IF EXISTS `named`*/;\n" +
	"/*!50001 CREATE VIEW `named` AS SELECT \n 1 AS `id`*/;\n" +
	"DROP TABLE IF EXISTS `tbl_customer`;\n" +
	"CREATE TABLE `tbl_customer` (\n  `id` int NOT NULL AUTO_INCREMENT,\n  `full_name` varchar(40) NOT NULL,\n  PRIMARY KEY (`id`)\n);\n" +
	"/*!50001 DROP VIEW IF EXISTS `named`*/;\n" +
	"/*!50001 CREATE ALGORITHM=UNDEFINED */\n" +
	"/*!50001 VIEW `named` AS select `tbl_customer`.`id` AS `id` from `tbl_customer` */;\n"

// A MySQL dump drops each table before it makes it. Run by up on the database it
// came from, which status calls pending until baseline records it, that emptied
// every table (#469).
func TestAdoptKeepsTheRowsOfAMySQLDump(t *testing.T) {
	eachOf(t, []string{"mysql", "mariadb"}, func(t *testing.T, p *project) {
		file := filepath.Join(t.TempDir(), "schema.sql")
		require.NoError(t, os.WriteFile(file, []byte(mysqlDump), 0o644))

		out := must[LegacyDB](p, "adopt", file)
		require.Contains(t, out, "Left out 3 statements that drop")
		require.NotContains(t, p.read("versions/0001_baseline.up.sql"), "DROP TABLE")

		// A new database gets the table and the view over it.
		must[LegacyDB](p, "up")
		p.sql("INSERT INTO tbl_customer (full_name) VALUES ('Ada')")
		require.Equal(t, 1, scalar[int](p, "SELECT COUNT(*) FROM named"))

		// On a database that has the schema and no record of it, up stops at the
		// first table rather than drop it.
		p.sql("DELETE FROM ant_migrations")

		_, err := run[LegacyDB](p, "up")
		require.ErrorIs(t, err, migrate.ErrNotBaselined)
		require.Equal(t, 1, scalar[int](p, "SELECT COUNT(*) FROM tbl_customer"), "the rows stay")
	})
}

// Keeping an old folder: files from another tool work as they are, down files are
// ignored, and baseline marks them done, through the version the database has.
func TestAdoptingAnExistingMigrationFolder(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/000001_create.up.sql", "CREATE TABLE tbl_old (id int);")
		p.write("versions/000001_create.down.sql", "DROP TABLE tbl_old;")
		p.write("versions/000002_more.up.sql", "ALTER TABLE tbl_old ADD extra int;")
		p.sql("CREATE TABLE tbl_old (id int, extra int)")

		must[V1DB](p, "baseline", "000002")
		require.Contains(t, must[V1DB](p, "up"), "Nothing to apply")

		t.Run("new files continue the old numbering", func(t *testing.T) {
			must[V1DB](p, "diff", "--empty", "next")
			require.True(t, p.exists("versions/000003_next.up.sql"))
		})
	})
}

// A file that looks like a migration but cannot be read is an error. Skipping it
// would skip a schema change without a word.
func TestUnreadableFileName(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/add_things.sql", "SELECT 1;")
		_, err := run[V1DB](p, "up")
		require.ErrorContains(t, err, "cannot read a version from versions/add_things.sql")
	})
}

// A database adopted after more migrations were written has only some of them.
// baseline with no version recorded every one as applied, so up skipped those it
// never ran (#190). With more than one to record, it asks for the version.
func TestBaselineNeedsAVersionForMoreThanOne(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/0001_baseline.up.sql", "CREATE TABLE films (id int);")
		p.write("versions/0002_add_imdb.up.sql", "ALTER TABLE films ADD imdb text;")
		p.sql("CREATE TABLE films (id int)")

		_, err := run[V1DB](p, "baseline")
		require.ErrorIs(t, err, migrate.ErrBadMigration)

		require.ErrorContains(
			t,
			err,
			"baseline would record 0001_baseline, 0002_add_imdb as applied without running them",
		)

		require.ErrorContains(
			t,
			err,
			"baseline 0001 records only the first, baseline 0002 all of them",
		)

		require.Empty(
			t,
			p.columns("ant_migrations"),
			"nothing was recorded, nor made to record it in",
		)

		must[V1DB](p, "baseline", "0001")
		require.Contains(t, must[V1DB](p, "up"), "Applied 0002_add_imdb")
		require.Equal(t, []string{"id", "imdb"}, p.columns("films"))

		t.Run("one left to record needs no version", func(t *testing.T) {
			p.write("versions/0003_more.up.sql", "ALTER TABLE films ADD more int;")
			require.Contains(t, must[V1DB](p, "baseline"), "Recorded 0003_more as applied")
		})
	})
}

// A database that has the tables of the first migration and no history needs
// baseline. status said to run up instead, which stops at the first table, or
// drops it first in a file that says so and empties every table (#469).
func TestUpSendsAnExistingDatabaseToBaseline(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[V1DB](p, "diff", "start")
		must[V1DB](p, "up")
		p.sql("DELETE FROM ant_migrations")

		file := "versions/0001_start.up.sql"
		drop := "DROP TABLE accounts;\n"
		text := p.read(file)

		if head, rest, ok := strings.Cut(text, "CREATE TABLE"); ok {
			p.write(file, head+drop+"CREATE TABLE"+rest)
		}

		db := open[V1DB](p)
		require.NoError(t, db.Accounts.Insert(t.Context(), &V1Account{Name: "Ada"}))

		out := must[V1DB](p, "status")
		require.Contains(t, out, "baseline 0001")
		require.NotContains(t, out, "Apply with: up")

		_, err := run[V1DB](p, "status", "--check")
		require.ErrorIs(t, err, migrate.ErrNotBaselined)

		_, err = run[V1DB](p, "up")
		require.ErrorIs(t, err, migrate.ErrNotBaselined)
		require.ErrorContains(t, err, "accounts")
		require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM accounts"), "the rows stay")

		must[V1DB](p, "baseline", "0001")
		require.Contains(t, must[V1DB](p, "up"), "Nothing to apply")
		require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM accounts"))
	})
}

// A first migration that sets its own schema does not collide with a table of
// the same name in another schema, and does collide with one in its own (#628).
func TestUpChecksTablesInTheSchemaTheFileSets(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		defer func() {
			p.sql("DROP SCHEMA IF EXISTS app CASCADE")
			p.sql("DROP TABLE IF EXISTS public.widgets")
		}()

		p.sql("CREATE TABLE public.widgets (id int)")

		t.Run("a schema the file creates comes before public", func(t *testing.T) {
			p.write(
				"versions/0001_start.up.sql",
				"CREATE SCHEMA app;\nSET search_path = app, public;\n"+
					"CREATE TABLE widgets (id int);\n",
			)

			require.Contains(t, must[V1DB](p, "up"), "Applied 0001_start")
		})

		t.Run("a table in the first existing schema is refused", func(t *testing.T) {
			p.write(
				"versions/0001_start.up.sql",
				"CREATE SCHEMA app;\nSET search_path = app;\n"+
					"CREATE TABLE widgets (id int);\n",
			)

			p.sql("DELETE FROM ant_migrations")

			_, err := run[V1DB](p, "up")
			require.ErrorIs(t, err, migrate.ErrNotBaselined)
			require.ErrorContains(t, err, "widgets")
		})

		t.Run("a schema the file does not create falls through to public", func(t *testing.T) {
			p.sql("DROP SCHEMA app CASCADE")
			p.sql("DELETE FROM ant_migrations")

			p.write(
				"versions/0001_start.up.sql",
				"SET search_path = app, public;\nCREATE TABLE widgets (id int);\n",
			)

			_, err := run[V1DB](p, "up")
			require.ErrorIs(t, err, migrate.ErrNotBaselined)
			require.ErrorContains(t, err, "widgets")
		})

		t.Run("a missing user schema falls through to public", func(t *testing.T) {
			userSchema := scalar[int](
				p,
				"SELECT count(*) FROM pg_catalog.pg_namespace WHERE nspname = current_user",
			)

			if userSchema != 0 {
				t.Skip("the current user's schema exists")
			}

			p.sql("DELETE FROM ant_migrations")

			p.write(
				"versions/0001_start.up.sql",
				"SET search_path = \"$user\", public;\nCREATE TABLE widgets (id int);\n",
			)

			_, err := run[V1DB](p, "up")
			require.ErrorIs(t, err, migrate.ErrNotBaselined)
			require.ErrorContains(t, err, "widgets")
		})
	})
}

// migrate.Baseline is baseline for a program that has a context open, so one that
// starts on databases from before ant and on new ones needs nobody to run a command.
func TestBaselineAtStart(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/0001_films.up.sql", "CREATE TABLE films (id int);")
		p.write("versions/0002_add_imdb.up.sql", "ALTER TABLE films ADD imdb int;")

		ctx := t.Context()
		db := open[V1DB](p)

		start := func() error {
			err := migrate.Up(ctx, db, p.config)
			if errors.Is(err, migrate.ErrNotBaselined) {
				if err = migrate.Baseline(ctx, db, "0001", p.config); err == nil {
					err = migrate.Up(ctx, db, p.config)
				}
			}

			return err
		}

		p.sql("CREATE TABLE films (id int)")
		p.sql("INSERT INTO films (id) VALUES (1)")

		require.ErrorIs(t, migrate.Up(ctx, db, p.config), migrate.ErrNotBaselined)
		require.NoError(t, start())
		require.Equal(t, []string{"id", "imdb"}, p.columns("films"))
		require.Equal(t, 1, scalar[int](p, "SELECT COUNT(*) FROM films"), "the rows stay")

		t.Run("every later start does nothing", func(t *testing.T) {
			require.NoError(t, start())
			require.NoError(t, migrate.Baseline(ctx, db, "0001", p.config))
			require.Equal(t, 2, scalar[int](p, "SELECT COUNT(*) FROM ant_migrations"))
		})

		t.Run("an unknown version is an error", func(t *testing.T) {
			err := migrate.Baseline(ctx, db, "0009", p.config)
			require.ErrorIs(t, err, migrate.ErrBadMigration)
		})
	})
}
