package sqlserver

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant/schema"
)

// Local changes, which Prepare adds to a plan.
type (
	// dropDefault drops the default of a column, whatever SQL Server named it.
	dropDefault struct {
		Table  schema.Ref
		Column string
	}
	// addDefault gives a column its default.
	addDefault struct {
		Table  schema.Ref
		Column *schema.Column
	}
)

func (c dropDefault) String() string {
	return "drop the default of " + c.Table.String() + "." + c.Column
}
func (dropDefault) Warning() string { return "" }
func (c addDefault) String() string {
	return "set the default of " + c.Table.String() + "." + c.Column.Name
}
func (addDefault) Warning() string { return "" }

// Prepare makes the plan SQL Server's. A default is a constraint, so a change
// to one drops it and adds it again. A column that changes its type, its
// nullability or its collation cannot have an index, a key, a check or a
// default on it as it changes (error 5074), so those are dropped before the
// table's first such change and made again after its last; and so are the
// foreign keys of other tables that point at it.
func (parts) Prepare(d *schema.Dialect, p *schema.Plan) ([]schema.Change, error) {
	from, to := p.From(), p.To()

	planned := plannedNames(p.Changes)
	renamed := renamedColumns(p, planned)

	// The columns of each table that change in a way nothing may depend on,
	// and where the table's first and last such change are.
	first, last := map[schema.Ref]int{}, map[schema.Ref]int{}
	altered := map[schema.Ref][]string{}

	for i, c := range p.Changes {
		if c, ok := c.(schema.AlterColumn); ok && rewritten(c) {
			if _, seen := first[c.Table]; !seen {
				first[c.Table] = i
			}

			last[c.Table] = i
			altered[c.Table] = append(altered[c.Table], c.From.Name)
		}
	}

	out := make([]schema.Change, 0, len(p.Changes))
	remake := map[schema.Ref][]schema.Change{}

	for i, c := range p.Changes {
		out = append(out, renamed.before[i]...)

		if renamed.done[i] {
			continue
		}

		column, isColumn := c.(schema.AlterColumn)
		isColumn = isColumn && rewritten(column)

		if isColumn && first[column.Table] == i {
			before, after := dependents(from, to, column.Table, altered[column.Table], planned)
			out = append(out, before...)
			remake[column.Table] = after
		}

		prepared, err := prepareOne(d, c)
		if err != nil {
			return nil, err
		}

		out = append(out, prepared...)

		if isColumn && last[column.Table] == i {
			out = append(out, remake[column.Table]...)
		}
	}

	return append(out, renamed.after...), nil
}

// aroundRenames is what a plan's column renames need besides: changes to make
// before the change at an index, those of the plan that are then done already,
// and changes to make at the end.
type aroundRenames struct {
	before map[int][]schema.Change
	done   map[int]bool
	after  []schema.Change
}

