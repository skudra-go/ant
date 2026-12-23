// Package schematest checks a dialect's migration support on a live database,
// the way ant checks its own dialects. A dialect of your own, or a built-in one
// with a part replaced, runs it from a test:
//
//	func TestMigrations(t *testing.T) {
//		db := openEmptyDatabase(t) // a database of its own: Run empties it
//		m, err := schema.Of(sqlite.Dialect)
//		require.NoError(t, err)
//		m.DDL = strictTables{m.DDL}
//		schematest.Run(t, m, db)
//	}
//
// Run walks through the changes a model goes through, from creating tables to
// changing a column's type, and for each one writes the migration with the
// dialect's DDL, runs it as migrate up does, and checks that the rows kept
// their values. Then it takes a table with rows through sequences of changes
// picked at random from fixed seeds, checking the same after each. With an Inspector, it also reads the database back and checks
// that drift finds nothing: what the DDL made is what the models describe.
// Then it checks the Runner's parts that up and status use: splitting a file,
// the migration lock, quoting a value, and telling a missing table.
//
// The dialect needs Names, Types, DDL and a Runner. Without an Inspector the
// round trips are skipped.
package schematest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skudra-go/ant/schema"
)

// Feature is something a scenario needs that not every database has.
type Feature string

// The features a dialect can lack. A scenario that needs one is skipped, and
// Run checks that the DDL refuses it with an error rather than writing SQL the
// database would refuse, or misread.
const (
	// Enums are columns that hold one of a list of values.
	Enums Feature = "enums"
	// Sequences are sequences that a column takes its values from.
	Sequences Feature = "sequences"
	// Generated are stored generated columns.
	Generated Feature = "generated columns"
	// Comments are comments on tables and columns, which a database without
	// them may leave out without an error, as SQLite does.
	Comments Feature = "comments"
	// PartialIndexes are indexes with a WHERE.
	PartialIndexes Feature = "partial indexes"
	// ExpressionIndexes are indexes on an expression.
	ExpressionIndexes Feature = "expression indexes"
	// IdentityChanges are a column that becomes, or stops being, filled by
	// the database.
	IdentityChanges Feature = "identity changes"
	// DescendingIndexes are indexes with a part in descending order.
	DescendingIndexes Feature = "descending indexes"
)

// Option adjusts Run.
type Option func(*config)

type config struct {
	lacks map[Feature]bool
	quiet map[Feature]bool
}

// Lacks says the dialect does not have these features: the scenarios that need
// them are skipped, and the DDL must refuse them with an error.
func Lacks(features ...Feature) Option {
	return func(c *config) {
		for _, f := range features {
			c.lacks[f] = true
		}
	}
}

// Ignores says the dialect leaves these features out without an error, as
// SQLite leaves out comments, which it cannot store. Their scenarios still run,
// and Canonical must leave them out too, so drift finds nothing.
func Ignores(features ...Feature) Option {
	return func(c *config) {
		for _, f := range features {
			c.quiet[f] = true
		}
	}
}

// kit is one run.
type kit struct {
	t      *testing.T
	d      *schema.Dialect
	db     *sql.DB
	config config
	reads  *int // counts the reads of every part of the run
}

// prefix starts the name of every table Run makes, so that what it leaves after
// a failure is easy to find.
const prefix = "ant_kit_"

// Run checks d on db, which must be an empty database of the test's own: Run
// creates and drops tables in it, and last of all wipes it.
func Run(t *testing.T, d *schema.Dialect, db *sql.DB, options ...Option) {
	t.Helper()

	if err := d.Need(
		"schematest",
		schema.PartNames,
		schema.PartTypes,
		schema.PartDDL,
		schema.PartRunner,
	); err != nil {
		t.Fatal(err)
	}

	k := &kit{
		t:      t,
		d:      d,
		db:     db,
		config: config{lacks: map[Feature]bool{}, quiet: map[Feature]bool{}},
		reads:  new(int),
	}

	for _, option := range options {
		option(&k.config)
	}

	t.Run("scenarios", func(t *testing.T) {
		for _, s := range slices.Concat(scenarios(), dependents()) {
			t.Run(s.name, func(t *testing.T) { k.with(t).scenario(s) })
		}
	})

	t.Run("random changes", func(t *testing.T) { k.with(t).walks() })

	t.Run("runner", func(t *testing.T) { k.with(t).runner() })

	if d.Inspector != nil {
		t.Run("inspector", func(t *testing.T) { k.with(t).inspector() })
	}

	t.Run("wipe", func(t *testing.T) { k.with(t).wipe() })
}

