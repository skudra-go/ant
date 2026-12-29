package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/schema"
	"github.com/skudra-go/ant/schema/schematest"
)

func migrations(t *testing.T) *schema.Dialect {
	t.Helper()

	m, err := schema.Of(Dialect)
	require.NoError(t, err)

	return m
}

// open opens an empty database file of the test's own, as ant asks SQLite to be
// opened.
func open(t *testing.T) *sql.DB {
	t.Helper()

	path := filepath.Join(t.TempDir(), "ant.db")

	db, err := sql.Open(
		"sqlite",
		"file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate",
	)
	require.NoError(t, err)

	t.Cleanup(func() { db.Close() })

	return db
}

// The inspector reads names, checks, collations, defaults, generated
// expressions and keys from the statement SQLite keeps, whichever way it was
// written: quoted any of SQLite's ways, with or without constraint names.
func TestParseTable(t *testing.T) {
	p := parseTable(`CREATE TABLE "a ""b""" (
		-- a comment, with a comma
		[id] INTEGER NOT NULL CONSTRAINT "pk" PRIMARY KEY AUTOINCREMENT,
		` + "`name`" + ` varchar (100) COLLATE nocase DEFAULT 'it''s, here',
		total integer GENERATED ALWAYS AS (qty * (price + 1)) STORED,
		at datetime DEFAULT (datetime('now')),
		n integer DEFAULT -1 CHECK (n > -10),
		parent integer REFERENCES "a ""b""" (id) ON DELETE CASCADE,
		/* block */ CONSTRAINT "u" UNIQUE (name COLLATE nocase, at DESC),
		CONSTRAINT "positive" CHECK ("n" >= 0 AND name <> ','),
		FOREIGN KEY (n) REFERENCES other ON UPDATE SET NULL DEFERRABLE INITIALLY DEFERRED
	) STRICT`)

	require.True(t, p.strict)
	require.Len(t, p.columns, 6)

	id := p.column("ID")
	require.Equal(t, "INTEGER", id.typ)
	require.True(t, id.identity)
	require.True(t, id.notNull)
	require.Equal(t, &parsedKey{name: "pk", columns: []string{"id"}}, p.primaryKey)

	name := p.column("name")
	require.Equal(t, "varchar (100)", name.typ)
	require.Equal(t, "nocase", name.collation)
	require.Equal(t, "'it''s, here'", name.def)

	require.Equal(t, "qty * (price + 1)", p.column("total").generated)
	require.Equal(t, "datetime('now')", p.column("at").def)
	require.Equal(t, "-1", p.column("n").def)

	require.Equal(
		t,
		[]parsedCheck{
			{expr: "n > -10"},
			{name: "positive", expr: `"n" >= 0 AND name <> ','`},
		},
		p.checks,
	)

	require.Equal(t, []*parsedKey{{name: "u", columns: []string{"name", "at"}}}, p.uniques)

	require.Equal(
		t,
		[]*parsedForeignKey{
			{
				columns:    []string{"parent"},
				refTable:   `a "b"`,
				refColumns: []string{"id"},
				onDelete:   "CASCADE",
			},
			{columns: []string{"n"}, refTable: "other", onUpdate: "SET NULL"},
		},
		p.keys,
	)
}

func TestParseIndex(t *testing.T) {
	i := parseIndex(
		`CREATE UNIQUE INDEX IF NOT EXISTS "i" ON "t" ("a", (lower("b")) DESC, c ASC) WHERE "a" > 0`,
	)

	require.True(t, i.unique)

	require.Equal(
		t,
		[]parsedPart{{column: "a"}, {expr: `lower("b")`, desc: true}, {column: "c"}},
		i.parts,
	)

	require.Equal(t, `"a" > 0`, i.where)
}