// renamedColumns drops the checks and the filtered indexes that read a column
// before the plan renames it, and makes them again at the end, as the plan leaves
// them: SQL Server refuses to rename a column that one of them uses (error 15336).
// It adds what it drops to planned, as Prepare leaves it alone from then on.
func renamedColumns(p *schema.Plan, planned map[string]bool) aroundRenames {
	out := aroundRenames{before: map[int][]schema.Change{}, done: map[int]bool{}}

	first, columns := map[schema.Ref]int{}, map[schema.Ref][]string{}

	for i, c := range p.Changes {
		if c, ok := c.(schema.RenameColumn); ok {
			if _, seen := first[c.Table]; !seen {
				first[c.Table] = i
			}

			// Those of From have the columns' new names already.
			columns[c.Table] = append(columns[c.Table], c.To)
		}
	}

	// leave follows an object through the plan, which may rename or drop it, and
	// returns the name it ends with, or "" if it is dropped.
	leave := func(table schema.Ref, name string) string {
		planned[name] = true

		for i, c := range p.Changes {
			switch c := c.(type) {
			case schema.RenameConstraint:
				if c.Table == table && c.From == name {
					name, out.done[i] = c.To, true
				}
			case schema.RenameIndex:
				if c.Table == table && c.From == name {
					name, out.done[i] = c.To, true
				}
			case schema.DropConstraint:
				if c.Table == table && c.Name == name {
					out.done[i] = true

					return ""
				}
			case schema.DropIndex:
				if c.Table == table && c.Index.Name == name {
					out.done[i] = true

					return ""
				}
			}
		}

		return name
	}

	for _, t := range p.From().Tables {
		ref := t.Ref()
		if len(columns[ref]) == 0 {
			continue
		}

		next := p.To().Table(ref)
		at := first[ref]

		for _, c := range t.Checks {
			if !mentions(c.Expr, columns[ref]) {
				continue
			}

			out.before[at] = append(out.before[at], schema.DropConstraint{Table: ref, Name: c.Name})

			if name := leave(ref, c.Name); name != "" && next != nil {
				for _, again := range next.Checks {
					if again.Name == name {
						out.after = append(out.after, schema.AddCheck{Table: ref, Check: again})
					}
				}
			}
		}

		for _, i := range t.Indexes {
			if !mentions(i.Where, columns[ref]) {
				continue
			}

			out.before[at] = append(
				out.before[at],
				schema.DropIndex{Table: ref, Index: plainIndex(i)},
			)

			if name := leave(ref, i.Name); name != "" && next != nil {
				if again := indexNamed(next, name); again != nil {
					out.after = append(
						out.after,
						schema.CreateIndex{Table: ref, Index: plainIndex(again)},
					)
				}
			}
		}
	}

	return out
}

// prepareOne returns what one change of the plan becomes.
func prepareOne(d *schema.Dialect, c schema.Change) ([]schema.Change, error) {
	switch c := c.(type) {
	case schema.AlterColumn:
		var out []schema.Change

		defaultChanges := c.From.Default != c.To.Default || rewritten(c) && c.From.Default != ""

		if defaultChanges && c.From.Default != "" && c.From.Generated == "" {
			out = append(out, dropDefault{c.Table, c.From.Name})
		}

		out = append(out, c)

		if defaultChanges && c.To.Default != "" && c.To.Generated == "" {
			out = append(out, addDefault{c.Table, c.To})
		}

		return out, nil
	case schema.DropColumn:
		if c.Column.Default != "" && c.Column.Generated == "" {
			return []schema.Change{dropDefault{c.Table, c.Column.Name}, c}, nil
		}

		return []schema.Change{c}, nil
	case schema.CreateIndex:
		c.Index = plainIndex(c.Index)

		return []schema.Change{c}, nil
	case schema.DropIndex:
		c.Index = plainIndex(c.Index)

		return []schema.Change{c}, nil
	}

	return []schema.Change{c}, nil
}

// rewritten reports a change of a column that SQL Server makes with ALTER
// COLUMN, or by replacing the column, which nothing may depend on.
func rewritten(c schema.AlterColumn) bool {
	return c.From.Type != c.To.Type || c.From.Nullable != c.To.Nullable ||
		c.From.Collation != c.To.Collation || c.From.Generated != "" && c.To.Generated == ""
}

// plannedNames are the indexes and constraints that the plan itself drops or
// makes, which Prepare leaves to it.
func plannedNames(changes []schema.Change) map[string]bool {
	out := map[string]bool{}

	for _, c := range changes {
		switch c := c.(type) {
		case schema.CreateIndex:
			out[c.Index.Name] = true
		case schema.DropIndex:
			out[c.Index.Name] = true
		case schema.AddUnique:
			out[c.Key.Name] = true
		case schema.AddCheck:
			out[c.Check.Name] = true
		case schema.AddPrimaryKey:
			out[c.Key.Name] = true
		case schema.DropPrimaryKey:
			out[c.Key.Name] = true
		case schema.DropConstraint:
			out[c.Name] = true
		case schema.AddForeignKey:
			out[c.Key.Name] = true
		case schema.DropForeignKey:
			out[c.Key.Name] = true
		case schema.RenameConstraint:
			out[c.From], out[c.To] = true, true
		case schema.RenameIndex:
			out[c.From], out[c.To] = true, true
		}
	}

	return out
}

