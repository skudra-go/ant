package ant

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// Merger builds a MERGE. Start one with Merge.
type Merger[T any] struct {
	table *Table[T]
	stmt  qb.Merge
	err   error
}

// Merge combines source rows into T's table, deciding per row what to do, which
// Upsert cannot: one statement can update, insert, and delete. Clauses run in the
// order added, and the first that fits a row wins. PostgreSQL has it from version
// 15.
//
//	ant.Merge(&db.Stock, db.Staged.Query(), ant.EqCol(&Stock.SKU, &Staged.SKU)).
//		WhenMatchedIf(ant.Eq(&Staged.Count, 0)).Delete().
//		WhenMatched(ant.SetExpr(&Stock.Count, ant.Col(&Staged.Count))).
//		WhenNotMatched(ant.Into(&Stock.SKU, &Staged.SKU), ant.Into(&Stock.Count, &Staged.Count)).
//		Exec(ctx)
func Merge[T, S any](t *Table[T], source *Query[S], on ...Cond) *Merger[T] {
	m := &Merger[T]{table: t}

	model, err := t.model()
	if err != nil {
		m.err = err

		return m
	}

	if err := source.problems(); err != nil {
		m.err = err

		return m
	}

	if source.model() == model {
		m.err = fmt.Errorf("ant: Merge needs a source other than %s", model.Type.Name())

		return m
	}

	m.stmt.Table = model.Table

	m.stmt.Using = qb.Source{
		Sub:   source.statement(source.selection()),
		Alias: source.model().Table.Name,
	}

	merged := And(on...)
	if merged.err != nil {
		m.err = merged.err

		return m
	}

	m.stmt.On = []qb.Cond{merged.node}

	return m
}

func (m *Merger[T]) add(a qb.MergeAction) *Merger[T] {
	n := *m
	n.stmt.Actions = append(append([]qb.MergeAction(nil), m.stmt.Actions...), a)

	return &n
}

func assignments(set []Assignment) ([]qb.Assignment, error) {
	var err error

	out := make([]qb.Assignment, 0, len(set))

	for _, a := range set {
		err = errors.Join(err, a.err)
		out = append(out, a.node)
	}

	return out, err
}

// WhenMatched updates target rows that have a source row.
func (m *Merger[T]) WhenMatched(set ...Assignment) *Merger[T] {
	return m.matched(nil, set)
}

// WhenMatchedIf updates matched rows that also meet a condition.
func (m *Merger[T]) WhenMatchedIf(c Cond, set ...Assignment) *Merger[T] {
	return m.matched(&c, set)
}

func (m *Merger[T]) matched(c *Cond, set []Assignment) *Merger[T] {
	nodes, err := assignments(set)
	action := qb.MergeAction{Matched: true, Set: nodes}

	if c != nil {
		err = errors.Join(err, c.err)
		action.If = []qb.Cond{c.node}
	}

	n := m.add(action)
	n.err = errors.Join(n.err, err)

	return n
}

// Delete turns the last clause, which must have no assignments, into a delete.
func (m *Merger[T]) Delete() *Merger[T] {
	n := m.add(qb.MergeAction{})
	last := len(n.stmt.Actions) - 1

	n.stmt.Actions = n.stmt.Actions[:last]

	if last == 0 || !n.stmt.Actions[last-1].Matched || len(n.stmt.Actions[last-1].Set) > 0 {
		n.err = errors.Join(
			n.err,
			errors.New("ant: Delete follows WhenMatched with no assignments"),
		)

		return n
	}

	n.stmt.Actions[last-1].Delete = true

	return n
}

// WhenNotMatched inserts source rows with no target row. Each mapping names a
// target column and the source value for it.
func (m *Merger[T]) WhenNotMatched(insert ...Mapping) *Merger[T] {
	action := qb.MergeAction{}

	var err error

	for _, mapping := range insert {
		if mapping.err != nil {
			err = errors.Join(err, mapping.err)

			continue
		}

		action.Columns = append(action.Columns, mapping.dst.Column)
		action.Values = append(action.Values, mapping.node)
	}

	n := m.add(action)
	n.err = errors.Join(n.err, err)

	return n
}

// Exec runs the statement and returns the number of rows changed.
func (m *Merger[T]) Exec(ctx context.Context) (int64, error) {
	if m.err != nil {
		return 0, m.err
	}

	if len(m.stmt.Actions) == 0 {
		return 0, errors.New("ant: Merge has no WHEN clause")
	}

	stmt := m.stmt

	model, err := m.table.model()
	if err != nil {
		return 0, err
	}

	stmt.Actions, err = maintained(model, stmt.Actions, m.table.state.settings.timestamp())
	if err != nil {
		return 0, err
	}

	n, err := m.table.state.run(ctx, &stmt)

	// The rows a delete removed are not known, so Find reads the row of every
	// instance tracked before it.
	if n > 0 && slices.ContainsFunc(stmt.Actions, func(a qb.MergeAction) bool { return a.Delete }) {
		m.table.state.tracker.Swept(model)
	}

	return n, err
}

