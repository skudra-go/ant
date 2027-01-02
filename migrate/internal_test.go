package migrate

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/schema"
)

func TestCompareVersions(t *testing.T) {
	require.Negative(t, compareVersions("9", "10"), "numbers, not text")
	require.Negative(t, compareVersions("0009", "10"), "whatever the padding")
	require.Zero(t, compareVersions("0010", "10"))
	require.Negative(t, compareVersions("20261030000000", "20261031000000"))

	require.Negative(
		t,
		compareVersions("99999999999999999999999", "100000000000000000000000"),
		"beyond int64",
	)

	require.Negative(t, compareVersions("a", "b"), "text if not numbers")
}

func TestParseFile(t *testing.T) {
	for file, want := range map[string][2]string{
		"0001_create_users.up.sql":   {"0001", "create_users"},
		"000001_create_users.up.sql": {"000001", "create_users"},
		"1_create_users.sql":         {"1", "create_users"},
		"20261031120501_add-bio.sql": {"20261031120501", "add-bio"},
		"0002-add_bio.sql":           {"0002", "add_bio"},
		"V3__add_bio.sql":            {"3", "add_bio"},
	} {
		version, name, ok := parseFile(file)
		require.True(t, ok, file)
		require.Equal(t, want, [2]string{version, name}, file)
	}

	_, _, ok := parseFile("add_bio.sql")
	require.False(t, ok)
}

func TestNextVersion(t *testing.T) {
	require.Equal(t, "0001", nextVersion(nil))
	require.Equal(t, "0010", nextVersion([]Migration{{Version: "0002"}, {Version: "0009"}}))
	require.Equal(t, "000003", nextVersion([]Migration{{Version: "000002"}}), "keeps the padding")
	require.Equal(t, "10000", nextVersion([]Migration{{Version: "9999"}}))
	require.Equal(t, "0004", nextVersion([]Migration{{Version: "0003"}, {Version: "beta"}}))
}

func TestSlug(t *testing.T) {
	require.Equal(t, "add_user_bio", slug("Add User-Bio!"))
	require.Equal(t, "", slug("..."))
}

func TestChecksumIgnoresLineEndings(t *testing.T) {
	a := Migration{SQL: "SELECT 1;\nSELECT 2;\n"}
	b := Migration{SQL: "SELECT 1;\r\nSELECT 2;\r\n"}
	require.Equal(t, a.Checksum(), b.Checksum())
	require.NotEqual(t, a.Checksum(), Migration{SQL: "SELECT 3;\n"}.Checksum())
}

func TestDirectives(t *testing.T) {
	m := Migration{
		SQL: "-- a comment\n\n-- ant:no-transaction\n-- ant:replaces 0009\nSELECT 1;\n-- ant:ignored after code\n",
	}
	require.NoError(t, m.readDirectives())
	require.True(t, m.noTransaction)
	require.Equal(t, "0009", m.replaces)

	bad := Migration{Version: "1", Name: "x", SQL: "-- ant:replaces\nSELECT 1;"}
	require.ErrorIs(t, bad.readDirectives(), ErrBadMigration)
}

func TestWithoutMetaCommands(t *testing.T) {
	require.Equal(
		t,
		"SELECT 1;\n'\\keep';\n",
		withoutMetaCommands("\\restrict x\nSELECT 1;\n'\\keep';\n\\unrestrict x\n"),
	)
}