// dependents returns the changes that drop what depends on columns of table,
// in from, and those that make it again, as to has it.
func dependents(
	from, to *schema.Schema,
	table schema.Ref,
	columns []string,
	planned map[string]bool,
) (before, after []schema.Change) {
	t, next := from.Table(table), to.Table(table)
	if t == nil || next == nil {
		return nil, nil
	}

	uses := func(list []string) bool {
		return slices.ContainsFunc(list, func(c string) bool { return slices.Contains(columns, c) })
	}

	keep := func(name string) bool { return !planned[name] }

	// Foreign keys first, of other tables and of this one, as they need the
	// keys they point at.
	var dropKeys, addKeys []schema.Change

	for _, other := range from.Tables {
		for _, k := range other.ForeignKeys {
			points := k.RefTable == table.Name && k.RefSchema == table.Schema && uses(k.RefColumns)
			own := other.Ref() == table && uses(k.Columns)

			if !points && !own || !keep(k.Name) {
				continue
			}

			dropKeys = append(dropKeys, schema.DropForeignKey{Table: other.Ref(), Key: k})

			if remaining := to.Table(other.Ref()); remaining != nil {
				if again := foreignKeyNamed(remaining, k.Name); again != nil {
					addKeys = append(addKeys, schema.AddForeignKey{Table: other.Ref(), Key: again})
				}
			}
		}
	}

	before = append(before, dropKeys...)

	for _, i := range t.Indexes {
		var on []string

		for _, part := range i.Parts {
			on = append(on, part.Column)
		}

		if !uses(append(on, i.Include...)) && !mentions(i.Where, columns) || !keep(i.Name) {
			continue
		}

		before = append(before, schema.DropIndex{Table: table, Index: plainIndex(i)})

		if again := indexNamed(next, i.Name); again != nil {
			after = append(after, schema.CreateIndex{Table: table, Index: plainIndex(again)})
		}
	}

	for _, k := range t.Uniques {
		if !uses(k.Columns) || !keep(k.Name) {
			continue
		}

		before = append(before, schema.DropConstraint{Table: table, Name: k.Name})

		if again := keyNamed(next.Uniques, k.Name); again != nil {
			after = append(after, schema.AddUnique{Table: table, Key: again})
		}
	}

	for _, c := range t.Checks {
		if !mentions(c.Expr, columns) || !keep(c.Name) {
			continue
		}

		before = append(before, schema.DropConstraint{Table: table, Name: c.Name})

		for _, again := range next.Checks {
			if again.Name == c.Name {
				after = append(after, schema.AddCheck{Table: table, Check: again})
			}
		}
	}

	// The primary key goes last and comes back first, as the uniques and
	// foreign keys that come back after it may need it.
	if k := t.PrimaryKey; k != nil && uses(k.Columns) && keep(k.Name) {
		before = append(before, schema.DropPrimaryKey{Table: table, Key: k})

		if next.PrimaryKey != nil && next.PrimaryKey.Name == k.Name {
			after = append(
				[]schema.Change{schema.AddPrimaryKey{Table: table, Key: next.PrimaryKey}},
				after...)
		}
	}

	return before, append(after, addKeys...)
}

// mentions reports whether an expression names one of the columns.
func mentions(expr string, columns []string) bool {
	if expr == "" {
		return false
	}

	for _, t := range tokens(expr) {
		name := t.raw

		if t.kind == quoted {
			name = t.name()
		} else if t.kind != word {
			continue
		}

		if slices.ContainsFunc(columns, func(c string) bool { return strings.EqualFold(c, name) }) {
			return true
		}
	}

	return false
}

