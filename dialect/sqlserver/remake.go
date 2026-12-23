package sqlserver

import (
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant/internal/planned"
	"github.com/skudra-go/ant/schema"
)

// dropComputed drops a computed column, which the plan adds again once the
// columns have changed.
type dropComputed struct {
	Table  schema.Ref
	Column string
}

func (c dropComputed) String() string {
	return "drop computed column " + c.Table.String() + "." + c.Column
}

// Warning implements schema.Change.
func (c dropComputed) Warning() string {
	return fmt.Sprintf(
		"%s.%s is computed, and SQL Server cannot change it, or a column it reads, while it is there: it is dropped and added again further down, which rewrites the table and rebuilds its indexes and constraints.",
		c.Table,
		c.Column,
	)
}

// remade is what the column changes of a plan need around them.
type remade struct {
	// before are changes to make before the change at an index.
	before map[int][]schema.Change
	// done are the changes of the plan that before makes already.
	done map[int]bool
	// after are changes to make once every column has changed, and keys those to
	// make last, as a foreign key needs the key it points at.
	after, keys []schema.Change
	// taken are the indexes and constraints that before drops.
	taken map[object]bool
}

// object is an index or a constraint, by its name before the plan.
type object struct {
	table schema.Ref
	name  string
}

// touched is what a plan changes of one table's columns that SQL Server refuses
// while something depends on them.
type touched struct {
	from, to *schema.Table
	// start is the index of the first such change.
	start int
	// columns change, or are made again, so nothing can be on them or read them.
	columns []string
	// renamed are the names of renamed columns, before and after, when something
	// reads one. What is on such a column follows it.
	renamed []string
	// computed are the computed columns to make again, and stored those that
	// become plain ones before a rename.
	computed, stored []*schema.Column
	renames          []planned.Rename
}

// remake takes what depends on a column out of the way of its change. SQL Server
// refuses to rename a column that a check or a computed column (error 15336) or a
// filtered index (error 5074) reads, and to change the type, the nullability or
// the collation of one that any of those reads, or that an index or a key is on
// (error 5074); and it changes nothing about a computed column (error 4928). They
// are dropped before the table's first such change, and made again as the plan
// leaves them once every column has changed, with the foreign keys that point at
// them.
func remake(p *schema.Plan) remade {
	out := remade{
		before: map[int][]schema.Change{},
		done:   map[int]bool{},
		taken:  map[object]bool{},
	}

	var tables []touched

	for _, t := range p.From().Tables {
		if next := p.To().Table(t.Ref()); next != nil {
			if w := touches(p.Changes, t, next); w.start >= 0 {
				tables = append(tables, w)
			}
		}
	}

	// A foreign key between two of them goes before the first of their changes.
	slices.SortStableFunc(tables, func(a, b touched) int { return a.start - b.start })

	for _, w := range tables {
		out.table(p, w)
	}

	return out
}

// touches returns what the plan changes of t that something may be in the way
// of. Its start is -1 for nothing.
func touches(changes []schema.Change, t, next *schema.Table) touched {
	ref := t.Ref()
	w := touched{
		from:    t,
		to:      next,
		start:   -1,
		renames: planned.Renames(changes, ref),
	}
	names := planned.Names(w.renames)

	begin := func(i int) {
		if w.start < 0 || i < w.start {
			w.start = i
		}
	}

	for i, c := range changes {
		c, ok := c.(schema.AlterColumn)
		if ok && c.Table == ref && rewritten(c) &&
			(c.From.Generated == "" || c.To.Generated == "") {
			w.columns = append(w.columns, c.From.Name)

			begin(i)
		}
	}

	altered := slices.Clone(w.columns)
	reads := false

	for _, c := range t.Columns {
		if c.Generated == "" {
			continue
		}

		alter, drop := planned.Column(changes, ref, c.Name)
		stored := alter >= 0 && changes[alter].(schema.AlterColumn).To.Generated == ""

		// The plan has the new name, and SQL Server cannot give it that.
		under := mentions(c.Generated, names) || slices.Contains(names, c.Name)
		reads = reads || under

		switch {
		case stored && under:
			w.stored = append(w.stored, c)
		case stored: // where the plan does it, with nothing on it
		case under:
			w.computed = append(w.computed, c)
			w.columns = append(w.columns, c.Name)
		case drop >= 0: // by the plan, before the columns it reads change
		case alter >= 0:
			w.computed = append(w.computed, c)
			w.columns = append(w.columns, c.Name)

			begin(alter)
		case mentions(c.Generated, altered):
			w.computed = append(w.computed, c)
			w.columns = append(w.columns, c.Name)
		}
	}

	reads = reads ||
		slices.ContainsFunc(t.Checks, func(c *schema.Check) bool {
			return mentions(c.Expr, names)
		}) ||
		slices.ContainsFunc(t.Indexes, func(i *schema.Index) bool {
			return mentions(i.Where, names)
		})

	if reads {
		w.renamed = names
		begin(w.renames[0].Steps[0])
	}

	return w
}