// A dump that drops what it makes would empty the tables of a database that
// already has the schema, so the baseline goes without those statements (#469).
func TestWithoutDrops(t *testing.T) {
	for name, c := range map[string]struct {
		dialect dialect.Dialect
		text    string
		want    string
		removed int
	}{
		"mysqldump": {
			mysql.Dialect,
			"--\n-- Temporary view structure for view `v`\n--\n\n" +
				"DROP TABLE IF EXISTS `v`;\n/*!50001 DROP VIEW IF EXISTS `v`*/;\n" +
				"/*!50001 CREATE VIEW `v` AS SELECT \n 1 AS `id`*/;\n" +
				"DROP TABLE IF EXISTS `customers`;\nCREATE TABLE `customers` (`id` int);\n" +
				"/*!50003 DROP FUNCTION IF EXISTS `f` */;\n" +
				"/*!50001 DROP VIEW IF EXISTS `v`*/;\n" +
				"/*!50001 CREATE ALGORITHM=UNDEFINED */\n/*!50001 VIEW `v` AS select 1 AS `id` */;\n",
			"--\n-- Temporary view structure for view `v`\n--\n\n" +
				"/*!50001 CREATE VIEW `v` AS SELECT \n 1 AS `id`*/;\n" +
				"CREATE TABLE `customers` (`id` int);\n" +
				"/*!50003 DROP FUNCTION IF EXISTS `f` */;\n" +
				"/*!50001 DROP VIEW IF EXISTS `v`*/;\n" +
				"/*!50001 CREATE ALGORITHM=UNDEFINED */\n/*!50001 VIEW `v` AS select 1 AS `id` */;\n",
			3,
		},
		"several lines, a string and a comment": {
			mysql.Dialect,
			"SELECT 'DROP TABLE x';\n-- dropped together\nDROP TABLE IF EXISTS `a`,\n  `b`;\n" +
				"/* old */ DROP TABLE c;\n/*!50001 DROP TABLE d*/;\nSELECT 1;\n",
			"SELECT 'DROP TABLE x';\n-- dropped together\nSELECT 1;\n",
			3,
		},
		"mariadb-dump": {
			mysql.MariaDB,
			"/*M!999999\\- enable the sandbox mode */ \n-- MariaDB dump\n\n" +
				"DROP TABLE IF EXISTS `a`;\nCREATE TABLE `a` (`id` int);\n/*M!100100 DROP TABLE b*/;\n",
			"CREATE TABLE `a` (`id` int);\n",
			2,
		},
		"a routine's body": {
			mysql.Dialect,
			"CREATE PROCEDURE p()\nBEGIN\n  DROP TABLE IF EXISTS scratch;\nEND;\n",
			"CREATE PROCEDURE p()\nBEGIN\n  DROP TABLE IF EXISTS scratch;\nEND;\n",
			0,
		},
		"pg_dump --clean --if-exists": {
			postgres.Dialect,
			"DROP VIEW IF EXISTS public.v;\nDROP TABLE IF EXISTS public.a;\nCREATE TABLE public.a (id int);\n",
			"CREATE TABLE public.a (id int);\n",
			2,
		},
		"SQL Server with GO": {
			sqlserver.Dialect,
			"DROP TABLE [dbo].[a]\nGO\nCREATE TABLE [dbo].[a] (id int)\nGO\n",
			"GO\nCREATE TABLE [dbo].[a] (id int)\nGO\n",
			1,
		},
		"SQLite, CRLF": {
			sqlite.Dialect,
			"DROP TABLE a;\r\nCREATE TABLE a (id int);\r\n",
			"CREATE TABLE a (id int);\r\n",
			1,
		},
		"a comment that never ends": {
			postgres.Dialect,
			"SELECT 1;\n/* DROP TABLE a;",
			"SELECT 1;\n/* DROP TABLE a;",
			0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, err := schema.Of(c.dialect)
			require.NoError(t, err)

			got, removed := withoutDrops(d, c.text)
			require.Equal(t, c.want, got)
			require.Equal(t, c.removed, removed)
		})
	}
}

// A statement about roles goes whole when it spans lines.
func TestWithoutRolesOverLines(t *testing.T) {
	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	got, removed := withoutRoles(
		d,
		"CREATE TABLE a (id int);\nGRANT SELECT,\n  INSERT ON a\n  TO reader;\nALTER TABLE a\n  OWNER TO admin;\n",
	)
	require.Equal(t, "CREATE TABLE a (id int);\n", got)
	require.Equal(t, 2, removed)
}

