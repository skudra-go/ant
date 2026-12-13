package ant

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// pivotKeys resolves a many-to-many relation for one owner and its targets.
func pivotKeys[T, R any](
	h Handle,
	owner *T,
	rel *[]R,
	targets []*R,
) (*state, *meta.Pivot, any, []any, error) {
	s, model, err := handleModel[T](h)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	if owner == nil || slices.Contains(targets, nil) {
		return nil, nil, nil, nil, ErrNilEntity
	}

	r, link, err := linkOf[R](rel)

	switch {
	case err != nil:
		return nil, nil, nil, nil, err
	case r.Owner != model:
		return nil, nil, nil, nil, wrongRelation(r, model)
	case r.Pivot == nil:
		return nil, nil, nil, nil, fmt.Errorf("%w: %s", ErrNotManyToMany, r.Name)
	}

	local, ok := savedKey(link.Local, unsafe.Pointer(owner))
	if !ok {
		return nil, nil, nil, nil, ErrNoKey
	}

	foreign := make([]any, 0, len(targets))

	for _, target := range targets {
		key, ok := savedKey(link.Foreign, unsafe.Pointer(target))
		if !ok {
			return nil, nil, nil, nil, ErrNoKey
		}

		foreign = append(foreign, key)
	}

	return s, r.Pivot, local, foreign, nil
}

// pivotJoinModel resolves the registered writable model that owns the pivot
// table when the join table is a model of its own (#296). It returns nil for
// the model-less pivot table ant creates from the relation's two key columns,
// and when the matching table is only a read-only view or another model sharing
// the name (the caller then uses the two-column pivot path).
func pivotJoinModel(s *state, p *meta.Pivot) (*meta.Model, error) {
	list, err := models(s.self)
	if err != nil {
		return nil, err
	}

	for _, m := range list {
		if m.Table.Name != p.Table.Name || m.ReadOnly {
			continue
		}

		if m.Column(p.Local) == nil || m.Column(p.Foreign) == nil {
			continue
		}

		return m, nil
	}

	return nil, nil
}

// savedKey returns a key, or false for an entity not saved yet.
func savedKey(f *meta.Field, entity unsafe.Pointer) (any, bool) {
	if f.Generated && f.Value(entity).IsZero() {
		return nil, false
	}

	return f.Key(entity)
}

// Link adds rows to a many-to-many relation's join table, skipping pairs that are
// already there. It does not change owner's relation field.
func Link[T, R any](ctx context.Context, h Handle, owner *T, rel *[]R, targets ...*R) error {
	s, pivot, local, foreign, err := pivotKeys(h, owner, rel, targets)
	if err != nil || len(foreign) == 0 {
		return err
	}

	jm, err := pivotJoinModel(s, pivot)
	if err != nil {
		return err
	}

	stmt, err := pivotInsert(s.dialect, pivot, jm, s.settings.timestamp(), local, foreign)
	if err != nil {
		return err
	}

	_, err = s.run(ctx, stmt)

	return err
}

// Unlink removes rows from a many-to-many relation's join table. The targets
// themselves stay.
func Unlink[T, R any](ctx context.Context, h Handle, owner *T, rel *[]R, targets ...*R) error {
	s, pivot, local, foreign, err := pivotKeys(h, owner, rel, targets)
	if err != nil || len(foreign) == 0 {
		return err
	}

	_, err = s.run(ctx, pivotDelete(pivot, local, foreign))

	return err
}

// SyncLinks makes targets the only links of owner in a many-to-many relation.
func SyncLinks[T, R any](ctx context.Context, h Handle, owner *T, rel *[]R, targets ...*R) error {
	s, pivot, local, foreign, err := pivotKeys(h, owner, rel, targets)
	if err != nil {
		return err
	}

	return s.transact(ctx, true, func(to exec.Executor) error {
		clear := pivotDelete(pivot, local, nil)
		clear.Where = clear.Where[:1]

		if len(foreign) > 0 {
			clear.Where = append(
				clear.Where,
				qb.Not{Child: pivotDelete(pivot, local, foreign).Where[1]},
			)
		}

		if _, err := s.runOn(ctx, to, clear); err != nil {
			return err
		}

		if len(foreign) == 0 {
			return nil
		}

		jm, err := pivotJoinModel(s, pivot)
		if err != nil {
			return err
		}

		stmt, err := pivotInsert(s.dialect, pivot, jm, s.settings.timestamp(), local, foreign)
		if err != nil {
			return err
		}

		_, err = s.runOn(ctx, to, stmt)

		return err
	})
}