func (k *kit) with(t *testing.T) *kit {
	out := *k
	out.t = t

	return &out
}

// fatal stops the test with err, if there is one.
func (k *kit) fatal(err error, what string, args ...any) {
	k.t.Helper()

	if err != nil {
		k.t.Fatalf("%s: %v", fmt.Sprintf(what, args...), err)
	}
}

// column returns a column of Go type T, in the dialect's type for it.
func column[T any](k *kit, name string, f ...schema.Facets) *schema.Column {
	k.t.Helper()

	var facets schema.Facets

	if len(f) > 0 {
		facets = f[0]
	}

	typ, ok := k.d.Types.ColumnType(k.d, reflect.TypeFor[T](), facets)
	if !ok || typ == "" {
		k.t.Fatalf("Types.ColumnType has no type for %s", reflect.TypeFor[T]())
	}

	return &schema.Column{Name: name, Type: typ}
}

// script writes the plan from one schema to another, as diff does.
func (k *kit) script(from, to *schema.Schema, renames ...string) (string, error) {
	plan, err := schema.Diff(from, to, renames...)
	if err != nil {
		return "", err
	}

	schema.Backfill(k.d, plan)

	return schema.Script(k.d, plan)
}

// apply runs a migration file as migrate up does: in one transaction, unless it
// says -- ant:no-transaction, and with foreign keys checked at the end when it
// says -- ant:defer-foreign-keys.
func (k *kit) apply(script string) error {
	return Apply(k.t.Context(), k.d, k.db, script)
}

// Apply runs a migration file on db as migrate up runs it, without recording
// it: in one transaction, unless it says -- ant:no-transaction or a statement
// commits implicitly, and with foreign keys checked once it has run, when it
// says -- ant:defer-foreign-keys.
func Apply(ctx context.Context, d *schema.Dialect, db *sql.DB, script string) error {
	statements := d.Runner.Split(d, script)

	noTx := hasDirective(script, schema.NoTransaction) ||
		slices.ContainsFunc(statements, func(s string) bool {
			return d.Runner.ImplicitCommit(d, s)
		})

	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	check := func(context.Context, schema.Querier) error { return nil }

	if hasDirective(script, schema.DeferForeignKeys) {
		deferred, restore, err := d.Runner.DeferForeignKeys(ctx, d, conn)
		if err != nil {
			return err
		}

		check = deferred

		defer func() { _ = restore(context.WithoutCancel(ctx)) }()
	}

	if noTx {
		for _, s := range statements {
			if _, err := conn.ExecContext(ctx, s); err != nil {
				return fmt.Errorf("%w\n%s", err, s)
			}
		}

		return check(ctx, conn)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, s := range statements {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("%w\n%s", err, s)
		}
	}

	if err := check(ctx, tx); err != nil {
		return err
	}

	return tx.Commit()
}

// hasDirective reports whether a line of script is the directive.
func hasDirective(script, directive string) bool {
	for line := range strings.SplitSeq(script, "\n") {
		if strings.TrimSpace(line) == directive {
			return true
		}
	}

	return false
}

// row is the values of one row, by column.
type row map[string]any

// insert writes rows into a table.
func (k *kit) insert(table string, rows ...row) {
	k.t.Helper()

	for _, r := range rows {
		var (
			columns []string
			marks   []string
			args    []any
		)

		for _, c := range sortedKeys(r) {
			columns = append(columns, c)
			marks = append(marks, k.d.Names.Placeholder(len(marks)+1))
			args = append(args, r[c])
		}

		query := fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s)",
			k.d.Quote(table),
			k.d.List(columns),
			strings.Join(marks, ", "),
		)

		_, err := k.db.ExecContext(k.t.Context(), query, args...)
		k.fatal(err, "insert into %s", table)
	}
}

func sortedKeys(r row) []string {
	out := make([]string, 0, len(r))

	for c := range r {
		out = append(out, c)
	}

	slices.Sort(out)

	return out
}