// In a terminal, diff asks about each possible rename, and a yes keeps the data.
func TestRenamePrompt(t *testing.T) {
	old := &schema.Schema{
		Tables: []*schema.Table{{
			Name: "users",
			Columns: []*schema.Column{
				{Name: "bio", Type: "text"}, {Name: "age", Type: "bigint"},
			},
		}},
	}

	target := &schema.Schema{
		Tables: []*schema.Table{{
			Name: "users",
			Columns: []*schema.Column{
				{Name: "about", Type: "text"}, {Name: "years", Type: "bigint"},
			},
		}},
	}

	data, err := old.Encode()
	require.NoError(t, err)
	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	store := &memoryStore{snapshot: data}

	var (
		asked []string
		out   bytes.Buffer
	)

	config := Config{Source: store, Out: &out}.resolve(d.Name)
	tool := &tool{
		d:      d,
		config: config,
		source: store,
		models: func() (*schema.Schema, error) { return target.Clone(), nil },
		ask: func(question string) bool {
			asked = append(asked, question)

			return strings.Contains(question, "bio") // yes for bio, no for age
		},
	}
	require.NoError(t, tool.diff(t.Context(), "tidy", nil, false, false))

	require.Len(t, asked, 2)
	require.Contains(t, asked[0], "column users.")

	text := store.saved[0].SQL
	require.Contains(t, text, `RENAME COLUMN "bio" TO "about"`)
	require.Contains(t, text, `DROP COLUMN "age"`, "a no leaves the drop, and its warning")
	require.Contains(t, text, `RENAME COLUMN "age" TO "years"`, "as a suggestion in a comment")
}

func TestDriftMessagesUseTheSingular(t *testing.T) {
	require.Equal(
		t,
		"1 migration is pending, so the database is expected to differ. Run up first.",
		pendingNote(1),
	)

	require.Equal(
		t,
		"2 migrations are pending, so the database is expected to differ. Run up first.",
		pendingNote(2),
	)

	require.Equal(t, "1 difference", driftNote(1))
	require.Equal(t, "2 differences", driftNote(2))
}

func TestCheckNamesBothCausesWhenSnapshotIsBehind(t *testing.T) {
	snap := &schema.Schema{Latest: "0009_foo"}

	data, err := snap.Encode()
	require.NoError(t, err)

	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	store := &memoryStore{
		snapshot: data,
		saved: []Migration{
			{
				Version: "0009",
				Name:    "foo",
				File:    "0009_foo.up.sql",
				SQL:     "SELECT 1;",
			},
			{
				Version: "0010",
				Name:    "hand",
				File:    "0010_hand.up.sql",
				SQL:     "SELECT 1;",
			},
		},
	}

	tool := &tool{d: d, source: store}

	c, err := tool.drafts(t.Context())
	require.NoError(t, err)

	err = tool.inStep(t.Context(), c)
	require.ErrorIs(t, err, ErrStaleSnapshot)

	require.Contains(
		t,
		err.Error(),
		"If a file was added by hand, start it with diff --empty <name>",
	)

	require.Contains(t, err.Error(), "if a merge added it, renumber if needed, then run snapshot")
}

type memoryStore struct {
	saved    []Migration
	snapshot []byte
}

func (m *memoryStore) List(context.Context) ([]Migration, error) { return m.saved, nil }
func (m *memoryStore) Snapshot(context.Context) ([]byte, error)  { return m.snapshot, nil }
func (m *memoryStore) Save(_ context.Context, migration Migration) error {
	m.saved = append(m.saved, migration)

	return nil
}
func (m *memoryStore) Remove(context.Context, Migration) error { return nil }
func (m *memoryStore) SaveSnapshot(_ context.Context, data []byte) error {
	m.snapshot = data

	return nil
}

type recordingExecer struct {
	queries []string
}

func (r *recordingExecer) ExecContext(
	_ context.Context,
	query string,
	_ ...any,
) (sql.Result, error) {
	r.queries = append(r.queries, query)

	return nil, nil
}

