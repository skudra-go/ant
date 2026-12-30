package dialect

import (
	"fmt"
	"slices"

	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/qb"
)

// rowsAlias names the derived table that holds the rows a write is about to
// change.
const rowsAlias = "ant_rows"

// seen is what the renderer learned from writing a value or the conditions of an
// UPDATE or DELETE.
type seen struct {
	// reads says that a subquery reads the table being written, or may.
	reads bool
	// sets holds the assignments whose columns it reads.
	sets []setRead
	// lazies holds what its Lazy conditions built, for writing it again.
	lazies []built
}

// setRead is a read of a column that the statement also assigns: that of the
// assignment at index. In raw SQL it is only a word that looks like the column,
// so it is not sure.
type setRead struct {
	index int
	sure  bool
}

// readsSet reports whether the value reads the column of the assignment at index.
func (s *seen) readsSet(index int) bool {
	return slices.ContainsFunc(s.sets, func(r setRead) bool { return r.index == index })
}

// watch runs body, which writes a part of a write on table, and returns what that
// part reads. Its subqueries are written as they are, with no derived table
// around them.
func (r *renderer) watch(table *qb.TableRef, set []qb.Assignment, body func()) seen {
	r.writing, r.assigned, r.inner = table, set, true
	r.read, r.maybe, r.sets = false, false, nil
	r.recording, r.lazies = true, nil

	body()

	out := seen{
		reads:  r.read || r.maybe,
		sets:   r.sets,
		lazies: r.lazies,
	}

	r.writing, r.assigned, r.inner = nil, nil, false
	r.read, r.maybe, r.sets = false, false, nil
	r.recording, r.lazies = false, nil

	return out
}

// again runs body, which writes a part seen before, giving its Lazy conditions
// what they built the first time.
func (r *renderer) again(s seen, body func()) {
	r.replay = s.lazies

	body()

	r.replay = nil
}

// note records a read of the column that the assignment at index sets.
func (r *renderer) note(index int, sure bool) {
	at := slices.IndexFunc(r.sets, func(s setRead) bool { return s.index == index })

	switch {
	case at < 0:
		r.sets = append(r.sets, setRead{index, sure})
	case sure:
		r.sets[at].sure = true
	}
}

// noteColumn records that a value reads e, if e is a column of the table being
// written that the statement assigns.
func (r *renderer) noteColumn(e qb.Column) {
	if e.Alias != "" || e.Table != nil && e.Table.Name != r.writing.Name {
		return
	}

	for i, a := range r.assigned {
		if a.Column == e.Name {
			r.note(i, true)

			return
		}
	}
}

// noteText records the assigned columns that raw SQL names.
func (r *renderer) noteText(q string) {
	for i, a := range r.assigned {
		if namesTable(q, a.Column) {
			r.note(i, false)
		}
	}
}

// bound reports whether e is a value the application sends, one of the row an
// upsert would insert, or the column's default, none of which reads the table.
func bound(e qb.Expr) bool {
	switch e := e.(type) {
	case qb.Param, *qb.Param, qb.Default:
		return true
	case qb.Column:
		return e.Alias == "excluded"
	}

	return false
}

// watchSet writes the assignments of a write on table, and returns what each
// reads, or nil if every one is a bound value.
func (r *renderer) watchSet(table *qb.TableRef, set []qb.Assignment) []seen {
	var found []seen

	for i, a := range set {
		if i > 0 {
			r.write(", ")
		}

		r.quote(a.Column)
		r.write(" = ")

		if bound(a.Value) {
			r.expr(a.Value)

			continue
		}

		if found == nil {
			found = make([]seen, len(set))
		}

		found[i] = r.watch(table, set, func() { r.expr(a.Value) })
	}

	return found
}