func TestInspectPrimaryKeyNullability(t *testing.T) {
	cases := []struct {
		name     string
		columns  string
		options  string
		nullable bool
		identity bool
	}{
		{name: "rowid with a unique index", columns: "id integer PRIMARY KEY, email text UNIQUE"},
		{name: "table-level desc", columns: "id INTEGER, PRIMARY KEY (id DESC)"},
		{name: "inline desc", columns: "id INTEGER PRIMARY KEY DESC", nullable: true},
		{name: "int", columns: "id INT PRIMARY KEY", nullable: true},
		{
			name:     "composite",
			columns:  "id INTEGER, other INTEGER, PRIMARY KEY (id, other)",
			nullable: true,
		},
		{name: "without rowid", columns: "id INTEGER PRIMARY KEY", options: " WITHOUT ROWID"},
		{name: "strict rowid", columns: "id INTEGER PRIMARY KEY", options: " STRICT"},
		{name: "strict inline desc", columns: "id INTEGER PRIMARY KEY DESC", options: " STRICT"},
		{name: "autoincrement", columns: "id INTEGER PRIMARY KEY AUTOINCREMENT", identity: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := migrations(t)
			db := open(t)
			ctx := t.Context()

			const name = `customer's "table".name ?`

			_, err := db.ExecContext(
				ctx,
				"CREATE TABLE "+d.Quote(name)+" ("+tc.columns+")"+tc.options,
			)
			require.NoError(t, err)

			live, err := d.Inspector.Inspect(ctx, d, db, nil)
			require.NoError(t, err)

			table := live.Table(schema.Ref{Name: name})
			require.NotNil(t, table)

			id := table.Column("id")
			require.NotNil(t, id)
			require.Equal(t, tc.nullable, id.Nullable)
			require.Equal(t, tc.identity, id.Identity)
		})
	}
}

func TestInspectPrimaryKeyNullabilityWithTempTable(t *testing.T) {
	cases := []struct {
		name     string
		mainKey  string
		tempKey  string
		nullable bool
	}{
		{
			name:     "temp rowid over main inline desc",
			mainKey:  "INTEGER PRIMARY KEY DESC",
			tempKey:  "INTEGER PRIMARY KEY",
			nullable: true,
		},
		{
			name:    "temp inline desc over main rowid",
			mainKey: "INTEGER PRIMARY KEY",
			tempKey: "INTEGER PRIMARY KEY DESC",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := migrations(t)
			ctx := t.Context()

			conn, err := open(t).Conn(ctx)
			require.NoError(t, err)

			defer conn.Close()

			_, err = conn.ExecContext(ctx, "CREATE TABLE main.customers (id "+tc.mainKey+")")
			require.NoError(t, err)

			_, err = conn.ExecContext(ctx, "CREATE TEMP TABLE customers (id "+tc.tempKey+")")
			require.NoError(t, err)

			live, err := d.Inspector.Inspect(ctx, d, conn, nil)
			require.NoError(t, err)

			table := live.Table(schema.Ref{Name: "customers"})
			require.NotNil(t, table)

			id := table.Column("id")
			require.NotNil(t, id)
			require.Equal(t, tc.nullable, id.Nullable)
		})
	}
}

func TestInspectColumnsWithTempTable(t *testing.T) {
	d := migrations(t)
	ctx := t.Context()

	conn, err := open(t).Conn(ctx)
	require.NoError(t, err)

	defer conn.Close()

	for _, statement := range []string{
		"CREATE TABLE main.customers (id INTEGER PRIMARY KEY)",
		"CREATE TABLE main.orders (customer_id INTEGER REFERENCES customers)",
		"CREATE TEMP TABLE customers (temp_id INTEGER PRIMARY KEY)",
	} {
		_, err := conn.ExecContext(ctx, statement)
		require.NoError(t, err)
	}

	live, err := d.Inspector.Inspect(ctx, d, conn, nil)
	require.NoError(t, err)

	t.Run("table columns", func(t *testing.T) {
		customers := live.Table(schema.Ref{Name: "customers"})
		require.NotNil(t, customers)
		require.Len(t, customers.Columns, 1)
		require.Equal(t, "id", customers.Columns[0].Name)
	})

	t.Run("relation columns", func(t *testing.T) {
		ref := schema.Ref{Name: "customers"}
		columns, found, err := d.Inspector.RelationColumns(ctx, d, conn, ref)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, []string{"id"}, columns)
	})

	t.Run("foreign key", func(t *testing.T) {
		orders := live.Table(schema.Ref{Name: "orders"})
		require.NotNil(t, orders)
		require.Len(t, orders.ForeignKeys, 1)
		require.Equal(t, []string{"id"}, orders.ForeignKeys[0].RefColumns)
	})
}