// A migration saved with a UTF-8 byte order mark runs without the mark while
// keeping its checksum on the file as read (#642).
func TestMigrationUTF8BOM(t *testing.T) {
	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	plain := "-- ant:no-transaction\nCREATE TABLE users (id int);\n"
	files := fstest.MapFS{
		"versions/0001_init.up.sql": {Data: []byte(utf8BOM + plain)},
		"code/views.sql":            {Data: []byte(utf8BOM + "CREATE VIEW v AS SELECT 1;\n")},
	}

	listed, err := FS(files).List(t.Context())
	require.NoError(t, err)
	require.Len(t, listed, 2)

	var versioned, repeatable Migration

	for _, m := range listed {
		if m.Kind == Versioned {
			versioned = m
		} else {
			repeatable = m
		}
	}

	require.Equal(t, Migration{SQL: utf8BOM + plain}.Checksum(), versioned.Checksum())
	require.NotEqual(t, Migration{SQL: plain}.Checksum(), versioned.Checksum())

	require.NoError(t, versioned.readDirectives())
	require.True(t, versioned.noTransaction)

	var rec recordingExecer

	eng := &engine{d: d}
	require.NoError(t, eng.statements(t.Context(), &rec, versioned))
	require.NoError(t, eng.statements(t.Context(), &rec, repeatable))
	require.Len(t, rec.queries, 2)

	for _, q := range rec.queries {
		require.False(t, strings.HasPrefix(q, utf8BOM), "statement kept BOM: %q", q)
	}

	txMigration := Migration{
		Version: "0002",
		Name:    "tx",
		SQL:     utf8BOM + "BEGIN;\nSELECT 1;\nCOMMIT;\n",
	}
	require.ErrorIs(t, txMigration.checkBody(d), ErrBadMigration)
}

// adopt strips a UTF-8 BOM from a schema dump and refuses UTF-16 dumps with a
// clear message (#642).
func TestAdoptDumpEncoding(t *testing.T) {
	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	dir := t.TempDir()
	utf8File := filepath.Join(dir, "schema.sql")
	require.NoError(
		t,
		os.WriteFile(utf8File, []byte(utf8BOM+"CREATE TABLE users (id int);\n"), 0o644),
	)

	store := &memoryStore{}

	var out bytes.Buffer

	config := Config{Source: store, Out: &out}.resolve(d.Name)
	tl := &tool{
		d:      d,
		config: config,
		source: store,
		models: func() (*schema.Schema, error) { return &schema.Schema{}, nil },
	}

	require.NoError(t, tl.adopt(t.Context(), utf8File, "baseline"))
	require.Len(t, store.saved, 1)
	require.NotContains(t, store.saved[0].SQL, utf8BOM)
	require.Contains(t, store.saved[0].SQL, "CREATE TABLE users (id int);")

	for name, data := range map[string][]byte{
		"UTF-16 LE": {0xff, 0xfe, 'S', 0, 'E', 0, 'L', 0},
		"UTF-16 BE": {0xfe, 0xff, 0, 'S', 0, 'E', 0, 'L'},
	} {
		t.Run(name, func(t *testing.T) {
			dumpFile := filepath.Join(dir, name+".sql")
			require.NoError(t, os.WriteFile(dumpFile, data, 0o644))

			fresh := &memoryStore{}
			cfg := Config{Source: fresh, Out: new(bytes.Buffer)}.resolve(d.Name)
			runner := &tool{
				d:      d,
				config: cfg,
				source: fresh,
				models: func() (*schema.Schema, error) { return &schema.Schema{}, nil },
			}

			err := runner.adopt(t.Context(), dumpFile, "baseline")
			require.ErrorIs(t, err, ErrBadMigration)
			require.ErrorContains(t, err, "UTF-16")
			require.ErrorContains(t, err, "UTF-8")
			require.Empty(t, fresh.saved)
		})
	}
}

// unlisted is a database that can't list its tables.
type unlisted struct{}

func (unlisted) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, errors.New("no such table: information_schema.tables")
}

// Whether a history is another program's is judged by the tables that are there.
// A dialect of someone else's may have no list of them, and a project whose only
// migration was edited must not be refused for that.
func TestAHistoryIsNotJudgedWithoutAListOfTables(t *testing.T) {
	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	e := &engine{d: d}

	foreign, err := e.foreign(t.Context(), unlisted{}, []Entry{{
		Kind:      Versioned,
		ID:        "0001_init",
		State:     Changed,
		migration: &Migration{Kind: Versioned, SQL: "CREATE TABLE items (id int);"},
	}})
	require.NoError(t, err)
	require.False(t, foreign)
}

