// Package pgselect reads a PostgreSQL SELECT statement far enough to say which
// columns it names on which tables, and which columns it returns. It reads a
// subset of the grammar, the shapes raw queries take, and gives up on anything
// else, so that a caller can stay silent where it cannot be sure.
package pgselect

import "strings"

// Table is a table the caller knows the columns of.
type Table struct {
	ID      int             // the caller's own number for the table
	Columns map[string]bool // its column names, as PostgreSQL spells them
}

// Catalog returns the table schema.name, or nil for one the caller does not
// know. schema is "" when the statement does not name one.
type Catalog func(schema, name string) *Table

// Missing is a column the statement names on known tables that do not have it.
// For a qualified name, Tables is the table it names; otherwise it is every
// table of the innermost FROM list, any of which might have been meant.
type Missing struct {
	Tables []*Table
	Column string
}

// output is a column a SELECT returns, by the name a row has it under.
type output struct {
	name   string
	quoted bool // written in double quotes, so its case is as written
}

// Result is what Check found.
type Result struct {
	Missing []Missing
}

// Check reads a SELECT statement and reports the columns it names that its
// tables lack. It reports false for a statement it does not read: another kind,
// or a shape outside the subset.
//
// A name it cannot resolve for sure is never reported: one in a FROM list with
// a subquery, a function, a CTE, or a table the catalog does not know; a quoted
// name in mixed case, which only a naming convention the caller cannot see
// would produce; a quoted name with no table before it, which MySQL and
// SQLite may read as a string, as in name = "bob"; a system column such as
// ctid; an output name in WHERE or HAVING, which MySQL, MariaDB and SQLite
// allow; and any name in ORDER BY or GROUP BY when an output is named after
// its function, as count(*) is.
func Check(text string, catalog Catalog) (result Result, ok bool) {
	toks, ok := lex(text)
	if !ok {
		return Result{}, false
	}

	defer func() {
		if r := recover(); r != nil {
			if _, is := r.(unsupported); !is {
				panic(r)
			}

			result, ok = Result{}, false
		}
	}()

	q := parse(toks)

	r := &resolver{catalog: catalog}
	r.query(q, nil, nil)

	return Result{Missing: r.missing}, true
}

// outputs returns the named columns of q's first arm; * and unnamed
// expressions are left out.
func outputs(q *query) []output {
	arm := q.arms[0]
	if arm.sub != nil {
		return outputs(arm.sub)
	}

	var out []output

	for _, it := range arm.items {
		switch {
		case it.star:
		case it.alias != nil:
			out = append(out, output{it.alias.name, it.alias.quoted})
		case it.e.bare != nil:
			last := it.e.bare[len(it.e.bare)-1]
			out = append(out, output{last.name, last.quoted})
		}
	}

	return out
}

// rel is a source in a FROM list, by the name the statement can refer to it by.
type rel struct {
	name  *ident
	table *Table // nil when its columns are unknown
}

// scope is one FROM list, inside the ones of the queries around it.
type scope struct {
	rels    []rel
	outputs map[string]bool // output names, which GROUP BY and ORDER BY may use
	open    bool            // an output has a name the resolver does not know, such as count's
	outer   *scope
	ons     []*expr
}

// systemColumns are the columns PostgreSQL gives every table.
var systemColumns = map[string]bool{
	"ctid":     true,
	"xmin":     true,
	"xmax":     true,
	"cmin":     true,
	"cmax":     true,
	"tableoid": true,
}

// ctes are the CTE names in scope, which hide tables of the same name.
type ctes struct {
	names map[string]bool
	outer *ctes
}

func (c *ctes) has(name string) bool {
	for ; c != nil; c = c.outer {
		if c.names[name] {
			return true
		}
	}

	return false
}

type resolver struct {
	catalog Catalog
	missing []Missing
}

func (r *resolver) query(q *query, outer *scope, names *ctes) {
	if len(q.ctes) > 0 {
		inner := &ctes{names: map[string]bool{}, outer: names}

		// Every name of the WITH is in scope in every body, which covers
		// RECURSIVE and leaves the rest as silent as it can be.
		for _, c := range q.ctes {
			inner.names[c.name.name] = true
		}

		for _, c := range q.ctes {
			r.query(c.body, outer, inner)
		}

		names = inner
	}

	var first *scope

	for i, arm := range q.arms {
		s := r.arm(arm, outer, names)

		if i == 0 {
			first = s
		}
	}

	// ORDER BY after UNION may name only output columns, which the resolver
	// leaves alone.
	for _, e := range q.order {
		if len(q.arms) == 1 && first != nil {
			r.expr(e, first, names)
		} else {
			r.subqueries(e, outer, names)
		}
	}

	for _, e := range q.tail {
		r.expr(e, outer, names)
	}
}