// table drops what depends on the columns of one table, and makes it again.
func (r *remade) table(p *schema.Plan, w touched) {
	ref := w.from.Ref()

	drop := func(c schema.Change) { r.before[w.start] = append(r.before[w.start], c) }
	again := func(c schema.Change) { r.after = append(r.after, c) }

	// take leaves out the plan's own changes to an index or a constraint, which
	// go with those here, and returns its name now, which is empty when it is gone
	// already, and the one it ends with, which is empty when the plan drops it.
	take := func(table schema.Ref, name string) (now, last string) {
		if r.taken[object{table, name}] {
			return "", ""
		}

		r.taken[object{table, name}] = true
		fate := planned.Follow(p.Changes, table, name, w.start)

		for _, i := range fate.Steps {
			r.done[i] = true
		}

		return fate.Now, fate.Last
	}

	on := func(columns []string) bool {
		return slices.ContainsFunc(columns, func(c string) bool {
			return slices.Contains(w.columns, c)
		})
	}

	reads := func(expr string) bool {
		return mentions(expr, w.columns) || mentions(expr, w.renamed)
	}

	// Foreign keys first, of other tables and of this one, as they need the keys
	// they point at.
	for _, other := range p.From().Tables {
		for _, k := range other.ForeignKeys {
			points := k.RefTable == ref.Name && k.RefSchema == ref.Schema && on(k.RefColumns)

			if !points && !(other == w.from && on(k.Columns)) {
				continue
			}

			now, last := take(other.Ref(), k.Name)
			if now == "" {
				continue
			}

			drop(schema.DropForeignKey{Table: other.Ref(), Key: &schema.ForeignKey{Name: now}})

			if remaining := p.To().Table(other.Ref()); remaining != nil {
				if key := foreignKeyNamed(remaining, last); key != nil {
					r.keys = append(r.keys, schema.AddForeignKey{Table: other.Ref(), Key: key})
				}
			}
		}
	}

	var more []schema.Change

	for _, i := range w.from.Indexes {
		var columns []string

		for _, part := range i.Parts {
			columns = append(columns, part.Column)
		}

		if !on(append(columns, i.Include...)) && !reads(i.Where) {
			continue
		}

		now, last := take(ref, i.Name)
		if now == "" {
			continue
		}

		drop(schema.DropIndex{Table: ref, Index: &schema.Index{Name: now}})

		if index := indexNamed(w.to, last); index != nil {
			more = append(more, schema.CreateIndex{Table: ref, Index: plainIndex(index)})
		}
	}

	for _, k := range w.from.Uniques {
		if !on(k.Columns) {
			continue
		}

		now, last := take(ref, k.Name)
		if now == "" {
			continue
		}

		drop(schema.DropConstraint{Table: ref, Name: now})

		if key := keyNamed(w.to.Uniques, last); key != nil {
			more = append(more, schema.AddUnique{Table: ref, Key: key})
		}
	}

	for _, c := range w.from.Checks {
		if !reads(c.Expr) {
			continue
		}

		now, last := take(ref, c.Name)
		if now == "" {
			continue
		}

		drop(schema.DropConstraint{Table: ref, Name: now})

		if check := checkNamed(w.to, last); check != nil {
			more = append(more, schema.AddCheck{Table: ref, Check: check})
		}
	}

	// The primary key goes last and comes back first, as the uniques and foreign
	// keys that come back after it may need it.
	var primary *schema.Key

	if k := w.from.PrimaryKey; k != nil && on(k.Columns) {
		if now, last := take(ref, k.Name); now != "" {
			drop(schema.DropPrimaryKey{Table: ref, Key: &schema.Key{Name: now}})

			if key := w.to.PrimaryKey; key != nil && key.Name == last {
				primary = key
			}
		}
	}

	r.columns(p.Changes, w, drop, again)

	if primary != nil {
		again(schema.AddPrimaryKey{Table: ref, Key: primary})
	}

	r.after = append(r.after, more...)
}

