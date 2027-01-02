package ant

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

type pivotModels map[qb.TableRef][]*meta.Model

type pivotModelsKey struct{}

func filteredPivotModels(models []*meta.Model) (pivotModels, error) {
	var pivots pivotModels

	for _, model := range models {
		if len(model.Filters) == 0 {
			continue
		}

		if pivots == nil {
			pivots = make(pivotModels)
		}

		pivots[*model.Table] = nil
	}

	for _, model := range models {
		table := *model.Table
		if candidates, ok := pivots[table]; ok {
			pivots[table] = append(candidates, model)
		}
	}

	for _, owner := range models {
		for _, relation := range owner.Relations {
			if relation.Pivot == nil {
				continue
			}

			if _, err := pivots.model(relation.Pivot); err != nil {
				return nil, fmt.Errorf("%s.%s: %w", owner.Type.Name(), relation.Name, err)
			}
		}
	}

	return pivots, nil
}

func (models pivotModels) model(p *meta.Pivot) (*meta.Model, error) {
	if p.Middle != nil {
		return p.Middle, nil
	}

	var filtered *meta.Model

	matches := 0

	for _, model := range models[*p.Table] {
		if model.Column(p.Local) == nil || model.Column(p.Foreign) == nil {
			continue
		}

		if len(model.Filters) != 0 {
			filtered = model
		}

		matches++
	}

	if filtered != nil && matches > 1 {
		return nil, fmt.Errorf(
			"%w: several models for filtered join table %s",
			ErrBadSchema,
			p.Table.Name,
		)
	}

	return filtered, nil
}

// pivotTimes is what the columns of a join table that hold the keys of the owner and
// the target are declared as.
type pivotTimes struct{ local, foreign valuer.TimeType }

// pivotTimes returns what the columns of p are declared as: by the model of the
// join table, if the context has one, or else as the keys they refer to, whose types
// ant creates them with. Where models of one table differ, neither says.
func (s *state) pivotTimes(p *meta.Pivot) pivotTimes {
	if p.Middle != nil {
		times, _ := pivotTimesIn(p.Middle, p)

		return times
	}

	times := pivotTimes{local: p.LocalTime, foreign: p.ForeignTime}

	if s == nil {
		return times
	}

	found := false

	for _, model := range s.models {
		if model.Table.Name != p.Table.Name {
			continue
		}

		declared, ok := pivotTimesIn(model, p)

		switch {
		case !ok:
		case found && declared != times:
			return pivotTimes{}
		default:
			times, found = declared, true
		}
	}

	return times
}

// pivotTimesIn returns what model declares the columns of p as, and whether it has
// them.
func pivotTimesIn(model *meta.Model, p *meta.Pivot) (pivotTimes, bool) {
	local, foreign := model.Column(p.Local), model.Column(p.Foreign)
	if local == nil || foreign == nil {
		return pivotTimes{}, false
	}

	return pivotTimes{local: local.TimeType(), foreign: foreign.TimeType()}, true
}

func pivotSource(p *meta.Pivot, alias string, filters []qb.Cond) qb.Source {
	if len(filters) == 0 {
		return qb.Source{Table: p.Table, Alias: alias}
	}

	columns := []qb.Selected{{Value: qb.Column{Table: p.Table, Name: p.Local}}}

	if p.Foreign != p.Local {
		columns = append(columns, qb.Selected{Value: qb.Column{Table: p.Table, Name: p.Foreign}})
	}

	return qb.Source{
		Alias: alias,
		Sub: &qb.Select{
			Columns: columns,
			From:    qb.Source{Table: p.Table},
			Where:   filters,
		},
	}
}