func indexNamed(t *schema.Table, name string) *schema.Index {
	for _, i := range t.Indexes {
		if i.Name == name {
			return i
		}
	}

	return nil
}

func keyNamed(keys []*schema.Key, name string) *schema.Key {
	for _, k := range keys {
		if k.Name == name {
			return k
		}
	}

	return nil
}

func foreignKeyNamed(t *schema.Table, name string) *schema.ForeignKey {
	for _, k := range t.ForeignKeys {
		if k.Name == name {
			return k
		}
	}

	return nil
}

// plainIndex returns i without Concurrent: SQL Server builds an index online
// only in its Enterprise edition.
func plainIndex(i *schema.Index) *schema.Index {
	if !i.Concurrent {
		return i
	}

	out := *i
	out.Concurrent = false

	return &out
}

// Statements returns the SQL for one change.
func (p parts) Statements(d *schema.Dialect, change schema.Change) ([]string, error) {
	alter := func(ref schema.Ref, rest string) []string {
		return []string{"ALTER TABLE " + d.Table(ref) + " " + rest}
	}

	switch c := change.(type) {
	case schema.CreateSchema:
		return []string{
			"IF SCHEMA_ID(" + literal(
				c.Name,
			) + ") IS NULL EXEC(" + literal(
				"CREATE SCHEMA "+d.Quote(c.Name),
			) + ")",
		}, nil
	case schema.CreateTable:
		out, err := p.createTable(d, c.Table)
		if err != nil {
			return nil, err
		}

		if c.IfMissing {
			out = "IF OBJECT_ID(" + literal(d.Table(c.Table.Ref())) + ", N'U') IS NULL\n" + out
		}

		return []string{out}, nil
	case schema.DropTable:
		out := "DROP TABLE "

		if c.IfExists {
			out += "IF EXISTS "
		}

		return []string{out + d.Table(c.Table)}, nil
	case schema.RenameTable:
		return []string{rename(d.Table(c.Table), c.To, "")}, nil
	case schema.MoveTable:
		var out []string

		moved := d.Table(schema.Ref{Schema: c.Schema, Name: c.Table.Name})

		if c.Schema == "" {
			// ALTER SCHEMA takes a name, not SCHEMA_NAME().
			out = append(out, dynamic(
				"N'ALTER SCHEMA ' + QUOTENAME(SCHEMA_NAME()) + N' TRANSFER ' + "+literal(
					d.Table(c.Table),
				),
			))
		} else {
			out = append(out, "ALTER SCHEMA "+d.Quote(c.Schema)+" TRANSFER "+d.Table(c.Table))
		}

		if c.To != "" && c.To != c.Table.Name {
			out = append(out, rename(moved, c.To, ""))
		}

		return out, nil
	case schema.AddColumn:
		return p.addColumn(d, c), nil
	case schema.DropColumn:
		return alter(c.Table, "DROP COLUMN "+d.Quote(c.Column.Name)), nil
	case schema.RenameColumn:
		return []string{rename(d.Table(c.Table)+"."+d.Quote(c.From), c.To, "COLUMN")}, nil
	case schema.AlterColumn:
		return p.alterColumn(d, c)
	case dropDefault:
		return []string{dropDefaultOf(d, c.Table, c.Column)}, nil
	case addDefault:
		return alter(
			c.Table,
			"ADD DEFAULT "+defaultValue(c.Column)+" FOR "+d.Quote(c.Column.Name),
		), nil
	case schema.AddPrimaryKey:
		return alter(
			c.Table,
			fmt.Sprintf(
				"ADD CONSTRAINT %s PRIMARY KEY (%s)",
				d.Quote(c.Key.Name),
				d.List(c.Key.Columns),
			),
		), nil
	case schema.DropPrimaryKey:
		return alter(c.Table, "DROP CONSTRAINT "+d.Quote(c.Key.Name)), nil
	case schema.AddUnique:
		return alter(c.Table, "ADD "+unique(d, c.Key)), nil
	case schema.AddCheck:
		return alter(c.Table, "ADD "+check(d, c.Check)), nil
	case schema.DropConstraint:
		return alter(c.Table, "DROP CONSTRAINT "+d.Quote(c.Name)), nil
	case schema.RenameConstraint:
		// A constraint is an object of the table's schema.
		return []string{
			rename(d.Table(schema.Ref{Schema: c.Table.Schema, Name: c.From}), c.To, "OBJECT"),
		}, nil
	case schema.CreateIndex:
		out, err := createIndex(d, c.Table, c.Index)
		if err != nil {
			return nil, err
		}

		return []string{out}, nil
	case schema.DropIndex:
		return []string{"DROP INDEX " + d.Quote(c.Index.Name) + " ON " + d.Table(c.Table)}, nil
	case schema.RenameIndex:
		return []string{rename(d.Table(c.Table)+"."+d.Quote(c.From), c.To, "INDEX")}, nil
	case schema.AddForeignKey:
		return alter(c.Table, "ADD "+foreignKey(d, c.Key)), nil
	case schema.DropForeignKey:
		return alter(c.Table, "DROP CONSTRAINT "+d.Quote(c.Key.Name)), nil
	case schema.SetTableComment:
		return []string{comment(d, c.Table, "", c.Comment)}, nil
	case schema.SetColumnComment:
		return []string{comment(d, c.Table, c.Column, c.Comment)}, nil
	case schema.CreateSequence:
		return []string{fmt.Sprintf(
			"CREATE SEQUENCE %s AS bigint START WITH %d INCREMENT BY %d",
			d.Quote(c.Sequence.Name),
			cmp.Or(c.Sequence.Start, 1),
			cmp.Or(c.Sequence.Increment, 1),
		)}, nil
	case schema.AlterSequence:
		out := "ALTER SEQUENCE " + d.Quote(c.To.Name)

		// SQL Server has no START WITH to change: RESTART sets the next value,
		// which is what a new start is for in a sequence that is not yet used.
		if cmp.Or(c.From.Start, 1) != cmp.Or(c.To.Start, 1) {
			out += fmt.Sprintf(" RESTART WITH %d", cmp.Or(c.To.Start, 1))
		}

		if cmp.Or(c.From.Increment, 1) != cmp.Or(c.To.Increment, 1) {
			out += fmt.Sprintf(" INCREMENT BY %d", cmp.Or(c.To.Increment, 1))
		}

		return []string{out}, nil
	case schema.DropSequence:
		return []string{"DROP SEQUENCE " + d.Quote(c.Sequence)}, nil
	case schema.RemoveEnumValue, schema.ReorderEnum:
		return nil, nil // only a warning
	case schema.Repartition:
		return nil, unsupported(
			"partitions that ant makes, so table " + c.Table.String() + " cannot be partitioned",
		)
	case schema.CreateEnum, schema.AddEnumValue, schema.RenameEnumValue, schema.RebuildEnum,
		schema.DropEnum:
		return nil, unsupported("enum types: an enum is nvarchar with a CHECK")
	}

	return nil, fmt.Errorf("sqlserver: no SQL for change %T", change)
}