// A trigger's body holds semicolons that do not end it, and a CASE in it ends
// with END too.
func TestSplit(t *testing.T) {
	script := `CREATE TABLE t (x text DEFAULT ';');
-- a comment;
CREATE TRIGGER t_check AFTER INSERT ON t BEGIN
	UPDATE t SET x = CASE WHEN x = 'a;' THEN 'b' ELSE x END;
	SELECT 1;
END;
/* ; */ INSERT INTO "t;" VALUES ('it''s;');
BEGIN;
COMMIT`

	got := migrations(t).Runner.Split(nil, script)

	require.Equal(
		t,
		[]string{
			`CREATE TABLE t (x text DEFAULT ';')`,
			"-- a comment;\nCREATE TRIGGER t_check AFTER INSERT ON t BEGIN\n\tUPDATE t SET x = CASE WHEN x = 'a;' THEN 'b' ELSE x END;\n\tSELECT 1;\nEND",
			`/* ; */ INSERT INTO "t;" VALUES ('it''s;')`,
			"BEGIN",
			"COMMIT",
		},
		got,
	)
}

// people is a table whose id the database generates, with an index, and pets
// refer to it.
func people(d *schema.Dialect, age string) *schema.Schema {
	return &schema.Schema{
		Tables: []*schema.Table{
			{
				Name: "people",
				Columns: []*schema.Column{
					{Name: "id", Type: "integer", Identity: true},
					{Name: "name", Type: "text"},
					{Name: "age", Type: age},
				},
				PrimaryKey: &schema.Key{
					Name:    schema.PrimaryKeyName(d, "people"),
					Columns: []string{"id"},
				},
				Indexes: []*schema.Index{
					{
						Name:  schema.IndexName(d, "people", "name"),
						Parts: []schema.IndexPart{{Column: "name"}},
					},
				},
			},
			{
				Name: "pets",
				Columns: []*schema.Column{
					{Name: "id", Type: "integer"},
					{Name: "owner_id", Type: "integer"},
				},
				PrimaryKey: &schema.Key{
					Name:    schema.PrimaryKeyName(d, "pets"),
					Columns: []string{"id"},
				},
				ForeignKeys: []*schema.ForeignKey{{
					Name:       schema.ForeignKeyName(d, "pets", "owner_id"),
					Columns:    []string{"owner_id"},
					RefTable:   "people",
					RefColumns: []string{"id"},
					OnDelete:   "CASCADE",
				}},
			},
		},
	}
}

func script(t *testing.T, d *schema.Dialect, from, to *schema.Schema) string {
	t.Helper()

	plan, err := schema.Diff(from, to)
	require.NoError(t, err)

	schema.Backfill(d, plan)

	out, err := schema.Script(d, plan)
	require.NoError(t, err)

	return out
}