func relatedPivotSource(p *meta.Pivot, alias string) qb.Source {
	if p.Middle != nil {
		return pivotSource(p, alias, modelFilters(source{model: p.Middle}, nil))
	}

	joined := pivotSource(p, alias, []qb.Cond{qb.Lazy{
		Build: func(ctx context.Context) (qb.Cond, error) {
			models, _ := ctx.Value(pivotModelsKey{}).(pivotModels)

			model, err := models.model(p)
			if err != nil || model == nil {
				return nil, err
			}

			return qb.And{Children: modelFilters(source{model: model}, nil)}, nil
		},
	}})

	// Most join tables have no model, and are then joined as they are.
	joined.Table = p.Table

	return joined
}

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
	// The join table is a model of its own, whose rows are no links: Unlink would
	// delete a user to take a post from a country.
	case r.Pivot.ReadOnly:
		return nil, nil, nil, nil, fmt.Errorf(
			"%w: %s goes through %s, so change that model or the target instead",
			ErrReadOnly,
			r.Name,
			r.Pivot.Middle.Type.Name(),
		)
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
//
// Where the join table is a model with a DeletedAt field, a pair that was deleted
// is restored. A pair that another of that model's filters hides, so that no read
// counts it as a link, gives ErrConcurrency, and nothing is linked.
func Link[T, R any](ctx context.Context, h Handle, owner *T, rel *[]R, targets ...*R) error {
	s, pivot, local, foreign, err := pivotKeys(h, owner, rel, targets)
	if err != nil || len(foreign) == 0 {
		return err
	}

	model, err := s.filteredPivot(pivot)
	if err != nil {
		return err
	}

	per, err := s.pairsPerInsert(pivot)
	if err != nil {
		return err
	}

	several := model != nil || len(pivotUniqueKeys(foreign)) > per

	return s.transact(ctx, several, func(to exec.Executor) error {
		return s.linkPairs(ctx, to, pivot, local, foreign)
	})
}

// Unlink removes rows from a many-to-many relation's join table. The targets
// themselves stay, and so does a join row that its model's filters hide, such as
// one already soft-deleted.
func Unlink[T, R any](ctx context.Context, h Handle, owner *T, rel *[]R, targets ...*R) error {
	s, pivot, local, foreign, err := pivotKeys(h, owner, rel, targets)
	if err != nil || len(foreign) == 0 {
		return err
	}

	model, err := s.filteredPivot(pivot)
	if err != nil {
		return err
	}

	times := s.pivotTimes(pivot)
	keys := pivotUniqueKeys(foreign)

	stmt := pivotDelete(pivot, times, model, local, keys)

	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return err
	}

	over := len(args) - dialect.SyntaxOf(s.dialect).ParameterLimit()
	if over <= 0 || len(keys) == 1 || len(args) < len(keys) {
		return s.transact(ctx, false, func(to exec.Executor) error {
			_, err := s.execOn(ctx, to, stmt, text, args)

			return err
		})
	}

	size := max(1, len(keys)-over)

	return s.transact(ctx, true, func(to exec.Executor) error {
		for batch := range slices.Chunk(keys, size) {
			_, err := runShared(ctx, s, to, batch, 1, func(part []any) qb.Statement {
				return pivotDelete(pivot, times, model, local, part)
			})
			if err != nil {
				return err
			}
		}

		return nil
	})
}

// SyncLinks makes targets the only links of owner in a many-to-many relation. It
// adds pairs as Link does, and removes them as Unlink does.
func SyncLinks[T, R any](ctx context.Context, h Handle, owner *T, rel *[]R, targets ...*R) error {
	s, pivot, local, foreign, err := pivotKeys(h, owner, rel, targets)
	if err != nil {
		return err
	}

	model, err := s.filteredPivot(pivot)
	if err != nil {
		return err
	}

	_, link, err := linkOf[R](rel)
	if err != nil {
		return err
	}

	times := s.pivotTimes(pivot)
	foreign = pivotUniqueKeys(foreign)

	return s.transact(ctx, true, func(to exec.Executor) error {
		clear := pivotDelete(pivot, times, model, local, foreign)

		if len(foreign) == 0 {
			clear.Where = slices.Delete(clear.Where, 1, 2)
			_, err := s.runOn(ctx, to, clear)

			return err
		}

		clear.Where[1] = qb.Not{Child: clear.Where[1]}

		text, args, err := s.render(ctx, clear)
		if err != nil {
			return err
		}

		if len(args) > dialect.SyntaxOf(s.dialect).ParameterLimit() &&
			len(foreign) > 1 &&
			len(args) >= len(foreign) {
			err = s.unlinkOthers(ctx, to, pivot, model, link.Foreign, local, foreign)
		} else {
			_, err = s.execOn(ctx, to, clear, text, args)
		}

		if err != nil {
			return err
		}

		return s.linkPairs(ctx, to, pivot, local, foreign)
	})
}

