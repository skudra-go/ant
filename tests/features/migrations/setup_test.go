package migrations

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// TestMain clears DATABASE_URL, which the migrate CLI falls back to, so a
// developer's own database is never touched. It is done once, before any test,
// since t.Setenv would keep the tests from running in parallel.
func TestMain(m *testing.M) {
	os.Unsetenv("DATABASE_URL")
	os.Exit(m.Run())
}

// The models below are one application at three points in time. Real projects
// edit their structs instead, but a test needs them all at once, so each version is
// its own type on the same table.

// V1Account is the first version of the model.
type V1Account struct {
	ant.Base
	Name  string
	Email string `ant:"unique"`
}

func (V1Account) Configure(b *ant.ModelBuilder[V1Account]) { b.Table("accounts") }

// V1DB is the application at its first release.
type V1DB struct {
	ant.Context
	Accounts ant.Table[V1Account]
}

// V2Account adds a nullable bio and a required age.
type V2Account struct {
	ant.Base
	Name  string
	Email string `ant:"unique"`
	Bio   *string
	Age   int
}

func (V2Account) Configure(b *ant.ModelBuilder[V2Account]) { b.Table("accounts") }

// V2DB is the application after its first schema change.
type V2DB struct {
	ant.Context
	Accounts ant.Table[V2Account]
}

// V3Account renames Name, and has notes.
type V3Account struct {
	ant.Base
	DisplayName string
	Email       string `ant:"unique"`
	Bio         *string
	Age         int
	Notes       []V3Note
}

func (V3Account) Configure(b *ant.ModelBuilder[V3Account]) {
	b.Table("accounts")
	b.HasMany(&V3Accounts.Notes).ForeignKey(&V3Notes.AccountID).OnDelete(ant.Cascade)
}

// V3Note belongs to an account.
type V3Note struct {
	ant.Base
	AccountID int64
	Text      string
}

func (V3Note) Configure(b *ant.ModelBuilder[V3Note]) { b.Table("notes") }

// V3DB is the application after a rename and a new table.
type V3DB struct {
	ant.Context
	Accounts ant.Table[V3Account]
	Notes    ant.Table[V3Note]
}

// Probes for the models.
var (
	V3Accounts = ant.Fields[V3Account]()
	V3Notes    = ant.Fields[V3Note]()
)

// project is a folder of migrations and an empty database.
type project struct {
	t      *testing.T
	target fixture.Target
	dir    string
	config migrate.Config
}

// each gives fn an empty database and migrations folder, on each database in
// ANT_TEST_DATABASES.
func each(t *testing.T, fn func(t *testing.T, p *project)) {
	t.Helper()

	eachOf(t, nil, fn)
}

// eachOf is each on the named databases.
func eachOf(t *testing.T, databases []string, fn func(t *testing.T, p *project)) {
	t.Helper()

	testdb.ForOnly(t, databases, func(t *testing.T, target fixture.Target) {
		m, err := schema.Of(target.Dialect)
		require.NoError(t, err)

		for _, table := range []string{"posts", "users"} {
			statements, err := m.Statements(
				schema.DropTable{Table: schema.Ref{Name: table}, IfExists: true},
			)
			require.NoError(t, err)

			for _, statement := range statements {
				_, err := target.DB.ExecContext(t.Context(), statement)
				require.NoError(t, err)
			}
		}

		dir := t.TempDir()
		fn(t, &project{
			t:      t,
			target: target,
			dir:    dir,
			config: migrate.Config{Dir: dir, DSN: target.DSN},
		})
	})
}

// guarding are the databases that can write a script that runs each migration
// only once, as their SQL has an IF outside a routine.
var guarding = []string{"postgres", "sqlserver"}

// eachPostgres is each on PostgreSQL alone, for what only PostgreSQL has, such
// as enum types, sequences, partitions and schemas, or for a test that reads
// PostgreSQL's catalog.
func eachPostgres(t *testing.T, fn func(t *testing.T, p *project)) {
	t.Helper()

	eachOf(t, []string{"postgres"}, fn)
}

// run runs a command as the CLI would, and returns what it printed.
func run[DB any](p *project, args ...string) (string, error) {
	p.t.Helper()

	var out bytes.Buffer

	config := p.config
	config.Out = &out
	err := migrate.Run[DB](p.t.Context(), p.target.Dialect, args, config)

	return out.String(), err
}

// must is run for commands that are expected to work.
func must[DB any](p *project, args ...string) string {
	p.t.Helper()
	out, err := run[DB](p, args...)
	require.NoError(p.t, err, out)

	return out
}