// rows reads columns of a table in the order of its first column, each into a
// value of the type want's rows hold, and compares them with want.
func (k *kit) rows(table string, want ...row) {
	k.t.Helper()

	if len(want) == 0 {
		return
	}

	columns := sortedKeys(want[0])

	order := columns[0]

	if _, ok := want[0]["id"]; ok {
		order = "id"
	}

	// A driver that caches statements by their text, as pgx does, would run
	// a plan made before the table changed.
	*k.reads++

	query := fmt.Sprintf(
		"SELECT %s FROM %s ORDER BY %s -- read %d",
		k.d.List(columns),
		k.d.Quote(table),
		k.d.Quote(order),
		*k.reads,
	)

	result, err := k.db.QueryContext(k.t.Context(), query)
	k.fatal(err, "read %s", table)

	defer result.Close()

	var got []row

	for result.Next() {
		into := make([]any, len(columns))

		for i, c := range columns {
			into[i] = reflect.New(reflect.TypeOf(want[0][c])).Interface()
		}

		k.fatal(result.Scan(into...), "scan %s", table)

		r := row{}

		for i, c := range columns {
			r[c] = reflect.ValueOf(into[i]).Elem().Interface()

			// A time reads back in the driver's zone, which is not the same
			// value to reflect.DeepEqual.
			if at, ok := r[c].(time.Time); ok {
				r[c] = at.UTC()
			}
		}

		got = append(got, r)
	}

	k.fatal(result.Err(), "read %s", table)

	if !reflect.DeepEqual(got, want) {
		k.t.Fatalf("rows of %s:\n got %v\nwant %v", table, got, want)
	}
}

// count checks how many rows a table has.
func (k *kit) count(table string, want int64) {
	k.t.Helper()

	var got int64

	query := "SELECT COUNT(*) FROM " + k.d.Quote(table)
	k.fatal(k.db.QueryRowContext(k.t.Context(), query).Scan(&got), "%s", query)

	if got != want {
		k.t.Fatalf("%s has %d rows, want %d", table, got, want)
	}
}

// matches checks that the database holds what target describes, as drift
// checks it: nothing to change between what Inspect reads and what Canonical
// expects, for the tables of target.
func (k *kit) matches(target *schema.Schema) {
	k.t.Helper()

	if k.d.Inspector == nil {
		return
	}

	ctx := k.t.Context()

	conn, err := k.db.Conn(ctx)
	k.fatal(err, "connect")

	defer conn.Close()

	expected, err := k.d.Inspector.Canonical(ctx, k.d, conn, target)
	k.fatal(err, "Canonical")

	live, err := k.d.Inspector.Inspect(ctx, k.d, conn, target.Schemas)
	k.fatal(err, "Inspect")

	live.Tables = slices.DeleteFunc(live.Tables, func(t *schema.Table) bool {
		return !strings.HasPrefix(t.Name, prefix)
	})

	schema.Reconcile(k.d, live, expected)

	plan, err := schema.Diff(live, expected)
	k.fatal(err, "Diff")

	if !plan.Empty() {
		var what []string

		for _, c := range plan.Changes {
			what = append(what, "  "+c.String())
		}

		k.t.Fatalf(
			"the database differs from what the DDL was asked to make; drift would report:\n%s",
			strings.Join(what, "\n"),
		)
	}
}

// drop removes the tables of a schema, children first.
func (k *kit) drop(s *schema.Schema) {
	ctx := context.WithoutCancel(k.t.Context())

	for _, t := range slices.Backward(s.Tables) {
		statements, err := k.d.Statements(schema.DropTable{Table: t.Ref(), IfExists: true})
		if err != nil {
			k.t.Errorf("drop %s: %v", t.Ref(), err)

			continue
		}

		for _, statement := range statements {
			if _, err := k.db.ExecContext(ctx, statement); err != nil {
				k.t.Errorf("drop %s: %v", t.Ref(), err)
			}
		}
	}
}

// scenario is one step a model takes: the schema before and after, with rows
// written before and read after.
type scenario struct {
	name    string
	needs   []Feature
	renames []string
	// before and after build the two schemas. Tables are named with prefix.
	before, after func(k *kit) *schema.Schema
	// fill writes rows after before is made, and check reads them after the
	// migration ran.
	fill, check func(k *kit)
}