// squash cannot turn Go migrations into SQL, so both squash and squash --keep
// name every Go migration that new databases will no longer run, and cover a
// trailing Go migration in ant:replaces so a fresh database does not run it
// ahead of the baseline (#728).
func TestSquashWarnsAboutGoMigrations(t *testing.T) {
	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	noop := func(context.Context, any, *sql.Tx) error { return nil }

	model := func() (*schema.Schema, error) {
		return &schema.Schema{
			Dialect: d.Name,
			Tables: []*schema.Table{{
				Name:    "roles",
				Columns: []*schema.Column{{Name: "id", Type: "bigint"}},
			}},
		}, nil
	}

	setup := func(
		t *testing.T,
		sqlFiles []Migration,
		registered []Migration,
	) (*tool, Store, *bytes.Buffer) {
		t.Helper()

		store := Dir(t.TempDir())

		for _, f := range sqlFiles {
			require.NoError(t, store.Save(t.Context(), f))
		}

		snap, err := model()
		require.NoError(t, err)

		snap.Latest = sqlFiles[len(sqlFiles)-1].ID()

		data, err := snap.Encode()
		require.NoError(t, err)
		require.NoError(t, store.SaveSnapshot(t.Context(), data))

		var out bytes.Buffer

		cfg := Config{Source: store, Out: &out}.resolve(d.Name)

		return &tool{
			d:          d,
			config:     cfg,
			source:     store,
			registered: registered,
			models:     model,
		}, store, &out
	}

	t.Run("keep with Go migration between SQL files", func(t *testing.T) {
		tl, store, out := setup(
			t,
			[]Migration{
				{
					Kind:    Versioned,
					Version: "0001",
					Name:    "init",
					File:    "0001_init.up.sql",
					SQL:     "CREATE TABLE roles (id bigint);\n",
				},
				{
					Kind:    Versioned,
					Version: "0003",
					Name:    "more",
					File:    "0003_more.up.sql",
					SQL:     "CREATE INDEX roles_id_idx ON roles (id);\n",
				},
			},
			[]Migration{{
				Kind:          Versioned,
				Version:       "0002",
				Name:          "seed_roles",
				noTransaction: true,
				run:           noop,
			}},
		)

		require.NoError(t, tl.squash(t.Context(), "base", true))
		require.Contains(t, out.String(), "replacing 2 migrations through 0003")
		require.Contains(t, out.String(), "Warning: Go migrations cannot be squashed into SQL")
		require.Contains(t, out.String(), "0002_seed_roles")

		list, err := store.List(t.Context())
		require.NoError(t, err)
		require.Len(t, list, 1)
		require.Equal(t, "0004_base.up.sql", list[0].File)
		require.Contains(t, list[0].SQL, "-- ant:replaces 0003")
		require.Contains(t, list[0].SQL, "-- Skipped Go migration 0002_seed_roles")
		require.NotContains(t, list[0].SQL, schema.NoTransaction)
	})

	t.Run("without keep names dropped Go migrations", func(t *testing.T) {
		tl, _, out := setup(
			t,
			[]Migration{
				{
					Kind:    Versioned,
					Version: "0001",
					Name:    "init",
					File:    "0001_init.up.sql",
					SQL:     "CREATE TABLE roles (id bigint);\n",
				},
				{
					Kind:    Versioned,
					Version: "0003",
					Name:    "more",
					File:    "0003_more.up.sql",
					SQL:     "SELECT 1;\n",
				},
			},
			[]Migration{{
				Kind:    Versioned,
				Version: "0002",
				Name:    "seed_roles",
				run:     noop,
			}},
		)

		require.NoError(t, tl.squash(t.Context(), "base", false))
		require.Contains(t, out.String(), "Warning: a squash keeps what the models describe")
		require.Contains(t, out.String(), "0002_seed_roles")
	})

	t.Run("trailing Go migration after last SQL file", func(t *testing.T) {
		tl, store, out := setup(
			t,
			[]Migration{{
				Kind:    Versioned,
				Version: "0001",
				Name:    "init",
				File:    "0001_init.up.sql",
				SQL:     "CREATE TABLE roles (id bigint);\n",
			}},
			[]Migration{{
				Kind:    Versioned,
				Version: "0002",
				Name:    "seed_roles",
				run:     noop,
			}},
		)

		require.NoError(t, tl.squash(t.Context(), "base", true))
		require.Contains(t, out.String(), "replacing 1 migrations through 0002")
		require.Contains(t, out.String(), "0002_seed_roles")

		list, err := store.List(t.Context())
		require.NoError(t, err)
		require.Len(t, list, 1)
		require.Equal(t, "0003_base.up.sql", list[0].File)
		require.Contains(t, list[0].SQL, "-- ant:replaces 0002")
	})

	t.Run("no Go migrations emits no Go warning", func(t *testing.T) {
		tl, _, out := setup(
			t,
			[]Migration{{
				Kind:    Versioned,
				Version: "0001",
				Name:    "init",
				File:    "0001_init.up.sql",
				SQL:     "CREATE TABLE roles (id bigint);\n",
			}},
			nil,
		)

		require.NoError(t, tl.squash(t.Context(), "base", true))
		require.NotContains(t, out.String(), "Go migrations")
	})
}