// Toggle links the targets that are not linked to owner, and unlinks those that
// are, as Link and Unlink do.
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

		added, err = s.otherKeys(ctx, to, link, pivot.Sensitive, added, removed)
		if err != nil || len(added) == 0 {
			return err
		}

		return s.linkPairs(ctx, to, pivot, local, added)
	})
}

// otherKeys returns the keys that are not one of removed to the database, which
// may match text without regard to case or accents, as Go doesn't (#810). It asks
// the linked table, whose key column has the collation of the join table's.
func (s *state) otherKeys(
	ctx context.Context,
	to exec.Executor,
	link meta.Link,
	secret bool,
	keys []any,
	removed []any,
) ([]any, error) {
	if len(removed) == 0 || !slices.ContainsFunc(keys, isText) {
		return keys, nil
	}

	column := qb.Column{Name: link.Foreign.Column}

	// same returns the stored spelling of the keys that are among those of of.
	same := func(keys, of []any) ([]any, error) {
		var found []any

		for part := range slices.Chunk(of, sameKeysBatch) {
			err := s.queryPivot(
				ctx,
				to,
				keys,
				func(batch []any) qb.Statement {
					return &qb.Select{
						Columns: []qb.Selected{{Value: column}},
						From:    qb.Source{Table: link.Target.Table},
						Where: []qb.Cond{
							qb.In{
								Left:   column,
								Values: boundKeys(link.Foreign.TimeType(), batch, secret),
							},
							qb.In{
								Left:   column,
								Values: boundKeys(link.Foreign.TimeType(), part, secret),
							},
						},
					}
				},
				func(rows exec.Rows) error {
					matched, err := collectKey(rows, link.Foreign)
					found = append(found, matched...)

					return err
				},
			)
			if err != nil {
				return nil, err
			}
		}

		return found, nil
	}

	matched, err := same(keys, removed)
	if err != nil || len(matched) == 0 {
		return keys, err
	}

	// The rows say which stored keys match, not which of keys they match.
	var other []any

	for _, key := range keys {
		found, err := same([]any{key}, matched)
		if err != nil {
			return nil, err
		}

		if len(found) == 0 {
			other = append(other, key)
		}
	}

	return other, nil
}

// sameKeysBatch is how many removed keys one statement of otherKeys names.
const sameKeysBatch = 500

func isText(key any) bool { return reflect.ValueOf(key).Kind() == reflect.String }

// filteredPivot returns the model of a join table whose filters say which of its
// rows are links, or nil if every row is one.
func (s *state) filteredPivot(p *meta.Pivot) (*meta.Model, error) {
	model, err := s.pivots.model(p)
	if err != nil || model == nil || len(model.Filters) == 0 {
		return nil, err
	}

	return model, nil
}

// queryPivot runs the query build makes of keys, splitting keys when the rendered
// statement has more parameters than the database takes, and passes each batch's
// rows to consume. Each key in keys binds one parameter (#787).
func (s *state) queryPivot(
	ctx context.Context,
	to exec.Executor,
	keys []any,
	build func(batch []any) qb.Statement,
	consume func(rows exec.Rows) error,
) error {
	if len(keys) == 0 {
		return nil
	}

	stmt := build(keys)

	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return err
	}

	over := len(args) - dialect.SyntaxOf(s.dialect).ParameterLimit()
	if over <= 0 || len(keys) == 1 || len(args) < len(keys) {
		rows, err := s.rowsOn(ctx, to, stmt, text, args)
		if err != nil {
			return err
		}

		return consume(rows)
	}

	size := max(1, len(keys)-over)

	for part := range slices.Chunk(keys, size) {
		if err := s.queryPivot(ctx, to, part, build, consume); err != nil {
			return err
		}
	}

	return nil
}

// pairsPerInsert is how many join rows one insert takes on the database: each
// row binds a value for each column it writes (#731).
func (s *state) pairsPerInsert(p *meta.Pivot) (int, error) {
	jm, err := pivotJoinModel(s, p)
	if err != nil {
		return 0, err
	}

	width := 2

	if jm != nil {
		width = max(len(jm.Writable()), 1)
	}

	return max(dialect.SyntaxOf(s.dialect).ParameterLimit()*9/10/width, 1), nil
}