// Toggle links the targets that are not linked to owner, and unlinks those that
// are.
func Toggle[T, R any](ctx context.Context, h Handle, owner *T, rel *[]R, targets ...*R) error {
	s, pivot, local, foreign, err := pivotKeys(h, owner, rel, targets)
	if err != nil || len(foreign) == 0 {
		return err
	}

	_, link, err := linkOf[R](rel)
	if err != nil {
		return err
	}

	key := link.Foreign

	return s.transact(ctx, true, func(to exec.Executor) error {
		removed, err := removeLinked(ctx, s, to, pivot, key, local, foreign)
		if err != nil {
			return err
		}

		gone := make(map[any]struct{}, len(removed))

		for _, k := range removed {
			if k != nil {
				gone[k] = struct{}{}
			}
		}

		added := slices.DeleteFunc(foreign, func(key any) bool {
			_, was := gone[key]

			return was
		})

		if len(added) == 0 {
			return nil
		}

		jm, err := pivotJoinModel(s, pivot)
		if err != nil {
			return err
		}

		stmt, err := pivotInsert(s.dialect, pivot, jm, s.settings.timestamp(), local, added)
		if err != nil {
			return err
		}

		_, err = s.runOn(ctx, to, stmt)

		return err
	})
}

// removeLinked deletes the join rows of local to foreign that exist, and returns
// the foreign keys they held, read as key reads them. A row is removed in the
// same statement that finds it, so two callers cannot both see it. With no
// DELETE ... RETURNING, as on MySQL, the rows are read with a lock first, which
// a second caller waits on, and then deleted.
func removeLinked(
	ctx context.Context,
	s *state,
	to exec.Executor,
	pivot *meta.Pivot,
	key *meta.Field,
	local any,
	foreign []any,
) ([]any, error) {
	removal := pivotDelete(pivot, local, foreign)
	column := []qb.Selected{{Value: qb.Column{Name: pivot.Foreign}}}

	if dialect.Supports(s.dialect, dialect.ReturningDelete) {
		removal.Returning = column

		rows, err := s.queryOn(ctx, to, removal)
		if err != nil {
			return nil, err
		}

		return collectKey(rows, key)
	}

	read := &qb.Select{
		Columns: column,
		From:    qb.Source{Table: pivot.Table},
		Where:   removal.Where,
	}

	if !dialect.SyntaxOf(s.dialect).Lacks(dialect.RowLocks) {
		read.Lock = &qb.Lock{Mode: "UPDATE"}
	}

	rows, err := s.queryOn(ctx, to, read)
	if err != nil {
		return nil, err
	}

	found, err := collectKey(rows, key)
	if err != nil || len(found) == 0 {
		return found, err
	}

	if _, err := s.runOn(ctx, to, pivotDelete(pivot, local, found)); err != nil {
		return nil, err
	}

	return found, nil
}

// collectKey reads one column of keys, as collectKeys does.
func collectKey(rows *sql.Rows, key *meta.Field) ([]any, error) {
	rowsOf, err := collectKeys(rows, key)

	out := make([]any, len(rowsOf))

	for i, row := range rowsOf {
		out[i] = row[0]
	}

	return out, err
}

