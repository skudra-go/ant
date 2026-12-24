package property

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/schema"
	"github.com/skudra-go/ant/schema/schematest"
)

// edit is one change to the models, or, as migrate and insert are, what happens
// to the database between them. A, B and C pick what it works on, counted round.
type edit struct {
	Op      string
	A, B, C int
}

const (
	addTable      = "addTable"
	dropTable     = "dropTable"     // table A
	renameTable   = "renameTable"   // table A
	addColumn     = "addColumn"     // to table A, of kind B, C says how
	dropColumn    = "dropColumn"    // column B of table A
	renameColumn  = "renameColumn"  // column B of table A
	flipNull      = "flipNull"      // column B of table A
	flipDefault   = "flipDefault"   // column B of table A
	widen         = "widen"         // column B of table A
	addEnumValue  = "addEnumValue"  // column B of table A
	dropEnumValue = "dropEnumValue" // column B of table A, the last value
	flipUnique    = "flipUnique"    // column B of table A
	flipCheck     = "flipCheck"     // column B of table A
	flipIndex     = "flipIndex"     // column B of table A, C says what kind
	flipForeign   = "flipForeign"   // table A to table B, C is the action
	insert        = "insert"        // a row into table A
	migrateNow    = "migrateNow"
)

func (e edit) String() string {
	return fmt.Sprintf("{Op: %s, A: %d, B: %d, C: %d}", e.Op, e.A, e.B, e.C)
}

func randomEdits(r *rand.Rand, n int) []edit {
	weights := []struct {
		op     string
		weight int
	}{
		{addTable, 2},
		{dropTable, 1},
		{renameTable, 1},
		{addColumn, 10},
		{dropColumn, 3},
		{renameColumn, 4},
		{flipNull, 5},
		{flipDefault, 5},
		{widen, 3},
		{addEnumValue, 3},
		{dropEnumValue, 2},
		{flipUnique, 4},
		{flipCheck, 4},
		{flipIndex, 6},
		{flipForeign, 4},
		{insert, 12},
		{migrateNow, 14},
	}

	total := 0

	for _, w := range weights {
		total += w.weight
	}

	out := []edit{
		{Op: addTable},
		{Op: addColumn, B: r.IntN(12), C: r.IntN(12)},
		{Op: migrateNow},
		{Op: insert},
	}

	for len(out) < n {
		at := r.IntN(total)

		for _, w := range weights {
			if at < w.weight {
				out = append(out, edit{w.op, r.IntN(12), r.IntN(12), r.IntN(12)})

				break
			}

			at -= w.weight
		}
	}

	return out
}

// The models, as plain data: what a Go program's structs would say. Names are
// never used twice, so a column dropped and one added are two columns.
type (
	mTable struct {
		name, was string // was is its name in the database, empty if not there yet
		columns   []*mColumn
		foreign   []*mForeign
	}

	mColumn struct {
		name, was       string
		kind            int
		nullable        bool
		def             bool
		wide            bool
		values          []string // of an enum
		unique, checked bool
		index           int // 0 for none, or a kind of index
		ref             bool
	}

	mForeign struct {
		column *mColumn
		to     *mTable
		action string
	}
)

// The kinds of column.
const (
	kindInt = iota
	kindText
	kindBool
	kindFloat
	kindEnum
	kinds
)

// The kinds of index.
const (
	indexPlain = 1 + iota
	indexDown
	indexPair
	indexPartial
	indexLower
	indexInclude
	indexes
)

// lacks says what docs/databases.md lists as missing, which diff must refuse.
var lacks = map[string][]int{
	"mysql":     {indexPartial, indexInclude},
	"mariadb":   {indexPartial, indexInclude, indexLower},
	"sqlite":    {indexInclude},
	"sqlserver": {indexLower},
}

type migrator struct {
	ctx    context.Context
	d      *schema.Dialect
	db     *sql.DB
	prefix string
	made   int
	runs   int

	models []*mTable
	now    *schema.Schema                 // what the last migration made
	rows   map[*mTable][]map[*mColumn]any // what the tables hold
}