// assignInOrder orders the assignments of a statement that runs them one after
// another, so that each reads every column as it was before the statement, as
// the SQL standard has it: whatever reads a column goes before what assigns it.
// It returns nil if they are in such an order already. Those that no order can
// serve, as two columns that trade values, are marked in frozen, and the order
// holds once their values come from elsewhere.
func assignInOrder(found []seen, frozen []bool) []int {
	inOrder := true

	for i := range found {
		for _, s := range found[i].sets {
			if !frozen[i] && s.index < i {
				inOrder = false
			}
		}
	}

	if inOrder {
		return nil
	}

	left := make([]int, len(found))
	for i := range left {
		left[i] = i
	}

	order := make([]int, 0, len(found))

	// readBy returns the assignment, of those left, that reads the column i sets.
	readBy := func(i int) int {
		return slices.IndexFunc(left, func(j int) bool {
			return j != i && !frozen[j] && found[j].readsSet(i)
		})
	}

	for len(left) > 0 {
		at := slices.IndexFunc(left, func(i int) bool { return readBy(i) < 0 })
		if at < 0 {
			frozen[left[readBy(left[0])]] = true

			continue
		}

		order = append(order, left[at])
		left = slices.Delete(left, at, at+1)
	}

	return order
}

// update writes an UPDATE whose values and conditions all read the rows as they
// were before it, as the SQL standard has it. PostgreSQL and SQL Server see to
// that themselves. MySQL and MariaDB run SET from left to right, so a value reads
// what an earlier one assigned. There, and on SQLite, a subquery in SET reads the
// rows that the statement has changed already, and on MySQL one in WHERE is
// refused, or reads them too.
//
// Where the database needs it, the statement is watched as it is written, and
// written another way if it reads something it changes, which few do.
func (r *renderer) update(s *qb.Update) {
	if len(s.Returning) > 0 {
		r.need(ReturningUpdate)
	}

	start, args := r.sql.Len(), len(r.args)

	r.write("UPDATE ")
	r.table(s.Table)
	r.write(" SET ")

	switch {
	case r.s.WrapSelfReads && len(s.Keys) == 0:
		r.writes(s.Table, func() {
			r.assignments(s.Set)
			r.updateRows(s, false)
		})

		return
	case !r.s.SetReadsWritten:
		r.assignments(s.Set)
		r.updateRows(s, false)

		return
	}

	found := r.watchSet(s.Table, s.Set)
	reads := slices.ContainsFunc(found, func(f seen) bool { return f.reads })

	if !r.s.SetInOrder {
		r.updateRows(s, reads)

		return
	}

	where := r.watch(s.Table, nil, func() { r.updateRows(s, false) })
	frozen := make([]bool, len(found))

	for i := range found {
		frozen[i] = found[i].reads && len(s.Keys) > 0
	}

	order := assignInOrder(found, frozen)
	join := r.s.WrapSelfReads && where.reads || slices.Contains(frozen, true)

	if r.err != nil || !join && order == nil {
		return
	}

	if join && len(s.Keys) == 0 {
		r.err = tradedColumns(r.d)

		return
	}

	r.sql.Truncate(start)
	r.args = r.args[:args]

	r.write("UPDATE ")
	r.table(s.Table)

	if join {
		r.joinRows(
			s.Table,
			s.Keys,
			func() {
				for i, a := range s.Set {
					if i < len(frozen) && frozen[i] {
						r.write(", ")
						r.again(found[i], func() { r.expr(a.Value) })
						r.write(" AS ")
						r.quote(Numbered("ant_v", i+1))
					}
				}
			},
			func() {
				r.again(where, func() { r.where(s.Where) })
			},
		)
	}

	r.write(" SET ")

	for n := range s.Set {
		i := n

		if order != nil {
			i = order[n]
		}

		if n > 0 {
			r.write(", ")
		}

		if join {
			r.quote(s.Table.Name)
			r.write(".")
		}

		r.quote(s.Set[i].Column)
		r.write(" = ")

		switch {
		case found == nil:
			r.expr(s.Set[i].Value)
		case frozen[i]:
			r.quote(rowsAlias)
			r.write(".")
			r.quote(Numbered("ant_v", i+1))
		default:
			r.again(found[i], func() { r.expr(s.Set[i].Value) })
		}
	}

	if !join {
		r.again(where, func() { r.updateRows(s, false) })
	}
}