// A migration that sets search_path makes its unqualified tables in the first
// schema of the path that exists or that the migration creates, so a table of
// the same name in another schema is not what it is up against (#628).
func TestCreatesFollowsSearchPath(t *testing.T) {
	d, err := schema.Of(postgres.Dialect)
	require.NoError(t, err)

	e := &engine{d: d}

	got := e.creates(
		"CREATE SCHEMA app;\nSET search_path = app;\nCREATE TABLE widgets (id int);\n"+
			"CREATE TABLE other.things (id int);\n",
		false,
	)

	require.Equal(
		t,
		[]createdTable{
			{
				name:    "widgets",
				path:    []string{"app"},
				created: []string{"app"},
				at:      2,
			},
			{name: "other.things", created: []string{"app"}, at: 3},
		},
		got,
	)

	got = e.creates(
		"SET search_path = app, public;\nCREATE SCHEMA IF NOT EXISTS \"My App\";\n"+
			"SET search_path = \"My App\";\nCREATE TABLE widgets (id int);\n",
		false,
	)

	require.Equal(
		t,
		[]createdTable{
			{
				name:    "widgets",
				path:    []string{"My App"},
				created: []string{"My App"},
				at:      3,
			},
		},
		got,
	)

	for sql, want := range map[string][]string{
		"SET search_path TO app, public":        {"app", "public"},
		"SET LOCAL search_path = \"My Schema\"": {"My Schema"},
		"set session search_path = 'app'":       {"app"},
		"SET search_path = \"$user\", public":   {"$user", "public"},
		"SET search_path = \"My, Schema\", app": {"My, Schema", "app"},
		"SET search_path=app":                   {"app"},
		"SET search_path=DEFAULT":               nil,
		"SET search_path = ''":                  {},
	} {
		path, ok := searchPath(sql)
		require.True(t, ok, sql)
		require.Equal(t, want, path, sql)
	}

	for _, sql := range []string{"SET timezone = 'UTC'", "SET search_paths = app", "SELECT 1"} {
		_, ok := searchPath(sql)
		require.False(t, ok, sql)
	}
}

// A search path resolves to the first schema that exists, so a later schema is
// not where PostgreSQL makes an unqualified table. $user stands for the current
// user's schema.
func TestResolveSearchPath(t *testing.T) {
	existing := map[string]bool{"public": true}

	schema, ok := resolveSearchPath([]string{"app", "public"}, existing, "")
	require.True(t, ok)
	require.Equal(t, "public", schema)

	existing["app"] = true

	schema, ok = resolveSearchPath([]string{"app", "public"}, existing, "")
	require.True(t, ok)
	require.Equal(t, "app", schema)

	existing = map[string]bool{"public": true}

	schema, ok = resolveSearchPath([]string{"$user", "public"}, existing, "ant")
	require.True(t, ok)
	require.Equal(t, "public", schema)

	existing["ant"] = true

	schema, ok = resolveSearchPath([]string{"$user", "public"}, existing, "ant")
	require.True(t, ok)
	require.Equal(t, "ant", schema)

	_, ok = resolveSearchPath([]string{"missing"}, map[string]bool{}, "")
	require.False(t, ok)
}

