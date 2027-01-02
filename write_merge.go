package ant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// Merger builds a MERGE. Start one with Merge.
type Merger[T any] struct {
	table *Table[T]
	model *meta.Model // T's, nil if the merge failed before it was known
	stmt  qb.Merge
	err   error
}

// Merge combines source rows into T's table, deciding per row what to do, which
// Upsert cannot: one statement can update, insert, and delete. Clauses run in the
// order added, and the first that fits a row wins. PostgreSQL has it from version
// 15. Matched clauses see only the rows T's queries see: its global filters, its
// discriminator and its soft delete apply, so a soft-deleted or other kind's row
// that matches is left as it is, and not inserted again either.
//
// A matched clause needs a condition that can exclude rows, in on or in its
// WhenMatchedIf, or Exec returns ErrNoCondition.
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

	m.model = model

	if err := source.core.problems(); err != nil {
		m.err = err

		return m
	}

	if source.core.model() == model {
		m.err = fmt.Errorf("ant: Merge needs a source other than %s", model.Type.Name())

		return m
	}

	m.stmt.Table = model.Table

	m.stmt.Using = qb.Source{
		Sub:   source.core.statement(source.core.selection()),
		Alias: source.core.model().Table.Name,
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

// assignments returns what set assigns, and an error if one of them failed or
// is to a field of another model than T.
func (m *Merger[T]) assignments(set []Assignment) ([]qb.Assignment, error) {
	var err error

	out := make([]qb.Assignment, 0, len(set))

	for _, a := range set {
		err = errors.Join(err, a.err)
		out = append(out, a.node)

		if a.model != nil {
			err = errors.Join(err, m.foreign(columnOf(a.model, a.node.Column), a.model))
		}
	}

	return out, err
}

// foreign returns an error if f, a column the merge writes, is not a field of T.
// Only the column's name goes into the statement, so such a field wrote the
// column of T's table that shares its name (#852).
func (m *Merger[T]) foreign(f *meta.Field, owner *meta.Model) error {
	if m.model == nil || owner == m.model {
		return nil
	}

	return wrongField(f, owner, m.model)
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
	nodes, err := m.assignments(set)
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
// For a model with a DeletedAt field it is a soft delete, as Query.Delete is.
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

		err = errors.Join(err, m.foreign(mapping.dst, mapping.owner))
		action.Columns = append(action.Columns, mapping.dst.Column)

		action.Values = append(
			action.Values,
			caseInto(mapping.dst, mapping.node),
		)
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

	if model.ReadOnly {
		return 0, fmt.Errorf("%w: %s", ErrReadOnly, model.Type.Name())
	}

	for _, a := range stmt.Actions {
		if a.Matched && matchAll(stmt.On) && matchAll(a.If) {
			return 0, fmt.Errorf(
				"%w: Merge would change every row of %s: give Merge or WhenMatchedIf one",
				ErrNoCondition,
				model.Type.Name(),
			)
		}

		if err := validateSet(ctx, model, a.Set); err != nil {
			return 0, err
		}
	}

	now := m.table.state.settings.timestamp()

	stmt.Actions, err = maintained(model, filteredMatches(model, stmt.Actions, now), now)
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

// matchAll reports whether none of conds can leave a row out.
func matchAll(conds []qb.Cond) bool {
	return !slices.ContainsFunc(conds, func(c qb.Cond) bool { return !qb.MatchesAll(c) })
}

// filteredMatches keeps the matched clauses to the rows the model's queries
// see: each gets the model's filters, so a merge through a model that shares
// its table leaves the other kinds' rows alone (#458), and one through a
// soft-deleted model leaves deleted rows alone (#380). A delete of a model
// with a DeletedAt field becomes a soft delete, as Query.Delete is: the merge
// deleted such rows for good.
func filteredMatches(model *meta.Model, actions []qb.MergeAction, now time.Time) []qb.MergeAction {
	out := slices.Clone(actions)

	for i, a := range out {
		if !a.Matched {
			continue
		}

		a.If = slices.Clip(a.If)

		for at, f := range model.Filters {
			a.If = append(a.If, qb.Lazy{Build: f.Build, Key: &model.Filters[at]})
		}

		if soft := model.SoftDelete; soft != nil && a.Delete {
			deleted := meta.DeletedAt{Null: sql.Null[time.Time]{V: now, Valid: true}}
			a.Delete = false
			a.Set = []qb.Assignment{{Column: soft.Column, Value: qb.Param{Value: deleted}}}
		}

		out[i] = a
	}

	return out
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

			if err := keyMapped(model, a.Columns); err != nil {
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

// keyMapped refuses an insert of rows from a query that leaves out a key the
// model makes in Go with GenerateKey: one statement inserts every row, so ant
// cannot call the generator once per row. Left out, the insert failed on the
// key, and SQLite stored a NULL key that no Find reaches (#447).
func keyMapped(model *meta.Model, columns []string) error {
	for _, f := range model.Keys {
		if f.Generator != nil && !slices.Contains(columns, f.Column) {
			return fmt.Errorf(
				"ant: %[1]s.%[2]s is made in Go by GenerateKey, which an insert of rows from a query cannot "+
					"call once per row: map it, as ant.IntoExpr(&%[1]ss.%[2]s, ...), with an expression "+
					"that makes a key in the database",
				model.Type.Name(),
				f.Name,
			)
		}
	}

	return nil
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
// do not come back. Hooks do not run, and the rows are not checked against the
// model's rules: ant.WithoutValidation has nothing to skip here, and Query.Check
// audits the rows once they are stored.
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
			// What Insert binds, with a value that converts itself converted, as a
			// loader outside database/sql may not ask it. A loader takes a time for a
			// datetime, not its text.
			value := f.Bound(f.Value(n.entity).Interface())

			if f.IsDate() {
				value = asDeclared(f, value)
			}

			if row[i], err = valuer.Of(dialect.Arg(s.dialect, value)); err != nil {
				return nil, err
			}
		}

		out.Rows = append(out.Rows, row)
	}

	return out, nil
}