func (m *migrator) name(kind string) string {
	m.made++

	return fmt.Sprintf("%s%d", kind, m.made)
}

// once makes a statement's text its own. A driver that caches statements by their
// text would run a plan made before the table changed, or one that names an enum
// type PostgreSQL has since made again.
func (m *migrator) once(statement string) string {
	m.runs++

	return fmt.Sprintf("%s -- %d", statement, m.runs)
}

func (m *migrator) typeOf(c *mColumn, table string) (schema.EnumColumn, *schema.Enum) {
	var (
		t reflect.Type
		f schema.Facets
	)

	switch c.kind {
	case kindInt:
		t = reflect.TypeFor[int32]()

		if c.wide {
			t = reflect.TypeFor[int64]()
		}
	case kindText:
		t, f.Length = reflect.TypeFor[string](), 50

		if c.wide {
			f.Length = 120
		}
	case kindBool:
		t = reflect.TypeFor[bool]()
	case kindFloat:
		t = reflect.TypeFor[float64]()
	case kindEnum:
		e := &schema.Enum{Name: m.prefix + "enum_" + c.values[0], Values: slices.Clone(c.values)}

		return m.d.Types.Enum(m.d, c.name, e), e
	}

	typ, ok := m.d.Types.ColumnType(m.d, t, f)
	if !ok {
		panic("no type for " + t.String())
	}

	return schema.EnumColumn{Type: typ}, nil
}

// fallback is the value the default of a column gives, and zero that of a new
// required column in rows that were there before.
func fallback(c *mColumn) any {
	switch c.kind {
	case kindInt:
		return int64(7)
	case kindText:
		return "it's"
	case kindBool:
		return true
	case kindEnum:
		return c.values[len(c.values)-1]
	}

	return 2.0
}

func zero(c *mColumn) any {
	switch c.kind {
	case kindInt:
		return int64(0)
	case kindText:
		return ""
	case kindBool:
		return false
	case kindEnum:
		return c.values[0]
	}

	return 0.0
}

// schema describes the models as SchemaOf does.
func (m *migrator) schema() *schema.Schema {
	out := &schema.Schema{Format: schema.Format, Dialect: m.d.Name}

	for _, t := range m.models {
		table := &schema.Table{
			Name: t.name,
			PrimaryKey: &schema.Key{
				Name:    schema.PrimaryKeyName(m.d, t.name),
				Columns: []string{"id"},
			},
		}

		idType, _ := m.typeOf(&mColumn{kind: kindInt, wide: true}, t.name)
		table.Columns = []*schema.Column{{Name: "id", Type: idType.Type, Identity: true}}

		for i, c := range t.columns {
			held, enum := m.typeOf(c, t.name)
			column := &schema.Column{Name: c.name, Type: held.Type, Nullable: c.nullable}

			if enum != nil && held.Named {
				out.Enums = append(out.Enums, enum)
			}

			if held.Check != "" {
				column.Fill = m.d.Literal(c.values[0]) // as SchemaOf says

				table.Checks = append(table.Checks, &schema.Check{
					Name: schema.CheckName(m.d, t.name, c.name),
					Expr: held.Check,
				})
			}

			if c.def {
				value := fallback(c)
				if f, ok := value.(float64); ok {
					value = int64(f)
				}

				column.Default = m.d.Literal(value)
			}

			if c.unique {
				table.Uniques = append(table.Uniques, &schema.Key{
					Name:    schema.UniqueName(m.d, t.name, c.name),
					Columns: []string{c.name},
				})
			}

			if c.checked {
				table.Checks = append(table.Checks, &schema.Check{
					Name: schema.CheckName(m.d, t.name, c.name, "range"),
					Expr: m.d.Quote(c.name) + " >= -5",
				})
			}

			if c.index != 0 {
				table.Indexes = append(table.Indexes, m.index(t, i))
			}

			table.Columns = append(table.Columns, column)
		}

		for _, f := range t.foreign {
			table.ForeignKeys = append(table.ForeignKeys, &schema.ForeignKey{
				Name:       schema.ForeignKeyName(m.d, t.name, f.column.name),
				Columns:    []string{f.column.name},
				RefTable:   f.to.name,
				RefColumns: []string{"id"},
				OnDelete:   f.action,
			})
		}

		out.Tables = append(out.Tables, table)
	}

	out.Sort()

	return out
}