// rename renames an object with sp_rename, which takes the old name quoted, as
// a path, and the new one bare.
func rename(object, to, kind string) string {
	out := "EXEC sp_rename " + literal(object) + ", " + literal(to)

	if kind != "" {
		out += ", " + literal(kind)
	}

	return out
}

// dynamic runs SQL that an expression builds, in one statement: T-SQL needs no
// semicolon between the two, and up then runs them as one.
func dynamic(expr string) string {
	return "DECLARE @ant_sql nvarchar(max) = " + expr + "\nEXEC sp_executesql @ant_sql"
}

// dropDefaultOf drops a column's default, found by the column, as SQL Server
// names one itself.
func dropDefaultOf(d *schema.Dialect, table schema.Ref, column string) string {
	name := literal(d.Table(table))

	return "DECLARE @ant_sql nvarchar(max) = (\n" +
		"    SELECT N'ALTER TABLE ' + " + literal(d.Table(table)) + " + N' DROP CONSTRAINT ' + QUOTENAME(dc.name)\n" +
		"    FROM sys.default_constraints dc\n" +
		"    JOIN sys.columns c ON c.object_id = dc.parent_object_id AND c.column_id = dc.parent_column_id\n" +
		"    WHERE dc.parent_object_id = OBJECT_ID(" + name + ") AND c.name = " + literal(column) + "\n" +
		")\n" +
		"IF @ant_sql IS NOT NULL EXEC sp_executesql @ant_sql"
}