// unlinkOthers removes the join rows of local to any key that is not in
// foreign, for SyncLinks when a single NOT IN statement would pass the
// parameter limit: it reads the linked keys, asks the database which of them
// match foreign so the column's own collation decides, and deletes the others
// in batches (#787).
func (s *state) unlinkOthers(
	ctx context.Context,
	to exec.Executor,
	p *meta.Pivot,
	model *meta.Model,
	key *meta.Field,
	local any,
	foreign []any,
) error {
	times := s.pivotTimes(p)
	where := pivotDelete(p, times, model, local, nil).Where

	read := &qb.Select{
		Columns: []qb.Selected{{Value: qb.Column{Name: p.Foreign}}},
		From:    qb.Source{Table: p.Table},
		Where:   slices.Delete(where, 1, 2),
	}

	rows, err := s.queryOn(ctx, to, read)
	if err != nil {
		return err
	}

	linked, err := collectKey(rows, key)
	if err != nil || len(linked) == 0 {
		return err
	}

	keep := make(map[any]struct{}, len(linked))

	err = s.queryPivot(
		ctx,
		to,
		foreign,
		func(batch []any) qb.Statement {
			return &qb.Select{
				Columns: []qb.Selected{{Value: qb.Column{Name: p.Foreign}}},
				From:    qb.Source{Table: p.Table},
				Where:   pivotDelete(p, times, model, local, batch).Where,
			}
		},
		func(rows exec.Rows) error {
			matched, err := collectKey(rows, key)
			if err != nil {
				return err
			}

			for _, k := range matched {
				keep[k] = struct{}{}
			}

			return nil
		},
	)
	if err != nil {
		return err
	}

	stale := slices.DeleteFunc(linked, func(k any) bool {
		_, kept := keep[k]

		return kept
	})

	if len(stale) == 0 {
		return nil
	}

	_, err = runShared(ctx, s, to, pivotUniqueKeys(stale), 1, func(batch []any) qb.Statement {
		return pivotDelete(p, times, model, local, batch)
	})

	return err
}

// linkPairs adds the join rows of local to foreign, skipping pairs that are
// already there. Where a model filters the join table, it runs more than one
// statement: see showPairs.
func (s *state) linkPairs(
	ctx context.Context,
	to exec.Executor,
	p *meta.Pivot,
	local any,
	foreign []any,
) error {
	jm, err := pivotJoinModel(s, p)
	if err != nil {
		return err
	}

	per, err := s.pairsPerInsert(p)
	if err != nil {
		return err
	}

	keys := pivotUniqueKeys(foreign)
	now := s.settings.timestamp()

	for batch := range slices.Chunk(keys, per) {
		stmt, err := pivotInsert(s.dialect, p, s.pivotTimes(p), jm, now, local, batch)
		if err != nil {
			return err
		}

		if _, err := s.runOn(ctx, to, stmt); err != nil {
			return err
		}
	}

	model, err := s.filteredPivot(p)
	if err != nil || model == nil {
		return err
	}

	return s.showPairs(ctx, to, p, model, local, keys)
}

// What a join row is to the filters of its model.
const (
	pairHidden  = iota // a filter leaves it out
	pairDeleted        // only the soft delete leaves it out
	pairShown
)

