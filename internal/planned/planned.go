// Package planned says what a migration plan does to a table's columns, indexes
// and constraints, by name. A dialect's Prepare asks it when a database refuses
// a change while something else reads the column.
package planned

import (
	"slices"

	"github.com/skudra-go/ant/schema"
)

// Rename is a column's rename from its name before the plan to its name after.
// The plan may take several steps for it, as names that swap go through a
// temporary one.
type Rename struct {
	From, To string
	// Steps are the indexes of the plan's changes that make it, in order.
	Steps []int
}

// Renames returns the column renames of a table.
func Renames(changes []schema.Change, table schema.Ref) []Rename {
	var out []Rename

	for i, c := range changes {
		c, ok := c.(schema.RenameColumn)
		if !ok || c.Table != table {
			continue
		}

		at := slices.IndexFunc(out, func(r Rename) bool { return r.To == c.From })
		if at < 0 {
			out = append(out, Rename{From: c.From, To: c.To, Steps: []int{i}})

			continue
		}

		out[at].To = c.To
		out[at].Steps = append(out[at].Steps, i)
	}

	return out
}

// Names returns every name the renamed columns have, before and after. An
// expression of Plan.From has the new names, except where the diff could not
// tell that it names the column.
func Names(renames []Rename) []string {
	var out []string

	for _, r := range renames {
		out = append(out, r.From, r.To)
	}

	return out
}

// Fate is what a plan does to an index or a constraint.
type Fate struct {
	// Now is its name when the change at start runs, or "" if it is gone.
	Now string
	// Last is its name once the plan has run, or "" if the plan drops it.
	Last string
	// Steps are the indexes of the changes that rename or drop it, from start on.
	Steps []int
}

// Follow follows an index or a constraint that is called name before the plan.
func Follow(changes []schema.Change, table schema.Ref, name string, start int) Fate {
	out := Fate{Now: name, Last: name}

	for i, c := range changes {
		var (
			on       schema.Ref
			from, to string
		)

		switch c := c.(type) {
		case schema.RenameConstraint:
			on, from, to = c.Table, c.From, c.To
		case schema.RenameIndex:
			on, from, to = c.Table, c.From, c.To
		case schema.DropConstraint:
			on, from = c.Table, c.Name
		case schema.DropIndex:
			on, from = c.Table, c.Index.Name
		case schema.DropPrimaryKey:
			on, from = c.Table, c.Key.Name
		case schema.DropForeignKey:
			on, from = c.Table, c.Key.Name
		default:
			continue
		}

		if on != table || from != out.Last {
			continue
		}

		out.Last = to

		if i < start {
			out.Now = to
		} else {
			out.Steps = append(out.Steps, i)
		}

		if to == "" {
			break
		}
	}

	return out
}

// Column returns the indexes of the changes that alter and that drop a column,
// by its name after the plan's renames, or -1 for one the plan does not make.
func Column(changes []schema.Change, table schema.Ref, name string) (alter, drop int) {
	alter, drop = -1, -1

	for i, c := range changes {
		switch c := c.(type) {
		case schema.AlterColumn:
			if c.Table == table && c.From.Name == name && alter < 0 {
				alter = i
			}
		case schema.DropColumn:
			if c.Table == table && c.Column.Name == name {
				drop = i
			}
		}
	}

	return alter, drop
}