// write adds a file to the migrations folder.
func (p *project) write(name, text string) {
	p.t.Helper()
	path := filepath.Join(p.dir, name)
	require.NoError(p.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(p.t, os.WriteFile(path, []byte(text), 0o644))
}

// read returns a file from the migrations folder.
func (p *project) read(name string) string {
	p.t.Helper()
	text, err := os.ReadFile(filepath.Join(p.dir, name))
	require.NoError(p.t, err)

	return string(text)
}

// exists reports whether a file is in the migrations folder.
func (p *project) exists(name string) bool {
	_, err := os.Stat(filepath.Join(p.dir, name))

	return err == nil
}

// sql runs a statement on the database.
func (p *project) sql(statement string, args ...any) {
	p.t.Helper()
	_, err := p.target.DB.ExecContext(p.t.Context(), statement, args...)
	require.NoError(p.t, err)
}

// scalar reads one value.
func scalar[V any](p *project, query string, args ...any) V {
	p.t.Helper()

	var out V
	require.NoError(p.t, p.target.DB.QueryRowContext(p.t.Context(), query, args...).Scan(&out))

	return out
}

// columns returns a table's columns, or none for a table that is not there.
func (p *project) columns(table string) []string {
	p.t.Helper()

	m := p.migrations()

	out, _, err := m.Inspector.RelationColumns(
		p.t.Context(),
		m,
		p.target.DB,
		schema.Ref{Name: table},
	)
	require.NoError(p.t, err)

	return out
}

// migrations returns the migration support of the project's database.
func (p *project) migrations() *schema.Dialect {
	p.t.Helper()

	m, err := schema.Of(p.target.Dialect)
	require.NoError(p.t, err)

	return m
}

// postgres reports whether the project runs on PostgreSQL, for checks of the
// SQL that PostgreSQL's DDL writes. Each other database's SQL is checked in a
// file of its own, such as sqlite_test.go.
func (p *project) postgres() bool { return p.target.Name == "postgres" }

// view returns a script that makes a view, or makes it again, in the words of
// the project's database, as a file in code/ needs.
func (p *project) view(name, query string) string {
	switch p.target.Name {
	case "postgres", "mysql", "mariadb":
		return "CREATE OR REPLACE VIEW " + name + " AS " + query + ";"
	case "sqlserver":
		return "CREATE OR ALTER VIEW " + name + " AS " + query + ";"
	}

	return "DROP VIEW IF EXISTS " + name + ";\nCREATE VIEW " + name + " AS " + query + ";"
}

// begin is the statement that starts a transaction: BEGIN alone starts a block
// in T-SQL.
func (p *project) begin() string {
	if p.target.Name == "sqlserver" {
		return "BEGIN TRANSACTION;"
	}

	return "BEGIN;"
}

// rollsBack reports whether a failed file that changes tables leaves nothing
// of itself behind, as on a database whose DDL runs in a transaction. MySQL
// and MariaDB commit each such statement as they run it: mysql_test.go shows
// what a failure leaves there, and how repair goes on from it.
func (p *project) rollsBack() bool {
	d := p.migrations()

	return !d.Runner.ImplicitCommit(d, "CREATE TABLE t (id int)")
}

// failedAt is how up reports a file that failed at line n.
func (p *project) failedAt(n int) string {
	if p.rollsBack() {
		return fmt.Sprintf("failed and was rolled back, at line %d", n)
	}

	return fmt.Sprintf("failed partway, outside a transaction, at line %d", n)
}

// columnType is the column type the project's database gives a T.
func columnType[T any](p *project) string {
	d := p.migrations()

	out, ok := d.Types.ColumnType(d, reflect.TypeFor[T](), schema.Facets{})
	require.True(p.t, ok)

	return out
}

// quoted returns SQL written with PostgreSQL's quotes with the database's own,
// for a test that looks for a statement every database writes alike.
func (p *project) quoted(sql string) string {
	return identifier.ReplaceAllStringFunc(sql, func(name string) string {
		return p.migrations().Quote(strings.ReplaceAll(name[1:len(name)-1], `""`, `"`))
	})
}

var identifier = regexp.MustCompile(`"(?:[^"]|"")*"`)

// literal writes a value as the project's database reads it, such as true,
// which SQL Server spells 1.
func (p *project) literal(value any) string { return p.migrations().Literal(value) }

// open returns an ant context on the project's database.
func open[DB any](p *project) *DB {
	p.t.Helper()

	return fixture.Open[DB](p.t, p.target)
}

// dropSchemaAfter removes a database schema now and when the test ends. Tests
// outside the isolated schema share a server, so a leftover would fail the next run.
func dropSchemaAfter(p *project, name string) {
	p.t.Helper()

	drop := func() {
		_, err := p.target.DB.ExecContext(
			context.Background(),
			`DROP SCHEMA IF EXISTS "`+name+`" CASCADE`,
		)
		require.NoError(p.t, err)
	}
	drop()
	p.t.Cleanup(drop)
}

// removeFile deletes a file from the migrations folder.
func removeFile(p *project, name string) error { return os.Remove(filepath.Join(p.dir, name)) }

// listFiles returns the SQL files in a folder.
func listFiles(p *project, folder string) []string {
	p.t.Helper()
	entries, err := os.ReadDir(filepath.Join(p.dir, folder))
	require.NoError(p.t, err)

	var out []string

	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".sql" {
			out = append(out, entry.Name())
		}
	}

	return out
}

func renderWithBanner(plan *schema.Plan, d *schema.Dialect) (string, error) {
	text, err := schema.Script(d, plan)

	return "-- Reviewed by: \n" + text, err
}