// showPairs makes sure that the filters of the join model show each pair, which
// was just inserted or was there before: a row they hide is no link to any read
// (decision 272), yet it stops the insert from adding one. It restores a pair
// whose rows were all soft-deleted, and refuses one that stays hidden.
func (s *state) showPairs(
	ctx context.Context,
	to exec.Executor,
	p *meta.Pivot,
	model *meta.Model,
	local any,
	foreign []any,
) error {
	times := s.pivotTimes(p)
	target := model.Column(p.Foreign)
	fields := append(slices.Clone(model.Keys), target)

	columns := make([]qb.Selected, 0, len(fields)+1)

	for _, f := range fields {
		columns = append(columns, qb.Selected{Value: model.ColumnOf(f)})
	}

	// A bound number in a CASE is text to PostgreSQL.
	number := func(n int) qb.Expr { return qb.Fragment{SQL: strconv.Itoa(n)} }

	whens := []qb.When{{
		If:   qb.And{Children: modelFilters(source{model: model}, nil)},
		Then: number(pairShown),
	}}

	var order []qb.Order

	if soft := model.SoftDelete; soft != nil && !model.ReadOnly && len(model.Keys) > 0 {
		whens = append(whens, qb.When{
			If: qb.And{
				Children: append(
					[]qb.Cond{qb.IsNull{Left: model.ColumnOf(soft), Negate: true}},
					writeFilters(model)...,
				),
			},
			Then: number(pairDeleted),
		})

		// With a unique index that leaves deleted rows out, a pair may have been
		// deleted more than once, and only the last one can come back.
		order = []qb.Order{{Value: model.ColumnOf(soft), Desc: true}}
	}

	columns = append(columns, qb.Selected{
		Value: qb.Case{Whens: whens, Else: number(pairHidden)},
	})

	var lock *qb.Lock

	// The lock also reads the rows as they are now, where a transaction would
	// otherwise see them as they were when it began.
	if !dialect.SyntaxOf(s.dialect).Lacks(dialect.RowLocks) {
		lock = &qb.Lock{Mode: "UPDATE"}
	}

	return s.queryPivot(
		ctx,
		to,
		foreign,
		func(batch []any) qb.Statement {
			return &qb.Select{
				Columns: columns,
				From:    qb.Source{Table: p.Table},
				Where:   pivotPairs(p, times, local, batch),
				Order:   order,
				Lock:    lock,
			}
		},
		func(rows exec.Rows) error {
			pairs, err := readPairs(rows, model, fields, target)
			if err != nil {
				return err
			}

			var deleted []unsafe.Pointer

			for _, pair := range pairs {
				switch pair.state {
				case pairHidden:
					secret := p.Sensitive || model.Column(p.Local).Sensitive || target.Sensitive

					return fmt.Errorf(
						"%w: a filter of %s, the model of the join table, hides the row that links %v to %v, "+
							"so nothing was linked; insert or update that row as a %[2]s with the values "+
							"its filters ask for",
						ErrConcurrency,
						model.Type.Name(),
						printed(local, secret),
						printed(pair.target, secret),
					)
				case pairDeleted:
					deleted = append(deleted, pair.row)
				}
			}

			return s.restorePairs(ctx, to, p, model, deleted)
		},
	)
}

// joinPair is one pair of a join table, and the row that says most for it.
type joinPair struct {
	target any
	row    unsafe.Pointer
	state  int
}

// readPairs reads the rows showPairs selects into one joinPair for each target,
// in the order they come in, and closes them.
func readPairs(
	rows exec.Rows,
	model *meta.Model,
	fields []*meta.Field,
	target *meta.Field,
) (out []*joinPair, err error) {
	defer func() { err = joinCleanup(err, rows.Close()) }()

	pairs := map[any]*joinPair{}
	dest := make([]any, len(fields)+1)

	for rows.Next() {
		var state int

		row := reflect.New(model.Type).UnsafePointer()

		for i, f := range fields {
			dest[i] = f.Dest(row)
		}

		dest[len(fields)] = &state

		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}

		key, _ := target.Key(row)

		pair := pairs[key]
		if pair == nil {
			pair = &joinPair{target: key, row: row, state: state}
			pairs[key] = pair
			out = append(out, pair)
		}

		if state > pair.state {
			pair.row, pair.state = row, state
		}
	}

	return out, rows.Err()
}