// A change ALTER TABLE cannot make rebuilds the table, in SQLite's order, with
// the link to why, and the file asks for foreign keys to be checked at the end.
func TestRebuildScript(t *testing.T) {
	d := migrations(t)

	out := script(t, d, people(d, "text"), people(d, "integer"))

	require.Contains(t, out, schema.DeferForeignKeys+"\n")
	require.NotContains(t, out, schema.NoTransaction)
	require.Contains(t, out, "https://www.sqlite.org/lang_altertable.html#otheralter")

	order := []string{
		`CREATE TABLE "ant_new_people" (`,
		`"id" integer NOT NULL CONSTRAINT "people_pkey" PRIMARY KEY AUTOINCREMENT`,
		`INSERT INTO "ant_new_people" ("id", "name", "age") SELECT "id", "name", "age" FROM "people";`,
		`UPDATE sqlite_sequence SET seq = max(seq, coalesce((SELECT seq FROM sqlite_sequence WHERE name = 'people'), 0)) WHERE name = 'ant_new_people';`,
		`DROP TABLE "people";`,
		"PRAGMA legacy_alter_table = ON;",
		`ALTER TABLE "ant_new_people" RENAME TO "people";`,
		"PRAGMA legacy_alter_table = OFF;",
		`CREATE INDEX "people_name_idx" ON "people" ("name");`,
	}

	at := 0

	for _, want := range order {
		i := strings.Index(out[at:], want)
		require.GreaterOrEqual(t, i, 0, "%q is missing, or out of order, in:\n%s", want, out)

		at += i + len(want)
	}
}

// What ALTER TABLE can make is made in place, with no rebuild and no deferred
// foreign keys.
func TestInPlace(t *testing.T) {
	d := migrations(t)

	base := func() *schema.Schema { return people(d, "integer") }

	t.Run("a nullable column", func(t *testing.T) {
		to := base()
		to.Tables[0].Columns = append(
			to.Tables[0].Columns,
			&schema.Column{Name: "nick", Type: "text", Nullable: true},
		)

		out := script(t, d, base(), to)
		require.Contains(t, out, `ALTER TABLE "people" ADD COLUMN "nick" text;`)
		require.NotContains(t, out, "ant_new_")
		require.NotContains(t, out, schema.DeferForeignKeys)
	})

	t.Run("a column with a literal default", func(t *testing.T) {
		to := base()
		to.Tables[0].Columns = append(
			to.Tables[0].Columns,
			&schema.Column{Name: "rank", Type: "integer", Default: "-1"},
		)

		require.Contains(
			t,
			script(t, d, base(), to),
			`ALTER TABLE "people" ADD COLUMN "rank" integer NOT NULL DEFAULT -1;`,
		)
	})

	t.Run(
		"a required column is a rebuild, to fill it without keeping a default",
		func(t *testing.T) {
			to := base()
			to.Tables[0].Columns = append(
				to.Tables[0].Columns,
				&schema.Column{Name: "rank", Type: "integer"},
			)

			out := script(t, d, base(), to)
			require.Contains(
				t,
				out,
				`INSERT INTO "ant_new_people" ("id", "name", "age", "rank") SELECT "id", "name", "age", 0 FROM "people";`,
			)
		},
	)

	t.Run("a column with an expression default is a rebuild", func(t *testing.T) {
		to := base()
		to.Tables[0].Columns = append(
			to.Tables[0].Columns,
			&schema.Column{Name: "at", Type: "datetime", Default: "datetime('now')"},
		)

		out := script(t, d, base(), to)
		require.Contains(t, out, `"at" datetime NOT NULL DEFAULT (datetime('now'))`)
		require.Contains(t, out, "ant_new_people")
	})

	t.Run("a column nothing else names is dropped", func(t *testing.T) {
		to := base()
		to.Tables[0].Columns = to.Tables[0].Columns[:2]

		out := script(t, d, base(), to)
		require.Contains(t, out, `ALTER TABLE "people" DROP COLUMN "age";`)
		require.NotContains(t, out, "ant_new_")
	})

	t.Run("an indexed column is dropped by a rebuild", func(t *testing.T) {
		to := base()
		to.Tables[0].Columns = []*schema.Column{to.Tables[0].Columns[0], to.Tables[0].Columns[2]}
		to.Tables[0].Indexes = nil

		out := script(t, d, base(), to)
		require.NotContains(t, out, "DROP COLUMN")

		require.Contains(
			t,
			out,
			`INSERT INTO "ant_new_people" ("id", "age") SELECT "id", "age" FROM "people";`,
		)
	})

	t.Run("an index is renamed by making it again", func(t *testing.T) {
		to := base()
		to.Tables[0].Indexes[0] = &schema.Index{
			Name:  "by_name",
			Parts: []schema.IndexPart{{Column: "name"}},
		}

		plan, err := schema.Diff(base(), to)
		require.NoError(t, err)

		statements, err := schema.Statements(d, plan)
		require.NoError(t, err)

		require.Equal(
			t,
			[]string{
				`DROP INDEX "people_name_idx"`,
				`CREATE INDEX "by_name" ON "people" ("name")`,
			},
			statements,
		)
	})

	t.Run("a concurrent index is built in the file's transaction", func(t *testing.T) {
		to := base()
		to.Tables[0].Indexes = append(to.Tables[0].Indexes, &schema.Index{
			Name:       "by_age",
			Parts:      []schema.IndexPart{{Column: "age"}},
			Concurrent: true,
		})

		require.NotContains(t, script(t, d, base(), to), schema.NoTransaction)
	})
}

