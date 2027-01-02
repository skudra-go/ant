package ant

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"unsafe"

	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// joinedInclude loads one relation in the main query.
type joinedInclude struct {
	relation *meta.Relation
	link     meta.Link
	source   source
}

// IncludeJoined loads a many-to-one or one-to-one relation in the same query,
// through a left join, instead of the extra query IncludeOne runs. It suits a
// relation most rows have, read often enough that a round trip matters. Parents
// with the same related row each get their own value unless tracked.
//
// The join applies the relation's Where conditions and Morph type, and a has-one
// with Latest or Oldest joins only the row it picks, so the result is the one
// IncludeOne loads. That pick needs a target with a single-column key.
func (q *Query[T]) IncludeJoined[R any](rel **R) *Query[T] {
	n := q.next()

	r, link, err := linkOf(pointerTo(rel))
	if err != nil {
		n.core.fail(err)

		return n
	}

	if r.Pivot != nil {
		n.core.fail(ErrNotImplemented)

		return n
	}

	target := sourceOf[R](q.core.state)

	if err := pickable(r, link); err != nil {
		n.core.fail(err)

		return n
	}

	target.alias = "ant_joined" + strconv.Itoa(len(n.core.inJoin))
	target.nullable = true

	n.core.refs = append(n.core.refs, r.Owner)
	n.core.inJoin = append(n.core.inJoin, joinedInclude{r, link, target})

	return n
}

// addJoined puts the joined includes into a statement. A row lock stays on the
// query's own table: the includes are left joins, and PostgreSQL refuses to
// lock the side of one that can be NULL.
func (q *untyped) addJoined(stmt *qb.Select) {
	if stmt.Lock != nil && len(q.inJoin) > 0 {
		lock := *stmt.Lock

		switch {
		case stmt.From.Alias != "":
			lock.Of = stmt.From.Alias
		case stmt.From.Table != nil:
			lock.Of = stmt.From.Table.Name
		}

		stmt.Lock = &lock
	}

	for _, j := range q.inJoin {
		on := append(
			[]qb.Cond{
				qb.Compare{
					Left:  j.relation.Owner.Col(j.link.Local),
					Op:    qb.OpEq,
					Right: j.source.col(j.link.Foreign),
				},
			},
			joinedScope(j.relation, j.source, true)...)

		on = append(on, modelFilters(j.source, nil)...)

		if j.relation.Pick != nil {
			row := pickedRow{
				relation: j.relation,
				link:     j.link,
				owner:    j.relation.Owner.Col(j.link.Local),
				alias:    j.source.alias + "_pick",
			}

			key := j.source.model.Key()
			on = append(on, row.is(j.source.col(key), key, everyFilter))
		}

		stmt.Joins = append(stmt.Joins, qb.Join{
			Kind:   qb.LeftJoin,
			Source: qb.Source{Table: j.source.model.Table, Alias: j.source.alias},
			On:     on,
		})

		for _, f := range j.source.model.Stored() {
			stmt.Columns = append(stmt.Columns, qb.Selected{Value: j.source.col(f)})
		}
	}
}

// joinedScope returns the relation's scope for a join of target, as Join applies
// it: conditions on the target read target's alias. A morph condition on the
// owner's side reads the owner, even when the owner is the target's table, and
// owner says whether to keep it.
func joinedScope(r *meta.Relation, target source, owner bool) []qb.Cond {
	out := make([]qb.Cond, 0, len(r.Scope))

	for _, c := range r.Scope {
		switch {
		case ownerSide(r, c):
			if owner {
				out = append(out, c)
			}
		default:
			out = append(out, qb.Aliased(c, target.model.Table, target.alias))
		}
	}

	return out
}

// pickedRow is the one of its many rows that a has-one with Latest or Oldest is.
type pickedRow struct {
	relation *meta.Relation
	link     meta.Link
	owner    qb.Expr // what the rows are matched by, the owner's side of the link
	alias    string  // what the subquery that finds the row calls its table
}

// pickable returns the error for a has-one that picks a row, whose target has no
// single-column key to name the row by. It is nil for any other relation.
func pickable(r *meta.Relation, link meta.Link) error {
	if r.Pick == nil || link.Target.Key() != nil {
		return nil
	}

	return fmt.Errorf(
		"%w: %s on %s.%s picks one row by its key, and %s has no single-column key; use IncludeOne",
		ErrNotImplemented,
		calledName(),
		r.Owner.Type.Name(),
		r.Name,
		link.Target.Type.Name(),
	)
}