func (m *migrator) index(t *mTable, at int) *schema.Index {
	c := t.columns[at]
	other := t.columns[(at+1)%len(t.columns)]

	out := &schema.Index{
		Name:  schema.IndexName(m.d, t.name, c.name),
		Parts: []schema.IndexPart{{Column: c.name}},
	}

	switch c.index {
	case indexDown:
		out.Parts[0].Desc = true
	case indexPair:
		if other != c {
			out.Parts = append(out.Parts, schema.IndexPart{Column: other.name})
		}
	case indexPartial:
		out.Where = m.d.Quote(c.name) + " IS NOT NULL"
	case indexLower:
		out.Parts = []schema.IndexPart{{Expr: "lower(" + m.d.Quote(c.name) + ")"}}
	case indexInclude:
		out.Include = []string{"id"}
	}

	return out
}

// unsupported reports whether the models hold what the docs say this database
// has not.
func (m *migrator) unsupported() bool {
	for _, t := range m.models {
		for _, c := range t.columns {
			if slices.Contains(lacks[m.d.Name], c.index) {
				return true
			}
		}
	}

	return false
}

func (m *migrator) run(edits []edit) error {
	for _, e := range edits {
		if err := m.step(e); err != nil {
			return fmt.Errorf("%s: %w", e, err)
		}
	}

	return m.migrate()
}

func (m *migrator) step(e edit) error {
	switch e.Op {
	case migrateNow:
		return m.migrate()
	case addTable:
		if len(m.models) < 3 {
			t := &mTable{name: m.name(m.prefix + "t")}
			t.columns = []*mColumn{{name: m.name("c"), kind: kindText}}
			m.models = append(m.models, t)
		}

		return nil
	}

	if len(m.models) == 0 {
		return nil
	}

	at := e.A % len(m.models)
	t := m.models[at]

	switch e.Op {
	case insert:
		return m.insert(t)
	case renameTable:
		t.name = m.name(m.prefix + "t")

		return nil
	case dropTable:
		m.models = slices.Delete(m.models, at, at+1)

		for _, other := range m.models {
			for _, f := range slices.Clone(other.foreign) {
				if f.to == t {
					other.drop(f.column)
				}
			}
		}

		return nil
	case addColumn:
		c := &mColumn{
			name:     m.name("c"),
			kind:     e.B % kinds,
			nullable: e.C%2 == 0,
			def:      e.C%3 == 0,
		}

		if c.kind == kindEnum {
			c.values = []string{m.name("v"), m.name("v")}
		}

		t.columns = append(t.columns, c)

		return nil
	case flipForeign:
		m.flipForeign(t, m.models[e.B%len(m.models)], e.C)

		return nil
	}

	if len(t.columns) == 0 {
		return nil
	}

	c := t.columns[e.B%len(t.columns)]
	if c.ref && e.Op != renameColumn && e.Op != dropColumn {
		return nil
	}

	switch e.Op {
	case dropColumn:
		t.drop(c)
	case renameColumn:
		c.name = m.name("c")
	case flipNull:
		c.nullable = !c.nullable
	case flipDefault:
		c.def = !c.def
	case widen:
		c.wide = c.kind == kindInt || c.kind == kindText
	case addEnumValue:
		if c.kind == kindEnum {
			c.values = append(slices.Clone(c.values), m.name("v"))
		}
	case dropEnumValue:
		if n := len(c.values); n > 1 && !m.holds(t, c, c.values[n-1]) {
			c.values = slices.Clone(c.values[:n-1])
		}
	case flipUnique:
		c.unique = !c.unique && (c.kind == kindInt || c.kind == kindText)
	case flipCheck:
		c.checked = !c.checked && (c.kind == kindInt || c.kind == kindFloat)
	case flipIndex:
		kind := 1 + e.C%(indexes-1)

		switch {
		case c.index != 0:
			c.index = 0
		case kind != indexLower || c.kind == kindText:
			c.index = kind
		}
	}

	return nil
}

