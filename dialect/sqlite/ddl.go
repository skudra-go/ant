package sqlite

import (
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// rebuildPrefix starts the name of the table a rebuild makes, until it takes
// the old one's name.
const rebuildPrefix = "ant_new_"

// rebuildNote heads the statements of a rebuild in a migration file.
const rebuildNote = "-- SQLite's ALTER TABLE cannot make this change, so the table is made again and its rows copied:\n" +
	"-- https://www.sqlite.org/lang_altertable.html#otheralter\n"

// deferredFillNote marks the fill point of a DeferNotNull rebuild: the nullable
// ADD COLUMN already ran, and the caller's distinct UPDATE must run before the
// rebuild copies the column into the final table.
const deferredFillNote = "-- Fill the added column with distinct values with an UPDATE after the ADD COLUMN above,\n" +
	"-- before the rows are copied into the rebuilt table:\n" +
	"-- UPDATE <table> SET <column> = ...;\n"

// Prepare makes in place what SQLite's ALTER TABLE can, and rebuilds each
// table with a change it cannot: a column's type, nullability, default or
// collation, a key, a check, or a foreign key on a table that exists. An index
// is renamed by dropping it and making it again under its new name, and a
// table that other tables refer to is dropped with foreign keys checked at the
// end, after the tables that refer to it have gone or changed too. A
// constraint is not renamed: see the inspector.
func (parts) Prepare(d *schema.Dialect, p *schema.Plan) ([]schema.Change, error) {
	from, to := p.From(), p.To()

	changes := make([]schema.Change, 0, len(p.Changes))

	for _, c := range p.Changes {
		switch c := c.(type) {
		case schema.CreateIndex:
			// SQLite builds every index the one way.
			c.Index = plainIndex(c.Index)
			changes = append(changes, c)
		case schema.DropIndex:
			c.Index = plainIndex(c.Index)
			changes = append(changes, c)
		case schema.DropForeignKey:
			// A table that is dropped takes its keys with it.
			if to.Table(c.Table) != nil {
				changes = append(changes, c)
			}
		case schema.RenameConstraint:
			// No statement of SQLite's names a constraint, and only a rebuild
			// could rename one, so a constraint keeps the name its table was
			// made with, and drift compares constraints by what they are.
			continue
		default:
			changes = append(changes, c)
		}
	}

	changes = schema.Rebuild(p, changes, func(c schema.Change) bool { return inPlace(from, c) })

	out := make([]schema.Change, 0, len(changes))

	for _, c := range changes {
		switch c := c.(type) {
		case schema.RenameIndex:
			index := indexNamed(to.Table(c.Table), c.To)
			if index == nil {
				return nil, fmt.Errorf(
					"sqlite: rename index %s: %s has no index %s",
					c.From,
					c.Table,
					c.To,
				)
			}

			out = append(
				out,
				schema.DropIndex{Table: c.Table, Index: &schema.Index{Name: c.From}},
				schema.CreateIndex{Table: c.Table, Index: plainIndex(index)},
			)
		case schema.DropTable:
			if referenced(from, c.Table) {
				out = append(out, deferredDrop{c})

				continue
			}

			out = append(out, c)
		default:
			out = append(out, c)
		}
	}

	return out, nil
}

// plainIndex returns i without Concurrent, which would make a file run with no
// transaction, for nothing.
func plainIndex(i *schema.Index) *schema.Index {
	if !i.Concurrent {
		return i
	}

	out := *i
	out.Concurrent = false

	return &out
}

func indexNamed(t *schema.Table, name string) *schema.Index {
	if t == nil {
		return nil
	}

	for _, i := range t.Indexes {
		if i.Name == name {
			return i
		}
	}

	return nil
}

// referenced reports whether a foreign key in s points at the table.
func referenced(s *schema.Schema, table schema.Ref) bool {
	for _, t := range s.Tables {
		for _, k := range t.ForeignKeys {
			if k.RefTable == table.Name && k.RefSchema == table.Schema {
				return true
			}
		}
	}

	return false
}

// deferredDrop drops a table that foreign keys point at with foreign key
// checks deferred: with them on, dropping it deletes its rows, which fails, or
// cascades, while a row of another table still refers to one, though the plan
// drops or changes that table too.
type deferredDrop struct{ schema.DropTable }

func (deferredDrop) DefersForeignKeys() bool { return true }

// inPlace reports whether ALTER TABLE makes c, or SQLite has nothing to do for
// it.
func inPlace(from *schema.Schema, c schema.Change) bool {
	switch c := c.(type) {
	case schema.CreateIndex, schema.DropIndex, schema.RenameIndex,
		schema.SetTableComment, schema.SetColumnComment:
		return true
	case schema.AddForeignKey:
		return c.New // part of CREATE TABLE
	case schema.AddColumn:
		col := c.Column

		// ADD COLUMN takes no default that is an expression, nor a stored
		// generated column, nor a key; and a default given to fill the rows
		// there would stay on the column, as SQLite cannot drop it after.
		return c.Backfill == "" && c.References == nil && col.Generated == "" && !col.Identity &&
			(col.Default == "" && col.Nullable || col.Default != "" && constant(col.Default))
	case schema.DropColumn:
		return !used(from.Table(c.Table), c.Column.Name)
	}

	return false
}

// constant reports whether a default is one that ADD COLUMN takes: a literal,
// without parentheses.
func constant(def string) bool {
	list := tokens(def)

	if len(list) == 2 && (list[0].raw == "-" || list[0].raw == "+") {
		list = list[1:]
	}

	if len(list) != 1 {
		return false
	}

	switch t := list[0]; t.kind {
	case text, number:
		return true
	case word:
		switch t.upper() {
		case "NULL", "TRUE", "FALSE":
			return true
		}
	}

	return false
}

// used reports whether anything of the table besides the column itself names
// it, which DROP COLUMN refuses: a key, a check, an index, or a generated
// column. A name in an expression is found by its text, which can find one
// that is not there, and then the table is rebuilt, which is never wrong.
func used(t *schema.Table, column string) bool {
	if t == nil {
		return true
	}

	mentions := func(expr string) bool {
		return strings.Contains(strings.ToLower(expr), strings.ToLower(column))
	}

	if t.PrimaryKey != nil && slices.Contains(t.PrimaryKey.Columns, column) {
		return true
	}

	for _, k := range t.Uniques {
		if slices.Contains(k.Columns, column) {
			return true
		}
	}

	for _, k := range t.ForeignKeys {
		if slices.Contains(k.Columns, column) {
			return true
		}
	}

	for _, c := range t.Checks {
		if mentions(c.Expr) {
			return true
		}
	}

	for _, c := range t.Columns {
		if c.Generated != "" && mentions(c.Generated) {
			return true
		}
	}

	for _, i := range t.Indexes {
		if mentions(i.Where) {
			return true
		}

		for _, p := range i.Parts {
			if p.Column == column || p.Expr != "" && mentions(p.Expr) {
				return true
			}
		}
	}

	return false
}

// Statements returns the SQL for one change. A change that ALTER TABLE cannot
// make is an error here: Prepare turns it into a rebuild.
func (parts) Statements(d *schema.Dialect, change schema.Change) ([]string, error) {
	alter := func(ref schema.Ref, rest string) []string {
		return []string{"ALTER TABLE " + d.Table(ref) + " " + rest}
	}

	switch c := change.(type) {
	case schema.CreateSchema:
		return nil, unsupported("schemas, so schema " + c.Name + " cannot be made")
	case schema.CreateTable:
		out, err := createTable(d, c.Table, c.IfMissing)
		if err != nil {
			return nil, err
		}

		return []string{out}, nil
	case schema.DropTable:
		out := "DROP TABLE "

		if c.IfExists {
			out += "IF EXISTS "
		}

		return []string{out + d.Table(c.Table)}, nil
	case deferredDrop:
		return d.Statements(c.DropTable)
	case schema.RenameTable:
		return alter(c.Table, "RENAME TO "+d.Quote(c.To)), nil
	case schema.MoveTable:
		return nil, unsupported(
			"schemas, so table " + c.Table.String() + " cannot move to " + c.Schema,
		)
	case schema.AddColumn:
		if !inPlace(nil, c) {
			return nil, fmt.Errorf(
				"sqlite: ADD COLUMN cannot add %s.%s, which needs its table rebuilt: write the plan with schema.Script",
				c.Table,
				c.Column.Name,
			)
		}

		col, err := column(d, c.Column, nil)
		if err != nil {
			return nil, err
		}

		return alter(c.Table, "ADD COLUMN "+col), nil
	case schema.DropColumn:
		return alter(c.Table, "DROP COLUMN "+d.Quote(c.Column.Name)), nil
	case schema.RenameColumn:
		return alter(c.Table, "RENAME COLUMN "+d.Quote(c.From)+" TO "+d.Quote(c.To)), nil
	case schema.CreateIndex:
		out, err := createIndex(d, c.Table, c.Index)
		if err != nil {
			return nil, err
		}

		return []string{out}, nil
	case schema.DropIndex:
		return []string{"DROP INDEX " + d.Quote(c.Index.Name)}, nil
	case schema.AddForeignKey:
		if c.New {
			return nil, nil // in its CREATE TABLE
		}
	case schema.SetTableComment, schema.SetColumnComment:
		return nil, nil // SQLite keeps no comments
	case schema.RemoveEnumValue, schema.ReorderEnum:
		return nil, nil // only a warning
	case schema.Repartition:
		return nil, unsupported(
			"partitions, so table " + c.Table.String() + " cannot be partitioned",
		)
	case schema.CreateEnum, schema.AddEnumValue, schema.RenameEnumValue, schema.RebuildEnum,
		schema.DropEnum:
		return nil, unsupported("enum types: an enum is text with a CHECK")
	case schema.CreateSequence, schema.AlterSequence, schema.DropSequence:
		return nil, unsupported("sequences")
	case schema.RebuildTable:
		return rebuild(d, c)
	}

	if ref, ok := schema.TableOf(change); ok {
		return nil, fmt.Errorf(
			"sqlite: ALTER TABLE cannot %s, which needs table %s rebuilt: write the plan with schema.Script",
			change,
			ref,
		)
	}

	return nil, fmt.Errorf("sqlite: no SQL for change %T", change)
}

// column writes a column's definition. key is the primary key, when the column
// is the identity that it is made of, which SQLite writes on the column.
func column(d *schema.Dialect, c *schema.Column, key *schema.Key) (string, error) {
	var b strings.Builder
	b.WriteString(d.Quote(c.Name))
	b.WriteString(" ")
	b.WriteString(c.Type)

	if !c.Nullable || c.Identity {
		b.WriteString(" NOT NULL")
	}

	if c.Identity {
		if key == nil {
			return "", fmt.Errorf(
				"%w: SQLite generates the values of a column only for the table's whole primary key, of type integer: %s",
				schema.ErrUnsupported,
				c.Name,
			)
		}

		b.WriteString(" CONSTRAINT " + d.Quote(key.Name) + " PRIMARY KEY AUTOINCREMENT")
	}

	if c.Collation != "" {
		b.WriteString(" COLLATE ")
		b.WriteString(d.Quote(c.Collation))
	}

	switch {
	case c.Generated != "":
		b.WriteString(" GENERATED ALWAYS AS (")
		b.WriteString(c.Generated)
		b.WriteString(") STORED")
	case c.Default != "" && constant(c.Default),
		strings.EqualFold(c.Default, "CURRENT_TIMESTAMP"),
		strings.EqualFold(c.Default, "CURRENT_DATE"),
		strings.EqualFold(c.Default, "CURRENT_TIME"):
		b.WriteString(" DEFAULT ")
		b.WriteString(c.Default)
	case c.Default != "":
		// Any other default is an expression, which SQLite takes only in
		// parentheses.
		b.WriteString(" DEFAULT (")
		b.WriteString(c.Default)
		b.WriteString(")")
	}

	return b.String(), nil
}

// identityKey returns the primary key of t when an identity column is the
// whole of it, as SQLite needs, and an error for an identity it cannot have.
func identityKey(t *schema.Table) (*schema.Column, error) {
	var identity *schema.Column

	for _, c := range t.Columns {
		if !c.Identity {
			continue
		}

		k := t.PrimaryKey
		if identity != nil || k == nil || len(k.Columns) != 1 || k.Columns[0] != c.Name ||
			!strings.EqualFold(c.Type, "integer") {
			return nil, fmt.Errorf(
				"%w: SQLite generates the values of a column only for the table's whole primary key, "+
					"of type integer, so %s.%s cannot be an identity",
				schema.ErrUnsupported,
				t.Name,
				c.Name,
			)
		}

		identity = c
	}

	return identity, nil
}

func createTable(d *schema.Dialect, t *schema.Table, ifMissing bool) (string, error) {
	if t.Schema != "" {
		return "", unsupported("schemas, so table " + t.Ref().String() + " cannot be made")
	}

	if t.Partition != nil {
		return "", unsupported("partitions, so table " + t.Name + " cannot be partitioned")
	}

	identity, err := identityKey(t)
	if err != nil {
		return "", err
	}

	var lines []string

	for _, c := range t.Columns {
		var key *schema.Key

		if c == identity {
			key = t.PrimaryKey
		}

		line, err := column(d, c, key)
		if err != nil {
			return "", err
		}

		lines = append(lines, line)
	}

	if k := t.PrimaryKey; k != nil && identity == nil {
		lines = append(
			lines,
			fmt.Sprintf("CONSTRAINT %s PRIMARY KEY (%s)", d.Quote(k.Name), d.List(k.Columns)),
		)
	}

	for _, k := range t.Uniques {
		lines = append(
			lines,
			fmt.Sprintf("CONSTRAINT %s UNIQUE (%s)", d.Quote(k.Name), d.List(k.Columns)),
		)
	}

	for _, c := range t.Checks {
		lines = append(lines, fmt.Sprintf("CONSTRAINT %s CHECK (%s)", d.Quote(c.Name), c.Expr))
	}

	// SQLite adds no foreign key to a table that exists, so they are written
	// here, and AddForeignKey of a new table writes nothing.
	for _, k := range t.ForeignKeys {
		if k.RefSchema != "" {
			return "", unsupported(
				"schemas, so a foreign key cannot point at " + k.RefSchema + "." + k.RefTable,
			)
		}

		line := fmt.Sprintf(
			"CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)",
			d.Quote(k.Name),
			d.List(k.Columns),
			d.Quote(k.RefTable),
			d.List(k.RefColumns),
		)

		if k.OnDelete != "" {
			line += " ON DELETE " + k.OnDelete
		}

		if k.OnUpdate != "" {
			line += " ON UPDATE " + k.OnUpdate
		}

		lines = append(lines, line)
	}

	create := "CREATE TABLE "

	if ifMissing {
		create += "IF NOT EXISTS "
	}

	return create + d.Table(t.Ref()) + " (\n    " + strings.Join(lines, ",\n    ") + "\n)", nil
}

func createIndex(d *schema.Dialect, ref schema.Ref, i *schema.Index) (string, error) {
	switch {
	case i.Method != "":
		return "", unsupported("index methods, so index " + i.Name + " cannot use " + i.Method)
	case len(i.Include) > 0:
		return "", unsupported("INCLUDE columns, so index " + i.Name + " cannot have them")
	}

	var b strings.Builder
	b.WriteString("CREATE ")

	if i.Unique {
		b.WriteString("UNIQUE ")
	}

	b.WriteString("INDEX ")
	b.WriteString(d.Quote(i.Name))
	b.WriteString(" ON ")
	b.WriteString(d.Table(ref))

	list := make([]string, len(i.Parts))

	for n, p := range i.Parts {
		if p.Nulls != "" {
			return "", unsupported(
				"NULLS FIRST or LAST in an index, so index " + i.Name + " cannot have it",
			)
		}

		list[n] = d.Quote(p.Column)

		if p.Expr != "" {
			list[n] = "(" + p.Expr + ")"
		}

		if p.Desc {
			list[n] += " DESC"
		}
	}

	b.WriteString(" (")
	b.WriteString(strings.Join(list, ", "))
	b.WriteByte(')')

	if i.Where != "" {
		b.WriteString(" WHERE ")
		b.WriteString(i.Where)
	}

	return b.String(), nil
}

// rebuild writes the statements that make a table again with its new
// definition, as https://www.sqlite.org/lang_altertable.html#otheralter gives
// them: make the new table, copy the rows, drop the old table, give the new
// one its name, and make its indexes. The new table is made with d's DDL, so
// a dialect that replaces SQLite's makes it its own way. Foreign keys must be
// off, which the migration's -- ant:defer-foreign-keys asks for. The rename
// runs with legacy_alter_table on, so that SQLite leaves the views and
// triggers that name the table as they are, rather than refusing it, as they
// name a table it has just dropped.
func rebuild(d *schema.Dialect, r schema.RebuildTable) ([]string, error) {
	if r.From == nil || r.To == nil {
		return nil, fmt.Errorf("sqlite: rebuild needs the table before and after")
	}

	// A deferred unique NOT NULL column cannot be made NOT NULL by SQLite's
	// ALTER TABLE (#304). Add it nullable in place first; the caller fills
	// distinct values at the fill point the warning names; then rebuild from
	// the table as the ADD left it, so the copy reads the filled column into
	// the final NOT NULL table.
	var pre []string

	copyFrom := r.From

	if deferred := deferredAddColumns(r); len(deferred) > 0 {
		adjusted := *r.From
		adjusted.Columns = slices.Clone(r.From.Columns)

		for _, deferredCol := range deferred {
			open := *deferredCol
			open.Nullable = true
			open.Default = ""

			col, err := column(d, &open, nil)
			if err != nil {
				return nil, err
			}

			pre = append(pre, "ALTER TABLE "+d.Table(r.From.Ref())+" ADD COLUMN "+col)
			adjusted.Columns = append(adjusted.Columns, &open)
		}

		copyFrom = &adjusted
	}

	made := *r.To
	made.Name = rebuildPrefix + r.To.Name
	made.Indexes = nil

	create, err := d.Statements(schema.CreateTable{Table: &made})
	if err != nil {
		return nil, err
	}

	copyR := r
	copyR.From = copyFrom

	columns, values := copyR.Copied(d)
	if len(columns) == 0 {
		return nil, fmt.Errorf(
			"sqlite: table %s keeps none of its columns, so its rows cannot be copied when it is rebuilt",
			r.To.Name,
		)
	}

	newName, oldName := d.Quote(made.Name), d.Table(r.From.Ref())

	out := slices.Clone(create)
	if len(out) > 0 {
		out[0] = rebuildNote + out[0]

		if len(pre) > 0 {
			out[0] = deferredFillNote + out[0]
		}
	}

	out = append(out, fmt.Sprintf(
		"INSERT INTO %s (%s) SELECT %s FROM %s",
		newName,
		d.List(columns),
		strings.Join(values, ", "),
		oldName,
	))

	if identity, _ := identityKey(r.To); identity != nil {
		// AUTOINCREMENT never gives a value again, even one of a row that was
		// deleted: the new table goes on from the old one's highest.
		was, now := literal(r.From.Name), literal(made.Name)

		out = append(
			out,
			fmt.Sprintf(
				"UPDATE sqlite_sequence SET seq = max(seq, coalesce((SELECT seq FROM sqlite_sequence WHERE name = %s), 0)) WHERE name = %s",
				was,
				now,
			),
			fmt.Sprintf(
				"INSERT INTO sqlite_sequence (name, seq) SELECT %s, seq FROM sqlite_sequence WHERE name = %s AND NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = %s)",
				now,
				was,
				now,
			),
		)
	}

	out = append(out, keepsGuard(r.From, made.Name)...)
	out = append(out, valuesGuard(d, r, made.Name)...)

	out = append(
		out,
		"DROP TABLE "+oldName,
		"PRAGMA legacy_alter_table = ON",
		"ALTER TABLE "+newName+" RENAME TO "+d.Quote(r.To.Name),
		"PRAGMA legacy_alter_table = OFF",
	)

	for _, i := range r.To.Indexes {
		statements, err := d.Statements(
			schema.CreateIndex{Table: r.To.Ref(), Index: plainIndex(i), New: true},
		)
		if err != nil {
			return nil, err
		}

		out = append(out, statements...)
	}

	return append(pre, out...), nil
}

// guardTable holds, for a moment, what a rebuild would lose. Its check fails
// on any row, so the migration stops, and rolls back, before the old table is
// dropped.
const guardTable = "ant_rebuild_guard"

// keepsGuard returns the statements that stop a rebuild of from, whose new
// table is made, if the old table has what the models do not describe and the
// new one would not get: a trigger, an index the models do not have, or STRICT
// or WITHOUT ROWID that the new table's CREATE does not repeat. The migration
// file is written without a database, so it cannot make them again; dropped
// silently, they were gone, and drift did not see it (#470). To pass, the file
// drops them before the rebuild and makes them again after it, and adds the
// option to the CREATE TABLE above.
func keepsGuard(from *schema.Table, made string) []string {
	known := []string{literal(guardTable)}

	for _, i := range from.Indexes {
		known = append(known, literal(i.Name))
	}

	table, rebuilt := literal(from.Name), literal(made)

	return []string{
		"CREATE TEMP TABLE IF NOT EXISTS " + guardTable + " (lost text CONSTRAINT " +
			`"the rebuilt table would lose a trigger, an index the models do not have, or STRICT or WITHOUT ROWID: ` +
			`drop them before the rebuild and make them again after it, or add the option to its CREATE TABLE" ` +
			"CHECK (lost IS NULL))",
		"INSERT INTO temp." + guardTable + " (lost) " +
			"SELECT type || ' ' || name FROM sqlite_master WHERE tbl_name = " + table +
			" AND type IN ('trigger', 'index') AND sql IS NOT NULL AND name NOT IN (" + strings.Join(known, ", ") + ")" +
			" UNION ALL SELECT 'table options' FROM pragma_table_list AS was, pragma_table_list AS now" +
			" WHERE was.schema = 'main' AND was.name = " + table +
			" AND now.schema = 'main' AND now.name = " + rebuilt +
			" AND (was.strict <> now.strict OR was.wr <> now.wr)",
		"DROP TABLE temp." + guardTable,
	}
}

// valuesGuardTable holds, for a moment, the values a type change left as they
// were. Its check fails on any row, as guardTable's does.
const valuesGuardTable = "ant_values_guard"

// valuesGuard returns the statements that stop a rebuild whose new table, made,
// holds a value its column's new type cannot be read back from. SQLite keeps a
// value that does not convert as it is, so 'abc' stayed text in an integer column
// and 2.7 stayed real: the migration passed, and every later read of the row
// failed. Other databases refuse or round them. To pass, the file converts them
// before the rebuild, or in its INSERT, which is where a CAST says how.
func valuesGuard(d *schema.Dialect, r schema.RebuildTable, made string) []string {
	var out []string

	for _, change := range r.Changes {
		alter, ok := change.(schema.AlterColumn)
		if !ok || alter.From.Type == alter.To.Type || alter.To.Generated != "" {
			continue
		}

		column := d.Quote(alter.To.Name)

		unread := unreadable(column, alter.To.Type)
		if unread == "" {
			continue
		}

		message := fmt.Sprintf(
			"%s.%s holds a value that is not one of its new type, %s: "+
				"convert the values before the rebuild, or in its INSERT",
			r.To.Name,
			alter.To.Name,
			alter.To.Type,
		)

		out = append(
			out,
			"CREATE TEMP TABLE IF NOT EXISTS "+valuesGuardTable+" (value text CONSTRAINT "+
				d.Quote(message)+" CHECK (value IS NULL))",
			"INSERT INTO temp."+valuesGuardTable+" (value) SELECT CAST("+column+" AS text) FROM "+
				d.Quote(made)+" WHERE "+unread+" LIMIT 1",
			"DROP TABLE temp."+valuesGuardTable,
		)
	}

	return out
}

// unreadable returns the condition for a value in column that the driver or
// database/sql does not read as the Go types that columnType is for, or "" for a
// type that takes any value. It leaves alone what may be read, as a time in a
// form of its own: a migration refused for nothing is no better.
func unreadable(column, columnType string) string {
	t := strings.ToUpper(columnType)

	switch {
	case strings.Contains(t, "INT"):
		return "typeof(" + column + ") NOT IN ('integer', 'null')"
	case strings.Contains(t, "REAL"), strings.Contains(t, "FLOA"), strings.Contains(t, "DOUB"):
		return "typeof(" + column + ") NOT IN ('real', 'integer', 'null')"
	case t == "BOOLEAN", t == "BOOL":
		return "lower(" + column + ") NOT IN ('0', '1', 't', 'f', 'true', 'false')"
	case strings.HasPrefix(t, "DATE"), strings.HasPrefix(t, "TIMESTAMP"):
		return "typeof(" + column + ") IN ('text', 'blob') AND " + column +
			" NOT GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]*'"
	}

	return ""
}

// deferredAddColumns returns every DeferNotNull AddColumn among the changes a
// rebuild stands for, in change order, or nil when the rebuild has none. A
// single rebuild can add several deferred unique columns at once (#369 review);
// each must be added nullable in place and copied into the rebuilt table.
func deferredAddColumns(r schema.RebuildTable) []*schema.Column {
	var columns []*schema.Column

	for _, change := range r.Changes {
		if add, ok := change.(schema.AddColumn); ok && add.DeferNotNull {
			columns = append(columns, add.Column)
		}
	}

	return columns
}

// Guarded is an error: SQLite has no block that runs statements only if a
// condition holds.
func (parts) Guarded(d *schema.Dialect, condition string, scripts ...string) (string, error) {
	return "", unsupported(
		"IF blocks, so a script that runs each migration only once cannot be written: run migrate up",
	)
}