// comment sets the MS_Description of a table, or of one of its columns, which
// is what SQL Server's tools show as its description. An empty one removes it.
func comment(d *schema.Dialect, table schema.Ref, column, text string) string {
	schemaName := literal(table.Schema)

	if table.Schema == "" {
		schemaName = "@ant_schema"
	}

	target := fmt.Sprintf(
		"@level0type = N'SCHEMA', @level0name = %s, @level1type = N'TABLE', @level1name = %s",
		schemaName,
		literal(table.Name),
	)

	minor := "0"

	if column != "" {
		target += ", @level2type = N'COLUMN', @level2name = " + literal(column)

		minor = fmt.Sprintf(
			"COLUMNPROPERTY(OBJECT_ID(%s), %s, 'ColumnId')",
			literal(d.Table(table)),
			literal(column),
		)
	}

	exists := fmt.Sprintf(
		"EXISTS (SELECT 1 FROM sys.extended_properties WHERE class = 1 AND major_id = OBJECT_ID(%s) AND minor_id = %s AND name = N'MS_Description')",
		literal(d.Table(table)),
		minor,
	)

	var out strings.Builder

	if table.Schema == "" {
		out.WriteString("DECLARE @ant_schema sysname = SCHEMA_NAME()\n")
	}

	if text == "" {
		out.WriteString(
			"IF " + exists + "\n    EXEC sp_dropextendedproperty @name = N'MS_Description', " + target,
		)

		return out.String()
	}

	value := "@name = N'MS_Description', @value = " + literal(text) + ", " + target

	out.WriteString("IF " + exists + "\n    EXEC sp_updateextendedproperty " + value + "\n")
	out.WriteString("ELSE\n    EXEC sp_addextendedproperty " + value)

	return out.String()
}

func (p parts) addColumn(d *schema.Dialect, c schema.AddColumn) []string {
	add := "ALTER TABLE " + d.Table(c.Table) + " ADD "

	if c.References != nil || c.DeferNotNull {
		// Added NULL, for the rows to be filled, then made NOT NULL: see the
		// change. A unique column whose zero default would duplicate every
		// existing row takes the same shape (#304).
		open := *c.Column
		open.Nullable = true

		return []string{
			add + addedColumn(d, &open),
			"ALTER TABLE " + d.Table(c.Table) + " ALTER COLUMN " + definition(d, c.Column),
		}
	}

	if c.Backfill == "" {
		return []string{add + addedColumn(d, c.Column)}
	}

	// The default fills existing rows, then goes, so the column ends up as the
	// model declares it.
	filled := *c.Column
	filled.Default = c.Backfill

	return []string{add + column(d, &filled), dropDefaultOf(d, c.Table, c.Column.Name)}
}