// A table others refer to is dropped with the checks deferred, and its
// foreign keys go with it rather than by a rebuild.
func TestDropReferencedTable(t *testing.T) {
	d := migrations(t)

	out := script(t, d, people(d, "integer"), &schema.Schema{})
	require.Contains(t, out, schema.DeferForeignKeys)
	require.NotContains(t, out, "ant_new_")
	require.Contains(t, out, `DROP TABLE "people";`)
	require.Contains(t, out, `DROP TABLE "pets";`)
}

// What SQLite does not have is refused, rather than written as SQL it would
// misread.
func TestRefuses(t *testing.T) {
	d := migrations(t)

	for name, change := range map[string]schema.Change{
		"a schema": schema.CreateSchema{Name: "audit"},
		"a table in a schema": schema.CreateTable{
			Table: &schema.Table{
				Schema:  "audit",
				Name:    "log",
				Columns: []*schema.Column{{Name: "id", Type: "integer"}},
			},
		},
		"an identity that is not the primary key": schema.CreateTable{
			Table: &schema.Table{
				Name:    "log",
				Columns: []*schema.Column{{Name: "id", Type: "integer", Identity: true}},
			},
		},
		"an identity that is not an integer": schema.CreateTable{
			Table: &schema.Table{
				Name:       "log",
				Columns:    []*schema.Column{{Name: "id", Type: "bigint", Identity: true}},
				PrimaryKey: &schema.Key{Name: "log_pkey", Columns: []string{"id"}},
			},
		},
		"an index method": schema.CreateIndex{
			Table: schema.Ref{Name: "t"},
			Index: &schema.Index{
				Name:   "i",
				Method: "gin",
				Parts:  []schema.IndexPart{{Column: "a"}},
			},
		},
		"an index's NULLS order": schema.CreateIndex{
			Table: schema.Ref{Name: "t"},
			Index: &schema.Index{
				Name:  "i",
				Parts: []schema.IndexPart{{Column: "a", Nulls: "first"}},
			},
		},
		"a column change outside a rebuild": schema.AlterColumn{
			Table: schema.Ref{Name: "t"},
			From:  &schema.Column{Name: "a", Type: "text"},
			To:    &schema.Column{Name: "a", Type: "integer"},
		},
		"a sequence": schema.CreateSequence{Sequence: &schema.Sequence{Name: "s"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := d.Statements(change)
			require.Error(t, err)
		})
	}
}