// is returns the condition that left is the field f of the picked row, the row
// IncludeOne reads: the first of the owner's rows in the pick's order, where the
// key breaks a tie. filters gives the global filters of the row's model.
func (p pickedRow) is(left qb.Expr, f *meta.Field, filters func(source) []qb.Cond) qb.Cond {
	key := p.link.Target.Key()
	inner := source{model: p.link.Target, alias: p.alias}
	one := 1

	pick := *p.relation.Pick
	pick.Value = qb.Aliased(qb.Compare{Left: pick.Value}, inner.model.Table, inner.alias).(qb.Compare).Left

	order := []qb.Order{pick}

	// SQL Server refuses a column twice in an ORDER BY.
	if pick.Value != qb.Expr(inner.col(key)) {
		order = append(order, qb.Order{Value: inner.col(key)})
	}

	stmt := &qb.Select{
		Columns: []qb.Selected{{Value: inner.col(f)}},
		From:    qb.Source{Table: inner.model.Table, Alias: inner.alias},
		Order:   order,
		Limit:   &one,
	}

	match := qb.Expr(inner.col(p.link.Foreign))

	if pivot := p.relation.Pivot; pivot != nil {
		alias := p.alias + "_pivot"

		stmt.Joins = []qb.Join{
			{
				Source: relatedPivotSource(pivot, alias),
				On: []qb.Cond{
					qb.Compare{
						Left:  qb.Column{Alias: alias, Name: pivot.Foreign},
						Op:    qb.OpEq,
						Right: match,
					},
				},
			},
		}

		match = qb.Column{Alias: alias, Name: pivot.Local}
	}

	stmt.Where = append(
		[]qb.Cond{qb.Compare{Left: match, Op: qb.OpEq, Right: p.owner}},
		joinedScope(p.relation, inner, false)...)

	stmt.Where = append(stmt.Where, filters(inner)...)

	// It is part of a relation's subquery where that is one, and what it takes
	// from the query around it moves with it.
	return qb.Compare{
		Left:  left,
		Op:    qb.OpEq,
		Right: qb.Subquery{Select: stmt, Relation: true},
	}
}

// everyFilter returns the global filters of a source, none of them ignored.
func everyFilter(s source) []qb.Cond { return modelFilters(s, nil) }

// collectJoined reads rows that hold the root's columns, then each joined model's.
func (q *untyped) collectJoined(
	ctx context.Context,
	rows exec.Rows,
) (out []unsafe.Pointer, err error) {
	defer func() { err = joinCleanup(err, rows.Close()) }()

	model := q.model()

	root := slices.Clone(q.columns())

	for _, c := range q.computed {
		root = append(root, model.Column(c.Alias))
	}

	total := len(root)

	for _, j := range q.inJoin {
		total += len(j.source.model.Stored())
	}

	dest := make([]any, total)
	joined := make([]*outerReader, len(q.inJoin))
	values := make([]unsafe.Pointer, len(q.inJoin))
	tracked := q.tracked()
	out = []unsafe.Pointer{}

	for i, j := range q.inJoin {
		joined[i] = newOuterReader(j.source.model.Stored())
	}

	for rows.Next() {
		entity := q.sources[0].alloc(1)
		column := 0

		for _, f := range root {
			dest[column] = f.Dest(entity)
			column++
		}

		for i, j := range q.inJoin {
			values[i] = j.source.alloc(1)
			joined[i].into(dest[column:], values[i])
			column += len(joined[i].fields)
		}

		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}

		for _, f := range root {
			f.InUTC(entity)
		}

		for i, j := range q.inJoin {
			value := values[i]
			if !joined[i].settle(value) {
				continue
			}

			if tracked {
				value = q.state.tracker.Load(j.source.model, value)
			}

			*(*unsafe.Pointer)(j.relation.Slot(entity)) = value
		}

		out = append(out, entity)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	if tracked {
		if err := q.rememberJoined(ctx, out); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// rememberJoined records loaded parents on tracked entities, as IncludeOne does.
// The root instance can be an earlier one, so that one gets the relation too,
// and the row, if the query locked it.
func (q *untyped) rememberJoined(ctx context.Context, items []unsafe.Pointer) error {
	model := q.model()

	for i, loaded := range items {
		instance := q.state.tracker.Load(model, loaded)
		items[i] = instance
		q.keepComputed(instance, loaded)

		if err := q.refreshLocked(ctx, instance, loaded); err != nil {
			return err
		}

		entry := q.state.tracker.Get(instance)
		if entry == nil {
			continue
		}

		for _, j := range q.inJoin {
			slot := (*unsafe.Pointer)(j.relation.Slot(loaded))
			if *slot == nil {
				continue
			}

			*(*unsafe.Pointer)(j.relation.Slot(instance)) = *slot

			key, _ := j.link.Target.KeyOf(*slot)
			entry.SetParent(j.relation, key)
		}
	}

	return nil
}

// resolveIdentity makes one instance of each row, keeping the first.
func resolveIdentity(model *meta.Model, items []unsafe.Pointer) []unsafe.Pointer {
	seen := make(map[any]unsafe.Pointer, len(items))

	for i, item := range items {
		key, ok := model.KeyOf(item)
		if !ok {
			continue
		}

		if first := seen[key]; first != nil {
			items[i] = first
		} else {
			seen[key] = item
		}
	}

	return items
}