func (p parts) alterColumn(d *schema.Dialect, c schema.AlterColumn) ([]string, error) {
	table := d.Table(c.Table)

	if c.From.Identity != c.To.Identity {
		verb := "add IDENTITY to"

		if c.From.Identity {
			verb = "take IDENTITY from"
		}

		return nil, fmt.Errorf(
			"%w: SQL Server cannot %s column %s.%s: make a new column, copy the values into it, and drop the old one, by hand",
			schema.ErrUnsupported,
			verb,
			c.Table,
			c.To.Name,
		)
	}

	switch {
	case c.Replaces():
		return []string{
			"ALTER TABLE " + table + " DROP COLUMN " + d.Quote(c.From.Name),
			"ALTER TABLE " + table + " ADD " + addedColumn(d, c.To),
		}, nil
	case c.From.Generated != "":
		// A computed column becomes a plain one through a new column that takes
		// its values.
		temp := "ant_new_" + c.To.Name
		open := *c.To
		open.Name, open.Nullable, open.Default = temp, true, ""

		out := []string{
			"ALTER TABLE " + table + " ADD " + column(d, &open),
			"UPDATE " + table + " SET " + d.Quote(temp) + " = " + d.Quote(c.From.Name),
			"ALTER TABLE " + table + " DROP COLUMN " + d.Quote(c.From.Name),
			rename(table+"."+d.Quote(temp), c.To.Name, "COLUMN"),
		}

		if !c.To.Nullable {
			out = append(out, fillNull(d, c)...)
			out = append(out, "ALTER TABLE "+table+" ALTER COLUMN "+definition(d, c.To))
		}

		return out, nil
	case rewritten(c) && c.Fill != "":
		var out []string

		// The default is of the new type, so the column takes that first.
		if c.From.Type != c.To.Type {
			open := *c.To
			open.Nullable = true
			out = append(out, "ALTER TABLE "+table+" ALTER COLUMN "+definition(d, &open))
		}

		out = append(out, fillNull(d, c)...)

		return append(out, "ALTER TABLE "+table+" ALTER COLUMN "+definition(d, c.To)), nil
	case rewritten(c):
		return []string{"ALTER TABLE " + table + " ALTER COLUMN " + definition(d, c.To)}, nil
	}

	return nil, nil // a default alone, which Prepare made changes of its own
}

// fillNull returns the statement that gives rows that hold NULL the column's
// default, or none if the change fills nothing.
func fillNull(d *schema.Dialect, c schema.AlterColumn) []string {
	if c.Fill == "" {
		return nil
	}

	filled := *c.To
	filled.Default = c.Fill

	return []string{d.FillNull(c.Table, c.To.Name, defaultValue(&filled))}
}

// definition writes what ALTER COLUMN takes: the type, the collation and the
// nullability.
func definition(d *schema.Dialect, c *schema.Column) string {
	out := d.Quote(c.Name) + " " + c.Type

	if c.Collation != "" {
		out += " COLLATE " + c.Collation
	}

	if c.Nullable {
		return out + " NULL"
	}

	return out + " NOT NULL"
}

// column writes a column's definition. A generated column is computed and
// persisted, cast to its type, as SQL Server would otherwise take the type of
// the expression.
func column(d *schema.Dialect, c *schema.Column) string {
	if c.Generated != "" {
		out := fmt.Sprintf("%s AS CAST((%s) AS %s) PERSISTED", d.Quote(c.Name), c.Generated, c.Type)

		if !c.Nullable {
			out += " NOT NULL"
		}

		return out
	}

	var b strings.Builder
	b.WriteString(d.Quote(c.Name))
	b.WriteString(" ")
	b.WriteString(c.Type)

	if c.Collation != "" {
		b.WriteString(" COLLATE ")
		b.WriteString(c.Collation)
	}

	if c.Identity {
		b.WriteString(" IDENTITY(1,1)")
	}

	if c.Nullable && !c.Identity {
		b.WriteString(" NULL")
	} else {
		b.WriteString(" NOT NULL")
	}

	if c.Default != "" && !c.Identity {
		b.WriteString(" DEFAULT ")
		b.WriteString(defaultValue(c))
	}

	return b.String()
}

// addedColumn is column for one added to a table that may hold rows. SQL Server
// leaves a nullable column NULL in them whatever its default, unless told to use
// it, as every other database does.
func addedColumn(d *schema.Dialect, c *schema.Column) string {
	out := column(d, c)

	if c.Nullable && c.Default != "" && c.Generated == "" && !c.Identity {
		out += " WITH VALUES"
	}

	return out
}