func (t *mTable) drop(c *mColumn) {
	t.columns = slices.DeleteFunc(slices.Clone(t.columns), func(o *mColumn) bool { return o == c })

	t.foreign = slices.DeleteFunc(slices.Clone(t.foreign), func(f *mForeign) bool {
		return f.column == c
	})
}

func (m *migrator) holds(t *mTable, c *mColumn, value any) bool {
	return slices.ContainsFunc(m.rows[t], func(r map[*mColumn]any) bool { return r[c] == value })
}

func (m *migrator) flipForeign(t, to *mTable, action int) {
	for _, f := range t.foreign {
		if f.to == to {
			t.drop(f.column)

			return
		}
	}

	c := &mColumn{
		name:     m.name("c"),
		kind:     kindInt,
		wide:     true,
		nullable: true,
		ref:      true,
	}

	if action%2 == 0 {
		c.index = indexPlain
	}

	f := &mForeign{column: c, to: to}

	// SQL Server refuses two cascading paths to a table, as the docs say.
	if m.d.Name != "sqlserver" {
		f.action = []string{"", "CASCADE", "SET NULL"}[action%3]
	}

	t.columns = append(t.columns, c)
	t.foreign = append(t.foreign, f)
}

// settle takes back what the rows would break, which is the application's to
// repair before it migrates.
func (m *migrator) settle() {
	for _, t := range m.models {
		for _, c := range t.columns {
			seen := map[any]bool{}
			rows := m.rows[t]

			// The file asks for distinct values, which nobody gives it here.
			if c.was == "" && !c.nullable && len(rows) > 0 {
				c.unique = false
			}

			for _, r := range rows {
				v := m.after(r, c)
				if v == nil && !c.nullable || c.unique && r[c] == nil {
					c.nullable, v = true, r[c]
				}

				if seen[v] {
					c.unique = false
				}

				seen[v] = true
			}
		}
	}
}

// after is what a row holds in c once migrated.
func (m *migrator) after(r map[*mColumn]any, c *mColumn) any {
	v, there := r[c]

	switch {
	case there && v == nil && !c.nullable && c.def, !there && c.def:
		return fallback(c)
	case there || c.nullable:
		return v
	}

	return zero(c)
}

func (m *migrator) migrate() error {
	m.settle()

	var renames []string

	for _, t := range m.models {
		if t.was != "" && t.was != t.name {
			renames = append(renames, t.was+"="+t.name)
		}

		for _, c := range t.columns {
			if t.was != "" && c.was != "" && c.was != c.name {
				renames = append(renames, t.was+"."+c.was+"="+c.name)
			}
		}
	}

	next := m.schema()

	plan, err := schema.Diff(m.now, next, renames...)
	if err != nil {
		return fmt.Errorf("diff: %w", err)
	}

	schema.Backfill(m.d, plan)

	script, err := schema.Script(m.d, plan)

	switch {
	case m.unsupported():
		if !errors.Is(err, schema.ErrUnsupported) {
			return fmt.Errorf("diff wrote what the docs say it refuses: %w\n%s", err, script)
		}

		for _, t := range m.models {
			for _, c := range t.columns {
				if slices.Contains(lacks[m.d.Name], c.index) {
					c.index = 0
				}
			}
		}

		return m.migrate()
	case err != nil:
		return fmt.Errorf("diff refused what no doc lists: %w", err)
	}

	if err := schematest.Apply(m.ctx, m.d, m.db, script); err != nil {
		return fmt.Errorf("up: %w\n%s", err, script)
	}

	for _, t := range m.models {
		for i, r := range m.rows[t] {
			row := map[*mColumn]any{}

			for _, c := range t.columns {
				row[c] = m.after(r, c)
			}

			m.rows[t][i] = row
		}

		t.was = t.name

		for _, c := range t.columns {
			c.was = c.name
		}
	}

	m.now = next

	if err := m.drift(); err != nil {
		return fmt.Errorf("%w\n%s", err, script)
	}

	if err := m.compare(); err != nil {
		return fmt.Errorf("%w\n%s", err, script)
	}

	return nil
}