// pivotInsert adds join rows, skipping those already there: with ON CONFLICT DO
// NOTHING, or, on a database with no such clause, a MERGE that inserts only
// the pairs it does not find. A key given twice is added once.
//
// When the join table is a model of its own (#296), jm is that model and each
// row is built from a fresh entity through the same field rules as Insert, so
// the join model's timestamps, generated key and defaults are filled instead
// of writing only the two key columns. jm is nil for the model-less pivot
// table ant builds from the relation's two key columns.
func pivotInsert(
	d dialect.Dialect,
	p *meta.Pivot,
	jm *meta.Model,
	now time.Time,
	local any,
	foreign []any,
) (qb.Statement, error) {
	keys := pivotUniqueKeys(foreign)

	if len(keys) == 0 {
		return &qb.Insert{Table: p.Table, Columns: []string{p.Local, p.Foreign}}, nil
	}

	if jm == nil {
		rows := make([][]qb.Expr, 0, len(keys))

		for _, key := range keys {
			rows = append(rows, []qb.Expr{qb.Param{Value: local}, qb.Param{Value: key}})
		}

		columns := []string{p.Local, p.Foreign}

		if dialect.Supports(d, dialect.OnConflict) {
			return &qb.Insert{
				Table:    p.Table,
				Columns:  columns,
				Rows:     rows,
				Conflict: &qb.Conflict{},
			}, nil
		}

		return pivotMergeStatement(p, columns, rows), nil
	}

	columns := insertColumns(jm, false)

	// A database-assigned zero key is left out of the column list, as in
	// createMany, so the database generates it. Probe one entity after the
	// same stamping the rows get.
	probe := reflect.New(jm.Type)
	probePtr := unsafe.Pointer(probe.Pointer())

	if err := fillPivotPair(jm, p, probePtr, local, keys[0]); err != nil {
		return nil, err
	}

	stampPivotEntity(jm, probePtr, now)

	// Refuse a zero key that nothing generates, as Insert does (decision 150),
	// instead of inserting an empty key that later pairs collide on.
	if err := zeroKey(jm, probePtr); err != nil {
		return nil, err
	}

	if key := jm.Key(); key != nil && key.Generated && key.Value(probePtr).IsZero() {
		columns = insertColumns(jm, true)
	}

	// Default-tagged fields of a fresh pivot entity stay zero and are never
	// assigned; omit them so the column defaults apply on every dialect instead
	// of emitting DEFAULT (rejected by SQLite's VALUES renderer and illegal in
	// a SQL Server MERGE USING table-value constructor).
	columns = pivotDropDefaultColumns(columns)

	columnNames := make([]string, len(columns))

	for i, f := range columns {
		columnNames[i] = f.Column
	}

	block := newRowBlock(len(keys), len(columns))
	rows := make([][]qb.Expr, len(keys))

	for i, key := range keys {
		entity := reflect.New(jm.Type)
		ptr := unsafe.Pointer(entity.Pointer())

		if err := fillPivotPair(jm, p, ptr, local, key); err != nil {
			return nil, err
		}

		stampPivotEntity(jm, ptr, now)

		rows[i] = block.row(i, columns, ptr)
	}

	if dialect.Supports(d, dialect.OnConflict) {
		return &qb.Insert{
			Table:    p.Table,
			Columns:  columnNames,
			Rows:     rows,
			Conflict: &qb.Conflict{},
		}, nil
	}

	return pivotMergeStatement(p, columnNames, rows), nil
}

// pivotDropDefaultColumns returns the columns without default-tagged fields.
// It allocates a new slice instead of deleting from the shared model metadata.
func pivotDropDefaultColumns(columns []*meta.Field) []*meta.Field {
	kept := make([]*meta.Field, 0, len(columns))

	for _, f := range columns {
		if !f.Default {
			kept = append(kept, f)
		}
	}

	return kept
}

// pivotUniqueKeys drops repeated target keys while keeping their order.
func pivotUniqueKeys(foreign []any) []any {
	seen := make(map[any]struct{}, len(foreign))
	keys := make([]any, 0, len(foreign))

	for _, key := range foreign {
		if _, twice := seen[key]; twice {
			continue
		}

		seen[key] = struct{}{}
		keys = append(keys, key)
	}

	return keys
}