// restorePairs undoes the soft delete of join rows, as Query.Restore does.
func (s *state) restorePairs(
	ctx context.Context,
	to exec.Executor,
	p *meta.Pivot,
	model *meta.Model,
	rows []unsafe.Pointer,
) error {
	soft := model.SoftDelete

	for _, row := range rows {
		where := make([]qb.Cond, 0, len(model.Keys)+1)

		for _, k := range model.Keys {
			where = append(where, qb.Compare{
				Left: model.ColumnOf(k),
				Op:   qb.OpEq,
				Right: hidden(
					asDeclared(k, k.Bound(k.Value(row).Interface())),
					k.Sensitive || p.Hides(k.Column),
				),
			})
		}

		_, err := s.runOn(ctx, to, &qb.Update{
			Table: model.Table,
			Where: append(where, qb.IsNull{Left: model.ColumnOf(soft), Negate: true}),
			Set: stamps(
				model,
				[]qb.Assignment{{Column: soft.Column, Value: qb.Param{Value: nil}}},
				s.settings.timestamp(),
			),
		})
		if err != nil {
			return err
		}
	}

	return nil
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
	model, err := s.filteredPivot(pivot)
	if err != nil {
		return nil, err
	}

	times := s.pivotTimes(pivot)
	keys := pivotUniqueKeys(foreign)
	column := []qb.Selected{{Value: qb.Column{Name: pivot.Foreign}}}

	var removed []any

	if dialect.Supports(s.dialect, dialect.ReturningDelete) {
		err = s.queryPivot(
			ctx,
			to,
			keys,
			func(batch []any) qb.Statement {
				removal := pivotDelete(pivot, times, model, local, batch)
				removal.Returning = column

				return removal
			},
			func(rows exec.Rows) error {
				found, err := collectKey(rows, key)
				if err != nil {
					return err
				}

				removed = append(removed, found...)

				return nil
			},
		)

		return removed, err
	}

	var lock *qb.Lock

	if !dialect.SyntaxOf(s.dialect).Lacks(dialect.RowLocks) {
		lock = &qb.Lock{Mode: "UPDATE"}
	}

	err = s.queryPivot(
		ctx,
		to,
		keys,
		func(batch []any) qb.Statement {
			return &qb.Select{
				Columns: column,
				From:    qb.Source{Table: pivot.Table},
				Where:   pivotDelete(pivot, times, model, local, batch).Where,
				Lock:    lock,
			}
		},
		func(rows exec.Rows) error {
			found, err := collectKey(rows, key)
			if err != nil || len(found) == 0 {
				return err
			}

			if _, err := runShared(ctx, s, to, found, 1, func(part []any) qb.Statement {
				return pivotDelete(pivot, times, model, local, part)
			}); err != nil {
				return err
			}

			removed = append(removed, found...)

			return nil
		},
	)

	return removed, err
}

// collectKey reads one column of keys, as collectKeys does.
func collectKey(rows exec.Rows, key *meta.Field) ([]any, error) {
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
	times pivotTimes,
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
			rows = append(
				rows,
				[]qb.Expr{pivotKey(p, times.local, local), pivotKey(p, times.foreign, key)},
			)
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

		for j, f := range columns {
			if p.Hides(f.Column) {
				hideBare(rows[i][j : j+1])
			}
		}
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
		if err := setKey(f, entity, local, p.Sensitive); err != nil {
			return fmt.Errorf("pivot %s column %s: %w", p.Table.Name, p.Local, err)
		}
	}

	if f := m.Column(p.Foreign); f != nil {
		if err := setKey(f, entity, foreign, p.Sensitive); err != nil {
			return fmt.Errorf("pivot %s column %s: %w", p.Table.Name, p.Foreign, err)
		}
	}

	return nil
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

// pivotDelete removes the join rows of local to foreign, except those that the
// filters of the join model, if it has any, hide: they are not links.
func pivotDelete(
	p *meta.Pivot,
	times pivotTimes,
	model *meta.Model,
	local any,
	foreign []any,
) *qb.Delete {
	stmt := &qb.Delete{
		Table: p.Table,
		Where: append(
			pivotPairs(p, times, local, foreign),
			modelFilters(source{model: model}, nil)...),
	}

	if model != nil {
		stmt.Keys = model.KeyColumns()
	}

	return stmt
}

// pivotKey binds key for the column of the join table that holds it, which is
// declared as declared.
func pivotKey(p *meta.Pivot, declared valuer.TimeType, key any) qb.Param {
	return hidden(asDateTime(declared, key), p.Sensitive)
}

// pivotPairs matches the join rows of local to foreign, in two conditions.
func pivotPairs(p *meta.Pivot, times pivotTimes, local any, foreign []any) []qb.Cond {
	values := make([]qb.Expr, len(foreign))

	for i, key := range foreign {
		values[i] = pivotKey(p, times.foreign, key)
	}

	return []qb.Cond{
		qb.Compare{
			Left:  qb.Column{Name: p.Local},
			Op:    qb.OpEq,
			Right: pivotKey(p, times.local, local),
		},
		qb.In{Left: qb.Column{Name: p.Foreign}, Values: values},
	}
}