// squash --keep and script --plain add a semicolon on its own line when a
// joined file's last statement is unclosed, so statements stay separated even
// if the file ends in a line comment (#858).
func TestJoinedMigrationsTerminateStatements(t *testing.T) {
	dialects := []struct {
		name string
		d    dialect.Dialect
		want int
	}{
		{"postgres", postgres.Dialect, 2},
		{"mysql", mysql.Dialect, 2},
		{"sqlite", sqlite.Dialect, 2},
		{"sqlserver", sqlserver.Dialect, 2},
	}

	migrations := []Migration{
		{
			Kind:    Versioned,
			Version: "0001",
			Name:    "accounts",
			File:    "0001_accounts.up.sql",
			SQL:     "CREATE TABLE accounts (id int) -- first",
		},
		{
			Kind:    Versioned,
			Version: "0002",
			Name:    "payments",
			File:    "0002_payments.up.sql",
			SQL:     "CREATE TABLE payments (id int)",
		},
	}

	for _, tc := range dialects {
		t.Run("squash "+tc.name, func(t *testing.T) {
			d, err := schema.Of(tc.d)
			require.NoError(t, err)

			store := Dir(t.TempDir())

			for _, f := range migrations {
				require.NoError(t, store.Save(t.Context(), f))
			}

			var out bytes.Buffer

			cfg := Config{Source: store, Out: &out}.resolve(d.Name)
			tl := &tool{
				d:      d,
				config: cfg,
				source: store,
				models: func() (*schema.Schema, error) {
					return &schema.Schema{Dialect: d.Name}, nil
				},
			}

			require.NoError(t, tl.squash(t.Context(), "baseline", true))
			list, err := store.List(t.Context())
			require.NoError(t, err)
			require.Len(t, list, 1)
			require.Contains(t, list[0].SQL, "-- first\n;")
			require.Len(t, d.Runner.Split(d, list[0].SQL), tc.want)
		})

		t.Run("script "+tc.name, func(t *testing.T) {
			d, err := schema.Of(tc.d)
			require.NoError(t, err)

			text, err := script(
				d,
				history{},
				&catalog{versioned: migrations},
				true,
				"",
				func(string) {},
			)
			require.NoError(t, err)
			require.Contains(t, text, "-- first\n;")
			require.Len(t, d.Runner.Split(d, text), tc.want)
		})
	}

	t.Run("already terminated and comments stay unchanged", func(t *testing.T) {
		d, err := schema.Of(postgres.Dialect)
		require.NoError(t, err)

		closed := []Migration{
			{
				Kind:    Versioned,
				Version: "0001",
				Name:    "accounts",
				File:    "0001_accounts.up.sql",
				SQL:     "CREATE TABLE accounts (id int); -- done",
			},
			{
				Kind:    Versioned,
				Version: "0002",
				Name:    "note",
				File:    "0002_note.up.sql",
				SQL:     "-- just a comment",
			},
		}

		text, err := script(d, history{}, &catalog{versioned: closed}, true, "", func(string) {})
		require.NoError(t, err)
		require.NotContains(t, text, "\n;")
	})
}