// maintained keeps what ant keeps on other writes. An update moves the version
// on, so a copy loaded before cannot save over it, and sets UpdatedAt. An insert
// starts the version at 1, sets CreatedAt and UpdatedAt, and marks the row with
// the model's discriminator. A value the statement gives itself is kept, except
// the version, which is ant's, and a column given two values is refused.
func maintained(
	model *meta.Model,
	actions []qb.MergeAction,
	now time.Time,
) ([]qb.MergeAction, error) {
	out := slices.Clone(actions)

	stampValue := func(f *meta.Field) qb.Expr {
		return qb.Param{Value: timeValue(f, now).Interface()}
	}

	for i, a := range out {
		// Guard the action, not ON: a match of another kind must not
		// become an insert through WHEN NOT MATCHED.
		if d := model.Discriminator; a.Matched && d != nil {
			a.If = append(slices.Clone(a.If), qb.Compare{
				Left:  model.Col(d),
				Op:    qb.OpEq,
				Right: qb.Param{Value: model.DiscriminatorValue},
			})
		}

		switch {
		case a.Matched && len(a.Set) > 0:
			if err := managedColumns(model, nil, a.Set); err != nil {
				return nil, err
			}

			if err := assignedTwice(model, "assignments", assignedColumns(a.Set)); err != nil {
				return nil, err
			}

			a.Set = slices.Clone(a.Set)

			if f := model.Updated; f != nil &&
				!slices.Contains(assignedColumns(a.Set), f.Column) {
				a.Set = append(a.Set, qb.Assignment{Column: f.Column, Value: stampValue(f)})
			}

			if model.Version != nil {
				a.Set = append(a.Set, nextVersion(model))
			}
		case !a.Matched && len(a.Columns) > 0:
			if err := assignedTwice(model, "mappings", a.Columns); err != nil {
				return nil, err
			}

			a.Columns, a.Values = slices.Clone(a.Columns), slices.Clone(a.Values)

			for _, field := range maintainedInsert(model, a.Columns, now) {
				a.Columns = append(a.Columns, field.Column)
				a.Values = append(a.Values, field.Value)
			}
		}

		out[i] = a
	}

	return out, nil
}

// maintainedInsert supplies the automatic columns omitted by a bulk insert.
func maintainedInsert(model *meta.Model, columns []string, now time.Time) []qb.Assignment {
	var fields []qb.Assignment

	columns = slices.Clip(columns)

	add := func(f *meta.Field, value qb.Expr) {
		if f != nil && !slices.Contains(columns, f.Column) {
			fields = append(fields, qb.Assignment{Column: f.Column, Value: value})
			columns = append(columns, f.Column)
		}
	}

	add(model.Version, one)

	for _, f := range []*meta.Field{model.Created, model.Updated} {
		if f != nil {
			add(f, qb.Param{Value: timeValue(f, now).Interface()})
		}
	}

	if d := model.Discriminator; d != nil {
		add(d, qb.Param{Value: model.DiscriminatorValue})
	}

	return fields
}

// BulkRows is entities prepared for a bulk loader outside ant, such as COPY.
type BulkRows struct {
	Schema  string
	Table   string
	Columns []string
	Rows    [][]any
}

// PrepareBulk fills what Insert fills in Go, such as timestamps and generated
// keys, and returns the values to load. Keys from the database are left to it, and
// do not come back. Hooks do not run.
func PrepareBulk[T any](h Handle, entities []*T) (*BulkRows, error) {
	s, model, err := handleModel[T](h)
	if err != nil {
		return nil, err
	}

	if len(entities) == 0 {
		return nil, ErrNoRows
	}

	if model.ReadOnly {
		return nil, fmt.Errorf("%w: %s", ErrReadOnly, model.Type.Name())
	}

	u := newUnit(s)

	nodes := make([]*node, len(entities))

	for _, e := range entities {
		if e == nil {
			return nil, ErrNilEntity
		}

		if err := zeroKey(model, unsafe.Pointer(e)); err != nil {
			return nil, err
		}
	}

	for i, e := range entities {
		nodes[i] = &node{model: model, entity: unsafe.Pointer(e)}
		u.stamp(nodes[i])
	}

	var fields []*meta.Field

	for _, f := range model.Writable() {
		if !f.FromDatabase() {
			fields = append(fields, f)

			continue
		}

		zero := 0

		for _, n := range nodes {
			if f.Value(n.entity).IsZero() {
				zero++
			}
		}

		switch zero {
		case len(nodes):
		case 0:
			fields = append(fields, f)
		default:
			return nil, fmt.Errorf("ant: bulk load needs %s set on every row or none", f.Name)
		}
	}

	out := &BulkRows{Schema: model.Table.Schema, Table: model.Table.Name}

	for _, f := range fields {
		out.Columns = append(out.Columns, f.Column)
	}

	for _, n := range nodes {
		row := make([]any, len(fields))

		for i, f := range fields {
			value := f.Value(n.entity).Interface()
			if valuer, ok := value.(driver.Valuer); ok {
				if value, err = valuer.Value(); err != nil {
					return nil, err
				}
			}

			row[i] = value
		}

		out.Rows = append(out.Rows, row)
	}

	return out, nil
}