// drift compares the database with the models, as migrate drift does.
func (m *migrator) drift() error {
	conn, err := m.db.Conn(m.ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	expected, err := m.d.Inspector.Canonical(m.ctx, m.d, conn, m.now)
	if err != nil {
		return fmt.Errorf("canonical: %w", err)
	}

	live, err := m.d.Inspector.Inspect(m.ctx, m.d, conn, m.now.Schemas)
	if err != nil {
		return fmt.Errorf("inspect: %w", err)
	}

	live.Tables = slices.DeleteFunc(live.Tables, func(t *schema.Table) bool {
		return !strings.HasPrefix(t.Name, m.prefix)
	})

	live.Enums = slices.DeleteFunc(live.Enums, func(e *schema.Enum) bool {
		return !strings.HasPrefix(e.Name, m.prefix)
	})

	schema.Reconcile(m.d, live, expected)

	plan, err := schema.Diff(live, expected)
	if err != nil {
		return err
	}

	if !plan.Empty() {
		return fmt.Errorf("drift finds %v", plan.Changes)
	}

	return nil
}

func (m *migrator) insert(t *mTable) error {
	if t.was == "" {
		return nil
	}

	var (
		columns, marks []string
		args           []any
	)

	row := map[*mColumn]any{}
	n := len(m.rows[t]) + 1

	// The columns the table has, by the names it has them under, and what the
	// models said when they were migrated: a default not migrated is not there.
	table := m.now.Table(schema.Ref{Name: t.was})

	for _, c := range t.columns {
		if c.was == "" {
			continue
		}

		// What the column holds is up to the table, which the models may have moved
		// away from: a required one takes no NULL, and a unique one no value twice.
		live := table.Column(c.was)
		empty := live.Nullable && !unique(table, live.Name)

		v := m.value(t, c, n, empty)
		if v == nil && !live.Nullable {
			v = zero(c)
		}

		row[c] = v
		columns = append(columns, c.was)
		marks = append(marks, m.d.Names.Placeholder(len(marks)+1))
		args = append(args, v)
	}

	// A column the models dropped is still there, and may be required, or unique,
	// where a second row left to its default would collide.
	for _, live := range table.Columns {
		if live.Identity || slices.Contains(columns, live.Name) {
			continue
		}

		if !live.Nullable || unique(table, live.Name) {
			return nil
		}
	}

	if len(columns) == 0 {
		return nil
	}

	_, err := m.db.ExecContext(
		m.ctx,
		m.once(fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s)",
			m.d.Quote(t.was),
			m.d.List(columns),
			strings.Join(marks, ", "),
		)),
		args...,
	)
	if err != nil {
		return err
	}

	m.rows[t] = append(m.rows[t], row)

	return nil
}

// unique reports whether the table refuses a value twice in a column.
func unique(table *schema.Table, column string) bool {
	return slices.ContainsFunc(table.Uniques, func(k *schema.Key) bool {
		return slices.Contains(k.Columns, column)
	})
}

// value is what row n holds in c, different in every row where it can be. Every
// fourth is NULL if the table takes it, which empty says, and the models do.
func (m *migrator) value(t *mTable, c *mColumn, n int, empty bool) any {
	if c.ref {
		for _, f := range t.foreign {
			if f.column == c && len(m.rows[f.to]) > 0 && n%3 != 0 {
				return int64(1 + n%len(m.rows[f.to]))
			}
		}

		return nil
	}

	if empty && c.nullable && !c.unique && n%4 == 0 {
		return nil
	}

	switch c.kind {
	case kindInt:
		return int64(100 + n)
	case kindText:
		return fmt.Sprintf("Row %d", n)
	case kindBool:
		return n%2 == 0
	case kindEnum:
		// A value the database knows: those since added come at the end.
		return c.values[0]
	}

	return float64(n) + 0.5
}