// defaultValue writes a default in parentheses, and a bit's true or false as
// 1 or 0, which is all T-SQL reads for one.
func defaultValue(c *schema.Column) string {
	def := c.Default

	if typeName(c.Type) == "bit" {
		switch strings.ToLower(def) {
		case "true":
			def = "1"
		case "false":
			def = "0"
		}
	}

	return "(" + def + ")"
}

func unique(d *schema.Dialect, k *schema.Key) string {
	return fmt.Sprintf("CONSTRAINT %s UNIQUE (%s)", d.Quote(k.Name), d.List(k.Columns))
}

func check(d *schema.Dialect, c *schema.Check) string {
	return fmt.Sprintf("CONSTRAINT %s CHECK (%s)", d.Quote(c.Name), c.Expr)
}

func foreignKey(d *schema.Dialect, k *schema.ForeignKey) string {
	out := fmt.Sprintf(
		"CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s)",
		d.Quote(k.Name),
		d.List(k.Columns),
		d.Table(schema.Ref{Schema: k.RefSchema, Name: k.RefTable}),
		d.List(k.RefColumns),
	)

	// SQL Server spells RESTRICT NO ACTION, its default.
	if action := strings.ToUpper(
		k.OnDelete,
	); action != "" && action != "RESTRICT" &&
		action != "NO ACTION" {
		out += " ON DELETE " + action
	}

	if action := strings.ToUpper(
		k.OnUpdate,
	); action != "" && action != "RESTRICT" &&
		action != "NO ACTION" {
		out += " ON UPDATE " + action
	}

	return out
}

func (p parts) createTable(d *schema.Dialect, t *schema.Table) (string, error) {
	if t.Partition != nil {
		return "", unsupported(
			"partitions that ant makes, so table " + t.Name + " cannot be partitioned",
		)
	}

	var lines []string

	for _, c := range t.Columns {
		lines = append(lines, column(d, c))
	}

	if k := t.PrimaryKey; k != nil {
		lines = append(
			lines,
			fmt.Sprintf("CONSTRAINT %s PRIMARY KEY (%s)", d.Quote(k.Name), d.List(k.Columns)),
		)
	}

	for _, k := range t.Uniques {
		lines = append(lines, unique(d, k))
	}

	for _, c := range t.Checks {
		lines = append(lines, check(d, c))
	}

	return "CREATE TABLE " + d.Table(
		t.Ref(),
	) + " (\n    " + strings.Join(
		lines,
		",\n    ",
	) + "\n)", nil
}

func createIndex(d *schema.Dialect, ref schema.Ref, i *schema.Index) (string, error) {
	if method := strings.ToLower(i.Method); method != "" && method != "btree" {
		return "", unsupported(
			"index method " + i.Method + ", so index " + i.Name + " cannot use it",
		)
	}

	list := make([]string, len(i.Parts))

	for n, part := range i.Parts {
		switch {
		case part.Expr != "":
			return "", unsupported(
				"indexes on expressions, so index " + i.Name + " cannot be on " + part.Expr +
					": index a generated column that holds it",
			)
		case part.Nulls != "":
			return "", unsupported(
				"NULLS FIRST or LAST in an index, so index " + i.Name + " cannot have it",
			)
		}

		list[n] = d.Quote(part.Column)

		if part.Desc {
			list[n] += " DESC"
		}
	}

	var b strings.Builder
	b.WriteString("CREATE ")

	if i.Unique {
		b.WriteString("UNIQUE ")
	}

	b.WriteString(
		"INDEX " + d.Quote(i.Name) + " ON " + d.Table(ref) + " (" + strings.Join(list, ", ") + ")",
	)

	if len(i.Include) > 0 {
		b.WriteString(" INCLUDE (" + d.List(i.Include) + ")")
	}

	if i.Where != "" {
		b.WriteString(" WHERE " + i.Where)
	}

	return b.String(), nil
}