// updateRows writes what follows the assignments of an UPDATE. With once, the
// database must work out every value before it writes a row, as SQLite does for
// an UPDATE with a FROM.
func (r *renderer) updateRows(s *qb.Update, once bool) {
	r.output(s.Returning, "INSERTED")

	switch {
	case s.From != nil:
		if !r.s.UpdateFrom && r.err == nil {
			r.err = fmt.Errorf("%w: UPDATE ... FROM", errs.ErrUnsupported)
		}

		r.write(" FROM ")
		r.source(*s.From)
	case once:
		r.write(" FROM (SELECT 1) AS ")
		r.quote(rowsAlias)
	}

	r.where(s.Where)
	r.returning(s.Returning)
}

// delete writes a DELETE, whose conditions read the rows as they were before it,
// as those of update do.
func (r *renderer) delete(s *qb.Delete) {
	if len(s.Returning) > 0 {
		r.need(ReturningDelete)
	}

	start, args := r.sql.Len(), len(r.args)

	r.write("DELETE FROM ")
	r.table(s.Table)

	rows := func() {
		r.output(s.Returning, "DELETED")
		r.where(s.Where)
		r.returning(s.Returning)
	}

	switch {
	case !r.s.WrapSelfReads:
		rows()

		return
	case len(s.Keys) == 0:
		r.writes(s.Table, rows)

		return
	}

	where := r.watch(s.Table, nil, rows)
	if r.err != nil || !where.reads {
		return
	}

	r.sql.Truncate(start)
	r.args = r.args[:args]

	r.write("DELETE ")
	r.table(s.Table)
	r.write(" FROM ")
	r.table(s.Table)

	r.joinRows(s.Table, s.Keys, func() {}, func() {
		r.again(where, func() { r.where(s.Where) })
	})
}

// joinRows joins the table being written to the keys of the rows to write, and to
// the values that values adds, which MySQL and MariaDB work out for every row
// before they write one. The LIMIT keeps them from merging the two.
func (r *renderer) joinRows(table *qb.TableRef, keys []string, values, where func()) {
	r.write(" JOIN (SELECT ")

	for i, key := range keys {
		if i > 0 {
			r.write(", ")
		}

		r.quote(table.Name)
		r.write(".")
		r.quote(key)
		r.write(" AS ")
		r.quote(Numbered("ant_k", i+1))
	}

	r.apart = r.s.WrapSelfReads

	values()

	r.write(" FROM ")
	r.table(table)

	where()

	r.apart = false

	r.write(" LIMIT " + r.s.Unlimited + ") AS ")
	r.quote(rowsAlias)
	r.write(" ON ")

	for i, key := range keys {
		if i > 0 {
			r.write(" AND ")
		}

		r.quote(table.Name)
		r.write(".")
		r.quote(key)
		r.write(" = ")
		r.quote(rowsAlias)
		r.write(".")
		r.quote(Numbered("ant_k", i+1))
	}
}

// tradedColumns refuses a write whose values read each other's columns, on a
// database that would give one of them the other's new value.
func tradedColumns(d Dialect) error {
	return fmt.Errorf(
		"%w: values that read each other's columns, as two that trade places, in an upsert on %s",
		errs.ErrUnsupported,
		d.Name(),
	)
}

// assignConflict writes the assignments of ON DUPLICATE KEY UPDATE, which run from
// left to right too. There is no row to join there, so those that no order can
// serve are refused, unless only a word in raw SQL says so.
func (r *renderer) assignConflict(s *qb.Insert) {
	start, args := r.sql.Len(), len(r.args)
	set := s.Conflict.Set
	found := r.watchSet(s.Table, set)
	frozen := make([]bool, len(found))
	order := assignInOrder(found, frozen)

	if slices.Contains(frozen, true) {
		for i := range found {
			found[i].sets = slices.DeleteFunc(found[i].sets, func(s setRead) bool {
				return !s.sure
			})
		}

		clear(frozen)

		order = assignInOrder(found, frozen)

		if slices.Contains(frozen, true) && r.err == nil {
			r.err = tradedColumns(r.d)
		}
	}

	if order == nil || r.err != nil {
		return
	}

	r.sql.Truncate(start)
	r.args = r.args[:args]

	for n, i := range order {
		if n > 0 {
			r.write(", ")
		}

		r.quote(set[i].Column)
		r.write(" = ")
		r.again(found[i], func() { r.expr(set[i].Value) })
	}
}