// columns drops the computed columns that are in the way, and adds them again.
// One that the plan makes a plain column keeps its values, so it becomes one
// before the rename.
func (r *remade) columns(changes []schema.Change, w touched, drop, again func(schema.Change)) {
	ref := w.from.Ref()

	// now is a column's name when the first change runs, and the steps that would
	// rename it from then on.
	now := func(name string) (string, []int) {
		for _, rename := range w.renames {
			if rename.To == name && rename.Steps[0] >= w.start {
				return rename.From, rename.Steps
			}
		}

		return name, nil
	}

	called := func(c *schema.Column, name string) *schema.Column {
		out := *c
		out.Name = name

		return &out
	}

	for _, c := range w.stored {
		at, _ := planned.Column(changes, ref, c.Name)
		change := changes[at].(schema.AlterColumn)
		name, _ := now(c.Name)

		change.From, change.To = called(change.From, name), called(change.To, name)
		r.done[at] = true

		drop(change)
	}

	for _, c := range w.computed {
		name, steps := now(c.Name)
		alter, dropped := planned.Column(changes, ref, c.Name)

		for _, i := range slices.Concat(steps, []int{alter, dropped}) {
			if i >= 0 {
				r.done[i] = true
			}
		}

		if dropped >= 0 {
			change := changes[dropped].(schema.DropColumn)
			change.Column = called(change.Column, name)

			drop(change)

			continue // the plan adds it again itself, or does without it
		}

		drop(dropComputed{Table: ref, Column: name})

		next := w.to.Column(c.Name)
		again(schema.AddColumn{Table: ref, Column: next})

		if next.Comment != "" {
			again(schema.SetColumnComment{Table: ref, Column: next.Name, Comment: next.Comment})
		}
	}
}

// settled returns the index from which the plan changes no column, and only adds
// indexes, constraints and comments: what was dropped to change the columns comes
// back there, before anything new that may need it.
func settled(changes []schema.Change) int {
	for i, c := range slices.Backward(changes) {
		switch c.(type) {
		case schema.AddPrimaryKey, schema.AddUnique, schema.AddCheck, schema.CreateIndex,
			schema.AddForeignKey, schema.SetTableComment, schema.SetColumnComment,
			schema.DropSequence:
		default:
			return i + 1
		}
	}

	return 0
}

// rewritten reports a change of a column that SQL Server makes with ALTER
// COLUMN, or by replacing the column, which nothing may depend on.
func rewritten(c schema.AlterColumn) bool {
	return c.From.Type != c.To.Type || c.From.Nullable != c.To.Nullable ||
		c.From.Collation != c.To.Collation || c.From.Generated != "" && c.To.Generated == ""
}

// mentions reports whether an expression names one of the columns.
func mentions(expr string, columns []string) bool {
	if expr == "" || len(columns) == 0 {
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

func checkNamed(t *schema.Table, name string) *schema.Check {
	for _, c := range t.Checks {
		if c.Name == name {
			return c
		}
	}

	return nil
}
