package schema

import (
	"fmt"
	"slices"
	"strings"
)

// RebuildTable makes a table again with a new definition and copies its rows
// into it, for a database that cannot make some changes in place: SQLite's
// ALTER TABLE cannot change a column or a constraint. Rebuild makes it from
// the changes of a plan that it stands for.
type RebuildTable struct {
	// From is the table as the plan finds it, after the plan's renames, and To
	// is the table as the plan leaves it.
	From, To *Table
	// Fill holds the value each new column of To that existing rows need
	// takes in the copied rows, by column: the backfill of a new NOT NULL
	// column. For a column both have, it is what a row that holds NULL takes,
	// as the column becomes NOT NULL.
	Fill map[string]string
	// Changes are the changes it stands for, in the plan's order.
	Changes []Change
}

// String implements Change. It names what the rebuild is for.
func (c RebuildTable) String() string {
	what := make([]string, len(c.Changes))

	for i, change := range c.Changes {
		what[i] = change.String()
	}

	return fmt.Sprintf("rebuild table %s to %s", c.To.Ref(), strings.Join(what, "; "))
}

// Warning implements Change. It repeats the warnings of the changes it stands
// for.
func (c RebuildTable) Warning() string {
	var out []string

	for _, change := range c.Changes {
		if w := change.Warning(); w != "" {
			out = append(out, w)
		}
	}

	return strings.Join(out, " ")
}

// DefersForeignKeys reports that foreign keys must not be enforced while the
// table is rebuilt: dropping the old table would delete, or refuse, the rows
// that refer to it.
func (RebuildTable) DefersForeignKeys() bool { return true }

// Copied returns the columns of To that take their values from From's rows,
// each with the expression that reads it, in To's order: a column both have,
// by name, with Fill in place of NULL if it has one, and a new column that existing rows need a value in, from Fill. A
// generated column is left out, as the database computes it, and so is a new
// column with a default, which fills it.
func (c RebuildTable) Copied(d *Dialect) (columns, values []string) {
	for _, col := range c.To.Columns {
		if col.Generated != "" {
			continue
		}

		if c.From.Column(col.Name) != nil {
			value := d.Quote(col.Name)

			if fill := c.Fill[col.Name]; fill != "" {
				value = "COALESCE(" + value + ", " + fill + ")"
			}

			columns = append(columns, col.Name)
			values = append(values, value)

			continue
		}

		if fill, ok := c.Fill[col.Name]; ok && fill != "" {
			columns = append(columns, col.Name)
			values = append(values, fill)
		}
	}

	return columns, values
}

// Deferring is implemented by a change that must run with foreign key checks
// off, which Script marks with DeferForeignKeys.
type Deferring interface {
	DefersForeignKeys() bool
}

// TableOf returns the table that a change alters, for a change to one table
// that the table keeps, or false for anything else: a change that creates,
// drops, renames or moves a table, renames a column, or is about a type or a
// sequence. An index or a foreign key that a new table gets is a change to it
// too.
func TableOf(c Change) (Ref, bool) {
	switch c := c.(type) {
	case AddColumn:
		return c.Table, true
	case DropColumn:
		return c.Table, true
	case AlterColumn:
		return c.Table, true
	case AddPrimaryKey:
		return c.Table, true
	case DropPrimaryKey:
		return c.Table, true
	case AddUnique:
		return c.Table, true
	case AddCheck:
		return c.Table, true
	case DropConstraint:
		return c.Table, true
	case RenameConstraint:
		return c.Table, true
	case CreateIndex:
		return c.Table, true
	case DropIndex:
		return c.Table, true
	case RenameIndex:
		return c.Table, true
	case AddForeignKey:
		return c.Table, true
	case DropForeignKey:
		return c.Table, true
	case SetTableComment:
		return c.Table, true
	case SetColumnComment:
		return c.Table, true
	case Repartition:
		return c.Table, true
	}

	return Ref{}, false
}

// Rebuild returns changes with every table that has a change inPlace reports
// false for rebuilt: all of that table's changes, as TableOf finds them, give
// way to one RebuildTable where the first of them was. A table the plan
// creates or drops is never rebuilt, and its changes stay as they are. The
// rebuilt table is p.From's, as the renames before it leave it, and p.To's.
func Rebuild(p *Plan, changes []Change, inPlace func(Change) bool) []Change {
	from, to := p.From(), p.To()

	rebuilt := map[Ref]bool{}

	for _, c := range changes {
		ref, ok := TableOf(c)
		if !ok || inPlace(c) || from.Table(ref) == nil || to.Table(ref) == nil {
			continue
		}

		rebuilt[ref] = true
	}

	if len(rebuilt) == 0 {
		return changes
	}

	out := make([]Change, 0, len(changes))
	at := map[Ref]int{}

	for _, c := range changes {
		ref, ok := TableOf(c)
		if !ok || !rebuilt[ref] {
			out = append(out, c)

			continue
		}

		i, seen := at[ref]
		if !seen {
			i = len(out)
			at[ref] = i

			out = append(out, RebuildTable{
				From: from.Table(ref),
				To:   to.Table(ref),
				Fill: map[string]string{},
			})
		}

		r := out[i].(RebuildTable)
		r.Changes = append(r.Changes, c)

		if add, ok := c.(AddColumn); ok && add.Backfill != "" {
			r.Fill[add.Column.Name] = add.Backfill
		}

		if alter, ok := c.(AlterColumn); ok && alter.Fill != "" {
			r.Fill[alter.To.Name] = alter.Fill
		}

		out[i] = r
	}

	return slices.Clip(out)
}
