package mysql

import (
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant/internal/planned"
	"github.com/skudra-go/ant/schema"
)

// renameRead renames columns of a table together with what reads them. MySQL
// refuses to rename a column that a check, a generated column, an index on an
// expression, or another column's default reads (errors 3959, 3108, 3837 and
// 3766), unless the same ALTER TABLE drops that or writes it again. As one
// statement it runs whole or not at all, which matters where nothing else of a
// migration rolls back.
type renameRead struct {
	Table   schema.Ref
	Renames []planned.Rename
	// Keyed says a foreign key is on a renamed column, or points at one. MySQL
	// then renames only in place (error 1846), which a statement that also adds a
	// check or computes a column is not, so there are three statements: what reads
	// the columns goes, they are renamed, and it comes back.
	Keyed bool
	// Columns are the columns that read a renamed one, written again. One that
	// the plan changes or drops further down is a plain column until then.
	Columns []rewritten
	// Checks and Indexes go before the rename, by name, and those the plan does
	// not change come back with it.
	DropChecks, DropIndexes []string
	Checks                  []*schema.Check
	Indexes                 []*schema.Index
}

// rewritten is a column that reads a renamed one: Plain is what it is without its
// expression, under the name it has before, and To what it is after. Computed says
// the expression generates it, rather than being its default.
type rewritten struct {
	Plain, To *schema.Column
	Computed  bool
}

func (c renameRead) String() string {
	names := make([]string, len(c.Renames))

	for i, r := range c.Renames {
		names[i] = r.From + " to " + r.To
	}

	return fmt.Sprintf("rename columns of %s: %s", c.Table, strings.Join(names, ", "))
}

// Warning implements schema.Change. MySQL copies the table to add a check or to
// compute a column again, and reads it all to make an index on an expression, and
// neither lets a write in. Only a default needs nothing of the kind.
func (c renameRead) Warning() string {
	if len(c.Checks)+len(c.DropIndexes) == 0 &&
		!slices.ContainsFunc(c.Columns, func(w rewritten) bool { return w.Computed }) {
		return ""
	}

	return fmt.Sprintf(
		"something reads a column this renames, so MySQL goes through all of %s, and writes to it wait until it is done.",
		c.Table,
	)
}

// renames returns what replaces changes of the plan, by their indexes, so that
// each table with a renamed column that something reads renames its columns in
// one statement. MariaDB follows a rename through all of it by itself.
func (p parts) renames(d *schema.Dialect, plan *schema.Plan) (map[int][]schema.Change, error) {
	if p.maria {
		return nil, nil
	}

	replaced := map[int][]schema.Change{}

	for _, t := range plan.From().Tables {
		ref := t.Ref()
		renames, next := planned.Renames(plan.Changes, ref), plan.To().Table(ref)

		if len(renames) == 0 || next == nil {
			continue
		}

		change := renameRead{Table: ref, Renames: renames}
		names := planned.Names(renames)
		first := renames[0].Steps[0]

		// taken leaves out the plan's own changes to a check or an index that the
		// rename drops, and returns the name it ends with and the change that gives it
		// that name, or -1 when the plan leaves it as it is.
		taken := func(name string) (string, int) {
			fate := planned.Follow(plan.Changes, ref, name, first)
			last := -1

			for _, step := range fate.Steps {
				replaced[step], last = nil, step
			}

			return fate.Last, last
		}

		for _, c := range t.Checks {
			if !mentions(c.Expr, names) {
				continue
			}

			change.DropChecks = append(change.DropChecks, c.Name)

			name, step := taken(c.Name)
			again := checkNamed(next, name)

			switch {
			case again == nil:
			case step < 0:
				change.Checks = append(change.Checks, again)
			default:
				replaced[step] = []schema.Change{schema.AddCheck{Table: ref, Check: again}}
			}
		}

		for _, i := range t.Indexes {
			if !slices.ContainsFunc(i.Parts, func(part schema.IndexPart) bool {
				return mentions(part.Expr, names)
			}) {
				continue
			}

			change.DropIndexes = append(change.DropIndexes, i.Name)

			name, step := taken(i.Name)
			again := indexNamed(next, name)

			switch {
			case again == nil:
			case step < 0:
				change.Indexes = append(change.Indexes, again)
			default:
				replaced[step] = []schema.Change{
					schema.CreateIndex{Table: ref, Index: plainIndex(again)},
				}
			}
		}

		for _, c := range t.Columns {
			if !mentions(c.Generated, names) && !mentions(c.Default, names) {
				continue
			}

			plain := *c
			plain.Generated, plain.Default = "", ""

			for _, r := range renames {
				if r.To == c.Name {
					plain.Name = r.From
				}
			}

			to := next.Column(c.Name)

			if alter, drop := planned.Column(plan.Changes, ref, c.Name); alter >= 0 || drop >= 0 {
				later := plain
				later.Name = c.Name
				to = &later
			}

			change.Columns = append(
				change.Columns,
				rewritten{Plain: &plain, To: to, Computed: c.Generated != ""},
			)
		}

		if len(change.DropChecks)+len(change.DropIndexes)+len(change.Columns) == 0 {
			continue
		}

		change.Keyed = keyedColumn(plan.From(), ref, renames)

		for _, r := range renames {
			if err := schema.CheckNames(d, schema.RenameColumn{To: r.To}); err != nil {
				return nil, err
			}

			for _, step := range r.Steps {
				replaced[step] = nil
			}
		}

		replaced[first] = []schema.Change{change}
	}

	return replaced, nil
}