// A rebuild keeps the rows of the tables that refer to the rebuilt one, which
// ON DELETE CASCADE would delete if foreign keys were on as the old table is
// dropped; it keeps a view that reads the table; and AUTOINCREMENT goes on
// from the old table's highest value, not from its highest row.
func TestRebuildKeepsRows(t *testing.T) {
	d := migrations(t)
	db := open(t)
	ctx := t.Context()

	require.NoError(t, schematest.Apply(ctx, d, db, script(t, d, nil, people(d, "text"))))

	for _, statement := range []string{
		`INSERT INTO people (name, age) VALUES ('Ann', '30'), ('Bob', '40'), ('Cid', '50')`,
		`INSERT INTO pets (id, owner_id) VALUES (1, 1), (2, 2)`,
		`DELETE FROM people WHERE id = 3`,
		`CREATE VIEW grown AS SELECT name FROM people WHERE age >= 18`,
	} {
		_, err := db.ExecContext(ctx, statement)
		require.NoError(t, err)
	}

	require.NoError(
		t,
		schematest.Apply(ctx, d, db, script(t, d, people(d, "text"), people(d, "integer"))),
	)

	var pets, grown int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM pets").Scan(&pets))
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM grown").Scan(&grown))
	require.Equal(t, 2, pets)
	require.Equal(t, 2, grown)

	var id int64
	require.NoError(
		t,
		db.QueryRowContext(ctx, "INSERT INTO people (name, age) VALUES ('Dee', 20) RETURNING id").
			Scan(&id),
	)

	require.Equal(t, int64(4), id)

	var on bool
	require.NoError(t, db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on))
	require.True(t, on, "foreign keys are on again after the file")

	_, err := db.ExecContext(ctx, "INSERT INTO pets (id, owner_id) VALUES (3, 99)")
	require.Error(t, err, "the rebuilt table still enforces its foreign key")
}

// A file that leaves a row pointing at nothing fails before it commits, though
// its foreign keys were off while it ran.
func TestDeferredForeignKeysAreChecked(t *testing.T) {
	d := migrations(t)
	db := open(t)
	ctx := t.Context()

	require.NoError(t, schematest.Apply(ctx, d, db, script(t, d, nil, people(d, "text"))))

	err := schematest.Apply(
		ctx,
		d,
		db,
		schema.DeferForeignKeys+"\nINSERT INTO pets (id, owner_id) VALUES (1, 42);",
	)
	require.ErrorContains(t, err, "points at no row of people")

	var pets int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM pets").Scan(&pets))
	require.Zero(t, pets, "the file was rolled back")
}

// Wipe drops the tables that refer to others first, so that dropping one never
// fails on a row that still refers to it, and drops views and triggers too.
func TestWipe(t *testing.T) {
	d := migrations(t)
	db := open(t)
	ctx := t.Context()

	require.NoError(t, schematest.Apply(ctx, d, db, script(t, d, nil, people(d, "text"))))

	for _, statement := range []string{
		`INSERT INTO people (name, age) VALUES ('Ann', '30')`,
		`INSERT INTO pets (id, owner_id) VALUES (1, 1)`,
		`CREATE VIEW names AS SELECT name FROM people`,
		`CREATE TRIGGER on_pet AFTER INSERT ON pets BEGIN SELECT 1; END`,
	} {
		_, err := db.ExecContext(ctx, statement)
		require.NoError(t, err)
	}

	statements, err := d.Runner.Wipe(ctx, d, db, []string{""})
	require.NoError(t, err)

	require.Less(
		t,
		index(statements, `DROP TABLE IF EXISTS "pets"`),
		index(statements, `DROP TABLE IF EXISTS "people"`),
	)

	for _, statement := range statements {
		_, err := db.ExecContext(ctx, statement)
		require.NoError(t, err, statement)
	}

	objects, err := listObjects(ctx, db)
	require.NoError(t, err)
	require.Empty(t, objects)

	t.Run("but the lock's table, whose lease a reset holds", func(t *testing.T) {
		conn, err := db.Conn(ctx)
		require.NoError(t, err)

		defer conn.Close()

		release, err := d.Runner.Lock(ctx, d, conn, "reset")
		require.NoError(t, err)

		statements, err := d.Runner.Wipe(ctx, d, conn, []string{""})
		require.NoError(t, err)
		require.Empty(t, statements)
		require.NoError(t, release(ctx))
	})
}