// compare reads every row back.
func (m *migrator) compare() error {
	for _, t := range m.models {
		columns := []string{"id"}
		for _, c := range t.columns {
			columns = append(columns, c.name)
		}

		rows, err := m.db.QueryContext(m.ctx, m.once(fmt.Sprintf(
			"SELECT %s FROM %s ORDER BY %s",
			m.d.List(columns),
			m.d.Quote(t.name),
			m.d.Quote("id"),
		)))
		if err != nil {
			return err
		}

		if err := m.compareRows(t, rows); err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
	}

	return nil
}

func (m *migrator) compareRows(t *mTable, rows *sql.Rows) error {
	defer rows.Close()

	n := 0

	for ; rows.Next(); n++ {
		var id int64

		into := []any{&id}

		for _, c := range t.columns {
			switch c.kind {
			case kindInt:
				into = append(into, new(sql.Null[int64]))
			case kindBool:
				into = append(into, new(sql.Null[bool]))
			case kindFloat:
				into = append(into, new(sql.Null[float64]))
			default:
				into = append(into, new(sql.Null[string]))
			}
		}

		if err := rows.Scan(into...); err != nil {
			return err
		}

		if n >= len(m.rows[t]) || id != int64(n+1) {
			return fmt.Errorf("row %d has the key %d, of %d rows", n+1, id, len(m.rows[t]))
		}

		for i, c := range t.columns {
			var got any

			switch v := into[i+1].(type) {
			case *sql.Null[int64]:
				got, _ = v.Value()
			case *sql.Null[bool]:
				got, _ = v.Value()
			case *sql.Null[float64]:
				got, _ = v.Value()
			case *sql.Null[string]:
				got, _ = v.Value()
			}

			if want := m.rows[t][n][c]; got != want {
				return fmt.Errorf(
					"row %d holds %v in %s, and should hold %v",
					id,
					got,
					c.name,
					want,
				)
			}
		}
	}

	if n != len(m.rows[t]) {
		return fmt.Errorf("%d rows, and should be %d", n, len(m.rows[t]))
	}

	return rows.Err()
}

// drop takes the tables away again, with an empty set of models.
func (m *migrator) drop() error {
	m.models = nil

	if err := m.migrate(); err != nil {
		return fmt.Errorf("drop every table: %w", err)
	}

	return nil
}

// migrated makes a run of edits against target, each run with tables of its own,
// so that one that fails leaves nothing in the way of the next.
func migrated(t *testing.T, target testdb.Target) func(edits []edit) error {
	t.Helper()

	d, err := schema.Of(target.Dialect)
	if err != nil {
		t.Fatal(err)
	}

	runs := 0

	return func(edits []edit) (err error) {
		runs++

		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("panic: %v", p)
			}
		}()

		m := &migrator{
			ctx:    t.Context(),
			d:      d,
			db:     target.DB,
			prefix: fmt.Sprintf("w%d_", runs),
			now:    &schema.Schema{Format: schema.Format, Dialect: d.Name},
			rows:   map[*mTable][]map[*mColumn]any{},
		}

		if err := m.run(edits); err != nil {
			return err
		}

		return m.drop()
	}
}

// migrateThrough runs the edits a failure was cut down to.
func migrateThrough(t *testing.T, edits []edit) {
	t.Helper()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		if err := migrated(t, target)(edits); err != nil {
			t.Fatal(err)
		}
	})
}

// Random changes to models, migrated as diff and up do it, leave the database
// as the models say, and the rows in it as they were. A change is refused only
// where docs/databases.md says so.
func TestMigrationsMatchAModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		run := migrated(t, target)

		for _, seed := range seeds(t, 8) {
			edits := randomEdits(rand.New(rand.NewPCG(seed, 2)), 40)

			err := run(edits)
			if err == nil {
				continue
			}

			edits, err = shrink(edits, err, func(edit) [][]edit { return nil }, run)

			var b strings.Builder

			for _, e := range edits {
				fmt.Fprintf(&b, "\t%s,\n", e)
			}

			t.Fatalf("seed %d: %v\n\nThe edits, for migrateThrough:\n\n%s", seed, err, &b)
		}
	})
}