// keyedColumn reports whether a foreign key of s is on a renamed column of the
// table, or points at one. s has the new names.
func keyedColumn(s *schema.Schema, table schema.Ref, renames []planned.Rename) bool {
	renamed := func(columns []string) bool {
		return slices.ContainsFunc(renames, func(r planned.Rename) bool {
			return slices.Contains(columns, r.To)
		})
	}

	return slices.ContainsFunc(s.Tables, func(t *schema.Table) bool {
		return slices.ContainsFunc(t.ForeignKeys, func(k *schema.ForeignKey) bool {
			return t.Ref() == table && renamed(k.Columns) ||
				table == (schema.Ref{Schema: k.RefSchema, Name: k.RefTable}) &&
					renamed(k.RefColumns)
		})
	})
}

// renameColumns writes the statements of a renameRead.
func (p parts) renameColumns(d *schema.Dialect, c renameRead) ([]string, error) {
	var before, rename, after []string

	for _, name := range c.DropChecks {
		before = append(before, "DROP CHECK "+d.Quote(name))
	}

	for _, name := range c.DropIndexes {
		before = append(before, "DROP INDEX "+d.Quote(name))
	}

	for _, r := range c.Renames {
		if c.Keyed || !slices.ContainsFunc(c.Columns, func(w rewritten) bool {
			return w.Plain.Name == r.From
		}) {
			rename = append(rename, "RENAME COLUMN "+d.Quote(r.From)+" TO "+d.Quote(r.To))
		}
	}

	for _, w := range c.Columns {
		modify := "MODIFY COLUMN " + p.column(d, w.To)

		switch {
		case c.Keyed:
			before = append(before, "MODIFY COLUMN "+p.column(d, w.Plain))

			if w.To.Generated != "" || w.To.Default != "" {
				after = append(after, modify)
			}
		case w.Plain.Name == w.To.Name:
			after = append(after, modify)
		default:
			after = append(
				after,
				"CHANGE COLUMN "+d.Quote(w.Plain.Name)+" "+p.column(d, w.To),
			)
		}
	}

	for _, again := range c.Checks {
		after = append(after, "ADD "+check(d, again))
	}

	for _, again := range c.Indexes {
		name, columns, err := p.index(d, again)
		if err != nil {
			return nil, err
		}

		after = append(after, "ADD "+name+" "+columns)
	}

	statements := [][]string{slices.Concat(before, rename, after)}

	if c.Keyed {
		statements = [][]string{before, rename, after}
	}

	var out []string

	for _, list := range statements {
		if len(list) > 0 {
			out = append(
				out,
				"ALTER TABLE "+d.Table(c.Table)+"\n    "+strings.Join(list, ",\n    "),
			)
		}
	}

	return out, nil
}

// mentions reports whether an expression names one of the columns. A function
// with a column's name counts too, which costs only a check or an index made
// again.
func mentions(expr string, columns []string) bool {
	for _, t := range tokens(expr, true) {
		name := t.raw

		switch t.kind {
		case word:
		case quoted:
			name = strings.ReplaceAll(name[1:max(len(name)-1, 1)], "``", "`")
		default:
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