// A joined file runs each of its statements as the separate files did: what a client's
// own line does in one doesn't reach the next, nor does a body with no end.
func TestJoinedBody(t *testing.T) {
	const (
		procedure = "CREATE PROCEDURE p AS SELECT 1"
		trigger   = "CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW BEGIN SET NEW.id = 1; END"
	)

	for _, test := range []struct {
		name    string
		dialect dialect.Dialect
		body    string
		want    string
	}{
		{"closed", postgres.Dialect, "SELECT 1;", "SELECT 1;"},
		{"closed, then a comment", postgres.Dialect, "SELECT 1; -- x", "SELECT 1; -- x"},
		{"open", sqlite.Dialect, "SELECT 1", "SELECT 1\n;"},
		{"a column named go", postgres.Dialect, "SELECT 1 AS\ngo", "SELECT 1 AS\ngo\n;"},
		{"a procedure", sqlserver.Dialect, procedure, procedure + "\nGO"},
		{"a procedure and ;", sqlserver.Dialect, procedure + ";", procedure + ";\nGO"},
		{"a table", sqlserver.Dialect, "CREATE TABLE a (id int)", "CREATE TABLE a (id int)\n;"},
		{"GO", sqlserver.Dialect, procedure + "\ngo -- x\n", procedure + "\ngo -- x"},
		{"GO and a count", sqlserver.Dialect, "SELECT 1\nGO 3", "SELECT 1\nGO 3"},
		{
			"a delimiter",
			mysql.Dialect,
			"DELIMITER ;;\n" + trigger + ";;",
			"DELIMITER ;;\n" + trigger + ";;\nDELIMITER ;",
		},
		{
			"a delimiter and an open statement",
			mysql.MariaDB,
			"DELIMITER $$\nSELECT 1$$\n" + trigger + " -- x",
			"DELIMITER $$\nSELECT 1$$\n" + trigger + " -- x\n$$\nDELIMITER ;",
		},
		{
			"a delimiter set back",
			mysql.Dialect,
			"DELIMITER $$\n" + trigger + "$$\ndelimiter ;",
			"DELIMITER $$\n" + trigger + "$$\ndelimiter ;",
		},
		{"a delimiter in text", mysql.Dialect, "SELECT '\nDELIMITER $$\n'", "SELECT '\nDELIMITER $$\n'\n;"},
		{"a delimiter alone", mysql.Dialect, "DELIMITER $$", "DELIMITER $$\nDELIMITER ;"},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, err := schema.Of(test.dialect)
			require.NoError(t, err)

			next := "INSERT INTO a VALUES (1);\nINSERT INTO a VALUES (2);"
			joined := joinedBodies(d, []Migration{
				{Version: "0001", SQL: test.body},
				{Version: "0002", SQL: next},
			})
			require.Equal(t, []string{test.want, next}, joined)

			both := d.Runner.Split(d, joined[0]+"\n\n"+joined[1])
			require.Len(t, both, len(d.Runner.Split(d, test.body))+2)
			require.Equal(t, "INSERT INTO a VALUES (2)", both[len(both)-1])
		})
	}

	t.Run("what a later file needs", func(t *testing.T) {
		d, err := schema.Of(sqlserver.Dialect)
		require.NoError(t, err)

		inGo := func(context.Context, any, *sql.Tx) error { return nil }

		for _, last := range []string{"SELECT 2\nGO 2", "CREATE VIEW v AS SELECT 2 AS n"} {
			// A Go migration has no body, and the last one takes no ending.
			joined := joinedBodies(d, []Migration{
				{Version: "0001", SQL: "SELECT 1;"},
				{Version: "0002", run: inGo},
				{Version: "0003", SQL: last},
				{Version: "0004", run: inGo},
			})
			require.Equal(t, []string{"SELECT 1;\nGO", "", last, ""}, joined)
		}

		require.Equal(
			t,
			[]string{"SELECT 1", "SELECT 2", "SELECT 2"},
			d.Runner.Split(d, "SELECT 1;\nGO\nSELECT 2\nGO 2"),
		)
	})
}

// up records when a migration ran in UTC, and so does the file of script, as the two are
// compared. CURRENT_TIMESTAMP is the clock of the server's zone on SQL Server (#898).
func TestScriptRecordsUTC(t *testing.T) {
	for _, test := range []struct {
		dialect dialect.Dialect
		now     string
	}{
		{postgres.Dialect, "CURRENT_TIMESTAMP"},
		{sqlserver.Dialect, "SYSUTCDATETIME()"},
	} {
		d, err := schema.Of(test.dialect)
		require.NoError(t, err)

		insert := history{d: d, table: "ant_migrations"}.insertScript(Migration{Version: "0001"})
		require.Contains(t, insert, "(SELECT "+test.now+" AS moment ")
	}
}