// arm resolves one arm and returns its scope with its output names, for an
// ORDER BY, or nil for an arm with no FROM list of its own.
func (r *resolver) arm(c *core, outer *scope, names *ctes) *scope {
	switch {
	case c.sub != nil:
		r.query(c.sub, outer, names)

		return nil
	case c.values != nil:
		for _, e := range c.values {
			r.expr(e, outer, names)
		}

		return nil
	}

	s := &scope{outer: outer}

	for _, src := range c.from {
		r.source(src, s, names)
	}

	for _, on := range s.ons {
		r.expr(on, s, names)
	}

	for _, it := range c.items {
		if !it.star {
			r.expr(it.e, s, names)
		}
	}

	withOutputs := &scope{rels: s.rels, outer: outer, outputs: map[string]bool{}}

	for _, o := range outputs(&query{arms: []*core{c}}) {
		withOutputs.outputs[o.name] = true
	}

	// WHERE and HAVING may use output names on MySQL, MariaDB and SQLite, and
	// the resolver cannot tell which database a statement is for.
	for _, e := range c.exprs {
		r.expr(e, withOutputs, names)
	}

	// PostgreSQL names an expression's output after its function, as count
	// for count(*), which ORDER BY and GROUP BY may use, though WHERE may not
	// on any database.
	for _, it := range c.items {
		withOutputs.open = withOutputs.open || !it.star && it.alias == nil && it.e.bare == nil
	}

	for _, e := range c.group {
		r.expr(e, withOutputs, names)
	}

	return withOutputs
}

// source adds src's names to s, and resolves what src holds: a subquery, a
// function's arguments, or a join's USING columns. ON conditions wait in s
// until the whole FROM list is in.
func (r *resolver) source(src source, s *scope, names *ctes) {
	switch src := src.(type) {
	case *table:
		visible := src.alias
		if visible == nil {
			visible = &src.name
		}

		var t *Table

		switch {
		case src.renamed:
		case src.schema == nil && names.has(src.name.name):
		case src.schema == nil:
			t = r.catalog("", src.name.name)
		default:
			t = r.catalog(src.schema.name, src.name.name)
		}

		s.rels = append(s.rels, rel{name: visible, table: t})
	case *derived:
		// A lateral subquery or a function sees the sources before it.
		around := s.outer

		if src.lateral {
			// A full slice expression shares the sources so far without
			// copying them, and keeps later ones out.
			around = &scope{rels: s.rels[:len(s.rels):len(s.rels)], outer: s.outer}
		}

		if src.query != nil {
			r.query(src.query, around, names)
		}

		for _, e := range src.args {
			r.expr(e, around, names)
		}

		if src.inner != nil {
			inner := &scope{outer: s.outer}
			r.source(src.inner, inner, names)

			for _, on := range inner.ons {
				r.expr(on, inner, names)
			}
		}

		s.rels = append(s.rels, rel{name: src.name})
	case *join:
		r.source(src.left, s, names)
		left := len(s.rels)
		r.source(src.right, s, names)

		if src.on != nil {
			s.ons = append(s.ons, src.on)
		}

		for _, col := range src.using {
			r.within(s.rels[:left], col)
			r.within(s.rels[left:], col)
		}

		if src.alias != nil {
			s.rels = append(s.rels, rel{name: src.alias})
		}
	}
}

// within reports col if none of rels has it and all are known, as a USING
// column must be on both sides of its join.
func (r *resolver) within(rels []rel, col ident) {
	var tables []*Table

	for _, rl := range rels {
		if rl.table == nil || rl.table.Columns[col.name] {
			return
		}

		tables = append(tables, rl.table)
	}

	r.report(tables, col)
}

// expr resolves the columns e names in s, and its subqueries inside s.
func (r *resolver) expr(e *expr, s *scope, names *ctes) {
	for _, ref := range e.refs {
		r.ref(ref, s)
	}

	r.subqueries(e, s, names)
}

func (r *resolver) subqueries(e *expr, s *scope, names *ctes) {
	for _, q := range e.subs {
		r.query(q, s, names)
	}
}

// ref resolves one column reference as PostgreSQL does: in the innermost FROM
// list that has it, then outwards.
func (r *resolver) ref(ref colRef, s *scope) {
	switch len(ref) {
	case 1:
		col := ref[0]

		// MySQL and SQLite may read "bob" as a string, not a name.
		if col.quoted {
			return
		}

		for sc := s; sc != nil; sc = sc.outer {
			if sc.outputs[col.name] || sc.open {
				return
			}

			unknown := false

			for _, rl := range sc.rels {
				switch {
				case rl.table == nil:
					unknown = true
				case rl.table.Columns[col.name]:
					return
				}

				// A source's own name stands for its whole row.
				if rl.name != nil && rl.name.name == col.name {
					return
				}
			}

			if unknown {
				return
			}
		}

		for sc := s; sc != nil; sc = sc.outer {
			if len(sc.rels) == 0 {
				continue
			}

			tables := make([]*Table, len(sc.rels))

			for i, rl := range sc.rels {
				tables[i] = rl.table
			}

			r.report(tables, col)

			return
		}
	case 2:
		for sc := s; sc != nil; sc = sc.outer {
			for _, rl := range sc.rels {
				if rl.name == nil || rl.name.name != ref[0].name {
					continue
				}

				if rl.table != nil && !rl.table.Columns[ref[1].name] {
					r.report([]*Table{rl.table}, ref[1])
				}

				return
			}
		}
	}
}

// report adds col as missing from tables, unless it is a quoted name in mixed
// case, which only a naming convention the catalog does not know would give,
// or a system column, which every table has.
func (r *resolver) report(tables []*Table, col ident) {
	if col.quoted && col.name != strings.ToLower(col.name) || systemColumns[col.name] {
		return
	}

	r.missing = append(r.missing, Missing{Tables: tables, Column: col.name})
}