func (k *kit) scenario(s scenario) {
	for _, f := range s.needs {
		if k.config.lacks[f] {
			k.refuses(s, f)

			return
		}
	}

	before := s.before(k)
	after := s.after(k)

	k.t.Cleanup(func() {
		k.drop(after)
		k.drop(before)
	})

	create, err := k.script(nil, before)
	k.fatal(err, "write the first migration")
	k.fatal(k.apply(create), "run the first migration:\n%s", create)
	k.matches(before)

	if s.fill != nil {
		s.fill(k)
	}

	change, err := k.script(before, after, s.renames...)
	k.fatal(err, "write the migration")

	// A dialect may have nothing to do for a change, as SQLite has for a
	// comment, or a constraint's name: an Inspector shows it lost nothing.
	ignored := slices.ContainsFunc(s.needs, func(f Feature) bool { return k.config.quiet[f] })

	if len(k.d.Runner.Split(k.d, change)) == 0 && !ignored && k.d.Inspector == nil {
		k.t.Fatalf("the migration has no statements")
	}

	k.fatal(k.apply(change), "run the migration:\n%s", change)
	k.matches(after)

	if s.check != nil {
		s.check(k)
	}

	again, err := k.script(after, after)
	k.fatal(err, "write a migration with no changes")

	if strings.TrimSpace(strings.TrimPrefix(again, schema.Generated)) != "" {
		k.t.Fatalf("no change wrote a migration:\n%s", again)
	}
}

// refuses checks that the DDL refuses a scenario that needs a feature the
// dialect lacks, rather than writing SQL for it.
func (k *kit) refuses(s scenario, f Feature) {
	before := s.before(k)
	after := s.after(k)

	_, first := k.script(nil, before)
	_, second := k.script(before, after, s.renames...)

	if first == nil && second == nil {
		k.t.Fatalf(
			"%s lacks %s, but its DDL wrote the migrations for it with no error: refuse it, so that the person sees why",
			k.d.Name,
			f,
		)
	}

	k.t.Skipf("%s lacks %s, and refuses it: %v", k.d.Name, f, errors.Join(first, second))
}

// runner checks the Runner's parts that up and status use.
func (k *kit) runner() {
	k.t.Run("split", func(t *testing.T) {
		k := k.with(t)

		script := "-- a comment; with a semicolon\nSELECT 'a;b' AS x;\n\n/* and; another */ SELECT 2;\n"

		got := k.d.Runner.Split(k.d, script)
		if len(got) != 2 {
			t.Fatalf("Split found %d statements in:\n%s\ngot %q", len(got), script, got)
		}
	})

	k.t.Run("literals", func(t *testing.T) {
		k := k.with(t)

		for _, value := range []any{"it's", "", "ünïcode", int64(-42), true, false} {
			var got any

			switch value.(type) {
			case string:
				got = new(string)
			case int64:
				got = new(int64)
			case bool:
				got = new(bool)
			}

			query := "SELECT " + k.d.Literal(value)

			err := k.db.QueryRowContext(t.Context(), query).Scan(got)
			k.fatal(err, "%s", query)

			if v := reflect.ValueOf(got).Elem().Interface(); v != value {
				t.Errorf("%s read back %#v, want %#v", query, v, value)
			}
		}

		var null sql.NullString

		query := "SELECT " + k.d.Literal(nil)
		k.fatal(k.db.QueryRowContext(t.Context(), query).Scan(&null), "%s", query)

		if null.Valid {
			t.Errorf("%s read back %q, want NULL", query, null.String)
		}
	})

	k.t.Run("missing table", func(t *testing.T) {
		k := k.with(t)

		_, err := k.db.QueryContext(t.Context(), "SELECT 1 FROM "+k.d.Quote(prefix+"missing"))
		if err == nil || !k.d.Runner.IsMissingTable(k.d, err) {
			t.Errorf("IsMissingTable said no to the error of a missing table: %v", err)
		}

		_, err = k.db.ExecContext(t.Context(), "SELEKT 1")
		if err == nil || k.d.Runner.IsMissingTable(k.d, err) {
			t.Errorf("IsMissingTable said yes to a syntax error: %v", err)
		}

		_ = k.d.Runner.Explain(k.d, err)
		_ = k.d.Runner.Explain(k.d, errors.New("not from the driver"))
	})

	k.t.Run("create if missing", func(t *testing.T) {
		k := k.with(t)

		table := &schema.Table{
			Name:    prefix + "history",
			Columns: []*schema.Column{column[string](k, "version", schema.Facets{Length: 100})},
		}
		table.PrimaryKey = &schema.Key{
			Name:    schema.PrimaryKeyName(k.d, table.Name),
			Columns: []string{"version"},
		}

		t.Cleanup(func() { k.drop(&schema.Schema{Tables: []*schema.Table{table}}) })

		for range 2 {
			statements, err := k.d.Statements(schema.CreateTable{Table: table, IfMissing: true})
			k.fatal(err, "CreateTable with IfMissing")

			for _, s := range statements {
				_, err := k.db.ExecContext(t.Context(), s)
				k.fatal(err, "%s", s)
			}
		}
	})

	k.t.Run("database", func(t *testing.T) {
		k := k.with(t)

		name, err := k.d.Runner.Database(t.Context(), k.d, k.db)
		k.fatal(err, "Database")

		if name == "" {
			t.Error("Database named no database")
		}
	})

	k.t.Run("lock", func(t *testing.T) { k.with(t).lock() })
}