// pivotMergeStatement renders the SQL Server path: a MERGE whose ON matches the
// pair and whose only action inserts the full row when the pair is absent.
func pivotMergeStatement(p *meta.Pivot, columns []string, rows [][]qb.Expr) *qb.Merge {
	const source = "ant_pairs"

	pairColumns := []string{p.Local, p.Foreign}
	on := make([]qb.Cond, len(pairColumns))
	sourceColumns := make([]qb.Expr, len(columns))

	for i, c := range pairColumns {
		on[i] = qb.Compare{
			Left:  qb.Column{Table: p.Table, Name: c},
			Op:    qb.OpEq,
			Right: qb.Column{Alias: source, Name: c},
		}
	}

	for i, c := range columns {
		sourceColumns[i] = qb.Column{Alias: source, Name: c}
	}

	return &qb.Merge{
		Table: p.Table,
		Using: qb.Source{Values: &qb.Values{Columns: columns, Rows: rows}, Alias: source},
		On:    on,
		Actions: []qb.MergeAction{{
			Columns: columns,
			Values:  sourceColumns,
		}},
	}
}

// fillPivotPair writes the owner and target keys into the join model's pair
// columns. The pivot names the columns; the model fields carry the Go types.
func fillPivotPair(m *meta.Model, p *meta.Pivot, entity unsafe.Pointer, local, foreign any) error {
	if f := m.Column(p.Local); f != nil {
		if err := setPivotField(f, entity, local); err != nil {
			return fmt.Errorf("pivot %s column %s: %w", p.Table.Name, p.Local, err)
		}
	}

	if f := m.Column(p.Foreign); f != nil {
		if err := setPivotField(f, entity, foreign); err != nil {
			return fmt.Errorf("pivot %s column %s: %w", p.Table.Name, p.Foreign, err)
		}
	}

	return nil
}

func setPivotField(f *meta.Field, entity unsafe.Pointer, value any) error {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() {
		return fmt.Errorf("cannot assign nil to %s", f.Column)
	}

	target := f.Value(entity)

	if rv.Type().AssignableTo(f.Type) {
		target.Set(rv)

		return nil
	}

	if rv.Type().ConvertibleTo(f.Type) {
		target.Set(rv.Convert(f.Type))

		return nil
	}

	// A nullable pair column is often a pointer field (*int64, *string).
	// Allocate the pointer and set the converted key on its element.
	if f.Type.Kind() == reflect.Pointer {
		elem := f.Type.Elem()

		ev := rv
		if !ev.Type().AssignableTo(elem) {
			if !ev.Type().ConvertibleTo(elem) {
				return fmt.Errorf(
					"column %s is %s but the relation key is %T",
					f.Column,
					f.Type,
					value,
				)
			}

			ev = ev.Convert(elem)
		}

		ptr := reflect.New(elem)
		ptr.Elem().Set(ev)
		target.Set(ptr)

		return nil
	}

	return fmt.Errorf("column %s is %s but the relation key is %T", f.Column, f.Type, value)
}

// stampPivotEntity fills the system-managed values a normal Insert stamps for
// a join-model row written through the pivot path. Link stays a direct write
// and does not run the join model's hooks, as for a model-less pivot table.
func stampPivotEntity(m *meta.Model, entity unsafe.Pointer, now time.Time) {
	if v := m.Version; v != nil && v.Value(entity).IsZero() {
		v.Value(entity).SetInt(1)
	}

	for _, f := range []*meta.Field{m.Created, m.Updated} {
		if f != nil && f.Value(entity).IsZero() {
			setTime(f, entity, now)
		}
	}

	if d := m.Discriminator; d != nil && d.Value(entity).IsZero() {
		d.Value(entity).Set(reflect.ValueOf(m.DiscriminatorValue))
	}

	for _, f := range m.Keys {
		if f.Generator != nil && f.Value(entity).IsZero() {
			f.Generator(entity)
		}
	}
}

func pivotDelete(p *meta.Pivot, local any, foreign []any) *qb.Delete {
	values := make([]qb.Expr, len(foreign))

	for i, key := range foreign {
		values[i] = qb.Param{Value: key}
	}

	return &qb.Delete{
		Table: p.Table,
		Where: []qb.Cond{
			qb.Compare{Left: qb.Column{Name: p.Local}, Op: qb.OpEq, Right: qb.Param{Value: local}},
			qb.In{Left: qb.Column{Name: p.Foreign}, Values: values},
		},
	}
}