func index(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}

	return -1
}

func TestChildrenFirst(t *testing.T) {
	order, circle := childrenFirst(
		[]string{"a", "b", "c"},
		map[string][]string{"c": {"b"}, "b": {"a"}},
	)
	require.Equal(t, []string{"c", "b", "a"}, order)
	require.False(t, circle)

	_, circle = childrenFirst([]string{"a", "b"}, map[string][]string{"a": {"b"}, "b": {"a"}})
	require.True(t, circle)
}

// A lease that has run out, as a migrator that died leaves it, is taken; the
// lock's table is not one of the database's tables to drift; and the lock is
// free again once released.
func TestLockLease(t *testing.T) {
	d := migrations(t)
	db := open(t)
	ctx := t.Context()

	conn, err := db.Conn(ctx)
	require.NoError(t, err)

	defer conn.Close()

	release, err := d.Runner.Lock(ctx, d, conn, "x")
	require.NoError(t, err)
	require.NoError(t, release(ctx))

	_, err = db.ExecContext(
		ctx,
		`INSERT INTO ant_migration_lock (name, owner, expires_at) VALUES ('x', 'dead', unixepoch() - 1)`,
	)
	require.NoError(t, err)

	// Half of what a lease lasts, as a loaded machine may take seconds for this.
	waiting, cancel := context.WithTimeout(ctx, lease/2)
	defer cancel()

	release, err = d.Runner.Lock(waiting, d, conn, "x")
	require.NoError(t, err, "a lease that ran out is taken")
	require.NoError(t, release(ctx))

	live, err := d.Inspector.Inspect(ctx, d, db, nil)
	require.NoError(t, err)
	require.Nil(t, live.Table(schema.Ref{Name: lockTable}))
}

// A migration holds SQLite's write lock while its transaction is open, which can
// be longer than busy_timeout. Another migrator waits for it all the same, until
// its context ends (#736).
func TestLockWaitsForAWriter(t *testing.T) {
	d := migrations(t)
	ctx := t.Context()

	// Without a busy_timeout, SQLite says at once that the database is locked.
	db, err := sql.Open(
		"sqlite",
		"file:"+filepath.Join(t.TempDir(), "ant.db")+
			"?_pragma=foreign_keys(1)&_pragma=busy_timeout(0)&_txlock=immediate",
	)
	require.NoError(t, err)

	defer db.Close()

	first, err := db.Conn(ctx)
	require.NoError(t, err)

	defer first.Close()

	// Its release can meet a try of the second one.
	_, err = first.ExecContext(ctx, "PRAGMA busy_timeout = 5000")
	require.NoError(t, err)

	second, err := db.Conn(ctx)
	require.NoError(t, err)

	defer second.Close()

	releaseFirst, err := d.Runner.Lock(ctx, d, first, "x")
	require.NoError(t, err)

	tx, err := first.BeginTx(ctx, nil)
	require.NoError(t, err)

	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, "CREATE TABLE made (id integer)")
	require.NoError(t, err)

	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()

	_, err = d.Runner.Lock(short, d, second, "x")
	require.ErrorIs(t, err, context.DeadlineExceeded)

	type result struct {
		release func(context.Context) error
		err     error
	}

	taken := make(chan result, 1)

	go func() {
		release, err := d.Runner.Lock(ctx, d, second, "x")
		taken <- result{release, err}
	}()

	select {
	case r := <-taken:
		t.Fatalf("the lock was not waited for: %v", r.err)
	case <-time.After(2 * lockPoll):
	}

	require.NoError(t, tx.Commit())
	require.NoError(t, releaseFirst(ctx))

	r := <-taken
	require.NoError(t, r.err)
	require.NoError(t, r.release(ctx))
}