// lock checks that the migration lock keeps a second migrator waiting until the
// first lets go, and that a waiting one gives up when its context ends.
func (k *kit) lock() {
	ctx := k.t.Context()

	first, err := k.db.Conn(ctx)
	k.fatal(err, "connect")

	defer first.Close()

	second, err := k.db.Conn(ctx)
	k.fatal(err, "connect")

	defer second.Close()

	release, err := k.d.Runner.Lock(ctx, k.d, first, prefix+"lock")
	k.fatal(err, "Lock")

	waiting, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()

	if other, err := k.d.Runner.Lock(waiting, k.d, second, prefix+"lock"); err == nil {
		_ = other(ctx)
		_ = release(ctx)

		k.t.Fatal("a second Lock took the lock the first held")
	}

	k.fatal(release(ctx), "release")

	// The wait can end while a query runs, and the driver may then have broken
	// the connection: so it goes back to the pool, which drops a broken one, and
	// the next migrator asks for its own.
	_ = second.Close()

	third, err := k.db.Conn(ctx)
	k.fatal(err, "connect")

	defer third.Close()

	again, err := k.d.Runner.Lock(ctx, k.d, third, prefix+"lock")
	k.fatal(err, "Lock after the release")
	k.fatal(again(ctx), "release")
}

// inspector checks the Inspector's parts that drift uses.
func (k *kit) inspector() {
	ctx := k.t.Context()

	_, err := k.d.Inspector.DefaultSchema(ctx, k.d, k.db)
	k.fatal(err, "DefaultSchema")

	table := &schema.Table{
		Name: prefix + "relation",
		Columns: []*schema.Column{
			column[int64](k, "b"),
			column[string](k, "a"),
		},
	}
	s := &schema.Schema{Tables: []*schema.Table{table}}

	k.t.Cleanup(func() { k.drop(s) })

	create, err := k.script(nil, s)
	k.fatal(err, "write the migration")
	k.fatal(k.apply(create), "run:\n%s", create)

	columns, found, err := k.d.Inspector.RelationColumns(ctx, k.d, k.db, table.Ref())
	k.fatal(err, "RelationColumns")

	if !found || !slices.Equal(columns, []string{"b", "a"}) {
		k.t.Errorf("RelationColumns found %v (%v), want [b a]", columns, found)
	}

	_, found, err = k.d.Inspector.RelationColumns(ctx, k.d, k.db, schema.Ref{Name: prefix + "none"})
	k.fatal(err, "RelationColumns of a missing table")

	if found {
		k.t.Error("RelationColumns found a missing table")
	}

	summary, err := k.d.Inspector.Summary(ctx, k.d, k.db)
	k.fatal(err, "Summary")

	if summary == nil {
		k.t.Error("Summary returned nothing")
	}
}

// wipe checks that Wipe removes what is in the default schema.
func (k *kit) wipe() {
	ctx := k.t.Context()

	s := &schema.Schema{
		Tables: []*schema.Table{{
			Name:    prefix + "wiped",
			Columns: []*schema.Column{column[int64](k, "id")},
		}},
	}

	create, err := k.script(nil, s)
	k.fatal(err, "write the migration")
	k.fatal(k.apply(create), "run:\n%s", create)

	// Wipe's statements run in order on one connection, as reset runs them:
	// a database can change a setting of the session around them.
	conn, err := k.db.Conn(ctx)
	k.fatal(err, "connect")

	defer conn.Close()

	statements, err := k.d.Runner.Wipe(ctx, k.d, conn, []string{""})
	k.fatal(err, "Wipe")

	for _, statement := range statements {
		_, err := conn.ExecContext(ctx, statement)
		k.fatal(err, "%s", statement)
	}

	rows, err := conn.QueryContext(ctx, "SELECT 1 FROM "+k.d.Quote(prefix+"wiped"))
	if err == nil {
		_ = rows.Close()

		k.t.Fatal("the table is still there after Wipe")
	}
}
