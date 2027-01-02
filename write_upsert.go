package ant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/track"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// FieldRef names a column of any type, from F.
type FieldRef struct {
	field *meta.Field
	model *meta.Model
	err   error
}

// F names a column, for APIs that take a list of columns of different types.
func F[V any](field *V) FieldRef {
	f, model, err := fieldOf(pointerTo(field))

	return FieldRef{f, model, err}
}

// errEmptyFieldRef reports the zero FieldRef, which a map lookup that misses
// returns.
var errEmptyFieldRef = fmt.Errorf(
	"%w: the FieldRef is empty, as a map lookup that misses returns",
	ErrNotProbe,
)

// fault returns why the reference names no column, or nil.
func (r FieldRef) fault() error {
	if r.err == nil && r.field == nil {
		return errEmptyFieldRef
	}

	return r.err
}

// Asc orders by the column, ascending, as Col(field).Asc() does. A map from the
// names a request may sort by to FieldRef holds columns of different types, and
// a name that is not in it is refused:
//
//	sorts := map[string]ant.FieldRef{"name": ant.F(&Users.Name), "age": ant.F(&Users.Age)}
//	if ref, ok := sorts[orderBy]; ok {
//		q = q.Order(ref.Asc())
//	}
//
// The zero FieldRef, from a lookup that misses, makes the query fail with
// ErrNotProbe.
func (r FieldRef) Asc() Sort { return r.sort(false) }

// Desc orders by the column, descending.
func (r FieldRef) Desc() Sort { return r.sort(true) }

func (r FieldRef) sort(desc bool) Sort {
	if err := r.fault(); err != nil {
		return Sort{err: err}
	}

	return Sort{
		order: qb.Order{Value: r.model.ColumnOf(r.field), Desc: desc},
		refs:  r.model.Self(),
	}
}

// Conflict says what to do when an insert hits a unique constraint. Start one
// with OnConflict.
type Conflict struct {
	columns []string
	update  []string
	set     []qb.Assignment
	nothing bool
	err     error

	// first is the first field named, and other the first of another model than
	// first's. A conflict does not know its model until a table writes with it,
	// and if the fields are of two models, one of them is wrong for any table.
	first, other namedColumn
}

// namedColumn is a column with the model of the field that named it.
type namedColumn struct {
	model  *meta.Model
	column string
}

// name records the model of a field the conflict names.
func (c *Conflict) name(model *meta.Model, column string) {
	switch {
	case c.first.model == nil:
		c.first = namedColumn{model, column}
	case c.other.model == nil && model != c.first.model:
		c.other = namedColumn{model, column}
	}
}

// foreign returns an error if the conflict names a field of another model. Only
// the column's name goes into the statement, so such a field wrote the column
// of the table that shares its name (#852).
func (c *Conflict) foreign(model *meta.Model) error {
	for _, n := range [...]namedColumn{c.first, c.other} {
		if n.model != nil && n.model != model {
			return wrongField(columnOf(n.model, n.column), n.model, model)
		}
	}

	return nil
}

// OnConflict names the column of the unique constraint. Add more with And.
func OnConflict[V any](field *V) *Conflict { return (&Conflict{}).add(F(field)) }

func (c *Conflict) add(ref FieldRef) *Conflict {
	n := *c
	n.columns = slices.Clone(c.columns)

	if err := ref.fault(); err != nil {
		n.err = errors.Join(n.err, err)

		return &n
	}

	n.columns = append(n.columns, ref.field.Column)
	n.name(ref.model, ref.field.Column)

	return &n
}

// And adds a column for a constraint on several columns.
func (c *Conflict) And(ref FieldRef) *Conflict { return c.add(ref) }

// DoNothing keeps the existing row.
func (c *Conflict) DoNothing() *Conflict {
	n := *c
	n.nothing = true

	return &n
}

// DoUpdate overwrites only the named columns of the existing row. By default,
// every column except the key, the constraint's own and the soft delete's
// DeletedAt is overwritten, with the entity's values, including a zero the
// insert leaves to a column's default. So an upsert does not bring back a
// soft-deleted row unless DoUpdate names DeletedAt.
func (c *Conflict) DoUpdate(fields ...FieldRef) *Conflict {
	n := *c
	n.update = slices.Clone(c.update)

	for _, ref := range fields {
		if err := ref.fault(); err != nil {
			n.err = errors.Join(n.err, err)

			continue
		}

		n.update = append(n.update, ref.field.Column)
		n.name(ref.model, ref.field.Column)
	}

	return &n
}

// Set assigns values on conflict, as well as any named in DoUpdate.
func (c *Conflict) Set(assignments ...Assignment) *Conflict {
	n := *c
	n.set = slices.Clone(c.set)

	for _, a := range assignments {
		if a.err != nil {
			n.err = errors.Join(n.err, a.err)

			continue
		}

		n.set = append(n.set, a.node)
		n.name(a.model, a.node.Column)
	}

	return &n
}

// clause returns the ON CONFLICT clause for a model. An update moves the version
// on, as every write does, so a copy loaded before it cannot save over it. The
// version is ant's to keep, so naming it is an error. An update also sets
// UpdatedAt to now, unless the clause assigns it: the inserted row's value is
// the struct's, which for a loaded copy is the time it was last saved.
//
// The update overwrites a column with the row the insert offers, except where
// the insert leaves the column to the database: a zero field with a default,
// whose offered value is the database's default. There it writes what e holds,
// zero or not, as Update would (#142). E is nil when the clause is only checked.
// A field of another model is ErrWrongModel.
//
// Offered names the columns of an INSERT ... SELECT, nil for rows of entities.
// Its offered row holds the default of every other column, so the update
// overwrites only the offered ones, and naming another in DoUpdate is an error.
func (c *Conflict) clause(
	model *meta.Model,
	now time.Time,
	e unsafe.Pointer,
	offered []string,
) (*qb.Conflict, error) {
	if err := c.foreign(model); err != nil {
		return nil, err
	}

	out := &qb.Conflict{Columns: c.columns, Target: partialTarget(model, c.columns)}

	if c.nothing {
		return out, nil
	}

	if err := managedColumns(model, c.update, c.set); err != nil {
		return nil, err
	}

	for _, name := range c.update {
		if offered == nil || slices.Contains(offered, name) {
			continue
		}

		what := "column " + name

		if f := model.Column(name); f != nil {
			what = model.Type.Name() + "." + f.Name
		}

		return nil, fmt.Errorf("ant: DoUpdate names %s, which the projection does not map", what)
	}

	names := c.update
	if len(names) == 0 && len(c.set) == 0 {
		for _, f := range model.Updatable() {
			// The soft delete stays as it is: written with the rest, the
			// entity's zero DeletedAt brought a deleted row back (#380). Name it
			// in DoUpdate to restore the row on purpose.
			if slices.Contains(c.columns, f.Column) || f == model.Version || f == model.Updated ||
				f == model.SoftDelete {
				continue
			}

			if offered == nil || slices.Contains(offered, f.Column) {
				names = append(names, f.Column)
			}
		}
	}

	for _, name := range names {
		var value qb.Expr = qb.Column{Alias: "excluded", Name: name}

		if f := model.Column(name); e != nil && f != nil && f.Default && isZeroValue(f.Value(e)) {
			value = fieldParam(f, f.Value(e).Interface())
		}

		out.Set = append(out.Set, qb.Assignment{Column: name, Value: value})
	}

	out.Set = append(out.Set, c.set...)

	if err := assignedTwice(model, "assignments", assignedColumns(out.Set)); err != nil {
		return nil, err
	}

	if f := model.Updated; f != nil && !slices.Contains(assignedColumns(out.Set), f.Column) {
		out.Set = append(
			out.Set,
			qb.Assignment{Column: f.Column, Value: qb.Param{Value: timeValue(f, now).Interface()}},
		)
	}

	if v := model.Version; v != nil {
		out.Set = append(out.Set, nextVersion(model))
	}

	// The update touches only rows the model's queries see: its own kind's
	// (#391) and, under a tenant filter, its own tenant's (#397).
	out.Where = append(out.Where, writeFilters(model)...)

	return out, nil
}

// writeFilters returns the model's global filters for a write by key: an
// upsert's update, and SaveChanges' updates and deletes. They keep those writes
// to the rows the model's queries see, so a key from a request body cannot reach
// another tenant's row (#397) or another kind's (#391). The soft delete is not
// one of them: a write by key may update a soft-deleted row, as before.
func writeFilters(model *meta.Model) []qb.Cond {
	var out []qb.Cond

	for i, f := range model.Filters {
		if f.Name != meta.SoftDeleteFilter {
			out = append(out, qb.Lazy{Build: f.Build, Key: &model.Filters[i]})
		}
	}

	return out
}

// partialTarget returns the predicate of the partial unique index on exactly the
// conflict's columns, which PostgreSQL and SQLite match to ON CONFLICT only when
// the statement repeats it: a soft-deleted model keeps its emails unique that
// way, and an upsert by email found no constraint (#150). Columns that a key or
// another unique index covers whole need none, and two partial indexes on them
// leave the database to say which it can't choose.
func partialTarget(model *meta.Model, columns []string) []qb.Cond {
	if len(columns) == 0 {
		return nil
	}

	same := func(fields []*meta.Field) bool {
		return len(fields) == len(columns) &&
			!slices.ContainsFunc(fields, func(f *meta.Field) bool {
				return f == nil || !slices.Contains(columns, f.Column)
			})
	}

	if same(model.Keys) {
		return nil
	}

	if f := model.Column(columns[0]); len(columns) == 1 && f != nil && f.Unique {
		return nil
	}

	var partial []*meta.Index

	for _, idx := range model.Indexes {
		fields := make([]*meta.Field, len(idx.Parts))

		for i, p := range idx.Parts {
			fields[i] = p.Field
		}

		switch {
		case !idx.Unique || !same(fields):
		case idx.Where == "":
			return nil
		default:
			partial = append(partial, idx)
		}
	}

	if len(partial) != 1 {
		return nil
	}

	return []qb.Cond{qb.Fragment{SQL: partial[0].Where}}
}

// managedColumns refuses an update that names a column ant keeps itself: the
// version, which ant moves on, and fields that updates never write, which are
// immutable, readonly, or computed. Without this, an explicit assignment would
// change what the tag says stays put.
func managedColumns(model *meta.Model, columns []string, set []qb.Assignment) error {
	named := slices.Clone(columns)

	for _, a := range set {
		named = append(named, a.Column)
	}

	for _, column := range named {
		f := model.Column(column)
		if f == nil {
			continue
		}

		var why string

		switch {
		case f == model.Version:
			why = "a version, which ant moves on by itself"
		case f.Immutable:
			why = "immutable, written on insert only"
		case f.ReadOnly:
			why = "readonly, filled by the database"
		case f.Computed:
			why = "computed, never written"
		default:
			continue
		}

		return fmt.Errorf("ant: %s.%s is %s; leave it out", model.Type.Name(), f.Name, why)
	}

	return nil
}

// one is a literal 1, which takes no parameter: InsertMany fills a statement
// with as many rows as the parameter limit allows.
var one = qb.Fragment{SQL: "1"}

// nextVersion is the assignment that moves the stored version on by one.
func nextVersion(model *meta.Model) qb.Assignment {
	v := model.Version

	return qb.Assignment{
		Column: v.Column,
		Value: qb.Binary{
			Left:  qb.Column{Table: model.Table, Name: v.Column},
			Op:    "+",
			Right: one,
		},
	}
}

// insertStatement returns a one-row INSERT for e. Generated zero keys are left
// out for the database to fill in.
func insertStatement(model *meta.Model, e unsafe.Pointer) *qb.Insert {
	stmt := &qb.Insert{Table: model.Table}

	var row []qb.Expr

	for _, f := range model.Writable() {
		if f.FromDatabase() && isZeroValue(f.Value(e)) {
			continue
		}

		stmt.Columns = append(stmt.Columns, f.Column)
		row = append(row, fieldParam(f, f.Value(e).Interface()))
	}

	if len(row) > 0 {
		stmt.Rows = [][]qb.Expr{row}
	}

	return stmt
}

func storedColumns(model *meta.Model) []qb.Selected {
	fields := model.Stored()

	out := make([]qb.Selected, len(fields))

	for i, f := range fields {
		out[i] = qb.Selected{Value: qb.Column{Name: f.Column}}
	}

	return out
}

// Upsert inserts e, or follows conflict if a unique constraint already holds the
// row. With an update, e receives the stored row, including its key. With
// DoNothing, it stays as it was and Upsert reports false. If the upsert fails or
// its transaction is rolled back, e has its own values again. It offers e as a new
// row, so it checks the Validate rules and runs Validate, BeforeInsert, and
// AfterInsert whichever way the database goes, as GORM runs its create hooks.
// It ignores relations, as InsertMany does, and does not invoke SaveInterceptor
// or Observer callbacks.
func (t *Table[T]) Upsert[Ctx context.Context](ctx Ctx, e *T, conflict *Conflict) (bool, error) {
	model, err := t.model()
	if err != nil {
		return false, err
	}

	return t.in(ctx).state.upsert(ctx, model, unsafe.Pointer(e), conflict)
}

func (s *state) upsert(
	ctx context.Context,
	model *meta.Model,
	e unsafe.Pointer,
	conflict *Conflict,
) (bool, error) {
	switch {
	case e == nil:
		return false, ErrNilEntity
	case conflict == nil:
		return false, errors.New("ant: Upsert needs a Conflict")
	case conflict.err != nil:
		return false, conflict.err
	}

	if model.ReadOnly {
		return false, fmt.Errorf("%w: %s", ErrReadOnly, model.Type.Name())
	}

	now := s.settings.timestamp()

	if _, err := conflict.clause(model, now, nil, nil); err != nil {
		return false, err
	}

	if err := validateSet(ctx, model, conflict.set); err != nil {
		return false, err
	}

	ctx, release, err := s.claim(ctx, s.touchesTracker())
	if err != nil {
		return false, err
	}

	defer release()

	// The hooks run in the write's transaction, the context's or the one ctx is
	// bound to, and what they run with their ctx does too (#144). BeforeInsert
	// runs in it as well, so what it writes is undone with the upsert. Outside a
	// transaction, only an AfterInsert or a read-back opens one: with Before hooks
	// alone, one row opens none, as Insert does, and what BeforeInsert writes
	// stands.
	hooked := ctx.Value(skipHooks{}) == nil && hooksOf(model).writes()

	n := &node{model: model, entity: e}
	u := newUnit(s)

	// missed is a conflict that wrote nothing, which readInto reports as
	// ErrNotFound, told apart from a hook's own ErrNotFound.
	var checked, missed bool

	// The row read back replaces every value of e, so a failure or a rollback has to
	// put back those that e had when the row was sent. Nil until then.
	var sent unsafe.Pointer

	// An AfterInsert error has to undo the write, which a transaction covers, and
	// so has an error of the SELECT that reads the row back (decision 252).
	err = s.transactHooked(
		ctx,
		hooksOf(model).afterInsert || !s.upsertReturns(),
		hooked,
		func(ctx context.Context, to exec.Executor) error {
			if err := n.beforeInsert(ctx); err != nil {
				return err
			}

			// The keys the database fills in, taken back if the write is.
			for _, f := range model.Keys {
				if f.FromDatabase() && isZeroValue(f.Value(n.entity)) {
					n.generated = append(n.generated, f)
				}
			}

			if err := zeroKey(model, n.entity); err != nil {
				return err
			}

			u.stamp(n)

			// The clause is made from e as the hooks and stamps left it, as the
			// insert is, so that both leave the same columns to the database.
			clause, err := conflict.clause(model, now, e, nil)
			if err != nil {
				return err
			}

			// A copy that carries a version updates only the row it was loaded
			// from. A new entity, whose version only the stamp gave it, has none
			// to check.
			checked = !slices.Contains(n.stamped, model.Version) &&
				versionCheck(model, e, clause)

			if err := s.guardSet(ctx, model, clause); err != nil {
				return err
			}

			stmt := insertStatement(model, e)
			stmt.Conflict = clause
			sent = copyEntity(model, e)

			rows, err := s.upsertRows(ctx, to, model, stmt, e, checked)
			if err == nil {
				err = readInto(rows, model.Type, e, s.models)
			}

			if err != nil {
				missed = errors.Is(err, ErrNotFound)

				return err
			}

			return n.afterInsert(ctx)
		},
		func(ctx context.Context) {
			if s.tx != nil && s.tx.sees() {
				n.restore = n.replaced(sent)
			}

			if !s.settings.tracking {
				// As Insert does: without an entry, hand the restore to the
				// transaction so a rollback takes back the key and stamps.
				if restore := u.undoing(n); restore != nil {
					s.recordRestore(ctx, func() { restore(n.entity) })
				}

				return
			}

			if model.Key() == nil {
				return
			}

			// As a unit's commit does: a rollback takes back the key and the
			// stamps and, for an entity tracked here, stops tracking it.
			tracker := s.tracker

			if entry := tracker.Get(n.entity); entry != nil {
				s.record(ctx, tracker.Saved(entry, track.Unchanged, u.undoing(n)))
				entry.Stored(n.written)
				tracker.Rekey(entry)

				return
			}

			s.record(ctx, tracker.Added(model, n.entity, u.undoing(n)))

			if added := tracker.Get(n.entity); added != nil {
				added.Stored(n.written)
			}
		},
	)
	if err != nil {
		for _, p := range n.replaced(sent) {
			p.field.Value(n.entity).Set(p.value)
		}

		for _, f := range slices.Concat(n.generated, n.stamped) {
			f.Value(n.entity).SetZero()
		}

		switch {
		case missed && checked:
			key, _ := model.KeyOf(e)

			ce := concurrencyError(model, key)
			ce.by = conflictNames(model, conflict, e)

			return false, ce
		case missed:
			return false, nil
		}

		return false, err
	}

	return true, nil
}

// replaced returns the values of before, n's entity as an upsert sent it, that the row
// read back changed. It leaves out those the database or the unit filled, which go
// back to zero. Before is nil if it wasn't sent, and nothing was read.
func (n *node) replaced(before unsafe.Pointer) []prior {
	if before == nil {
		return nil
	}

	var out []prior

	for _, f := range n.model.Stored() {
		if slices.Contains(n.generated, f) || slices.Contains(n.stamped, f) {
			continue
		}

		if was := f.Value(
			before,
		); !reflect.DeepEqual(
			was.Interface(),
			f.Value(n.entity).Interface(),
		) {
			out = append(out, prior{f, copyOf(f, before)})
		}
	}

	return out
}

// versionCheck limits the conflict's update to the version e carries, if any, and
// reports whether it did. A zero version is a new entity, which has none to
// check. A copy that is out of date then changes nothing, which the returned rows
// or the row count tell.
func versionCheck(model *meta.Model, e unsafe.Pointer, c *qb.Conflict) bool {
	v := model.Version

	switch {
	case v == nil, len(c.Set) == 0, isZeroValue(v.Value(e)):
		return false
	}

	c.Where = append(c.Where, qb.Compare{
		Left:  qb.Column{Table: model.Table, Name: v.Column},
		Op:    qb.OpEq,
		Right: qb.Param{Value: v.Value(e).Interface()},
	})

	return true
}

// guardSet moves the conditions of a conflict's update, the model's filters and a
// copy's version, into its assignments on a database whose ON DUPLICATE KEY UPDATE
// takes no WHERE. Each assignment then keeps the stored value unless the
// conditions hold, so an update of a row they leave out changes nothing.
//
// MySQL and MariaDB run the assignments in order, each seeing what those before it
// set, while the conditions are about the row as it was. An assignment to a column
// they read therefore goes last. Where that isn't enough, as with two such
// columns, the first assignment keeps the answer in a user variable, which the
// others read. The filters are built here, once, and with ctx.
func (s *state) guardSet(ctx context.Context, model *meta.Model, c *qb.Conflict) error {
	if len(c.Where) == 0 || dialect.Supports(s.dialect, dialect.ConflictWhere) {
		return nil
	}

	where := make([]qb.Cond, len(c.Where))
	read, known := map[string]bool{}, true

	for i, cond := range c.Where {
		where[i] = cond

		if lazy, ok := cond.(qb.Lazy); ok {
			built, err := lazy.Build(ctx)
			if err != nil {
				return err
			}

			// It stays under its key, which keeps a filter that reads its own
			// model from being applied inside itself.
			lazy.Build = func(context.Context) (qb.Cond, error) { return built, nil }
			where[i], cond = lazy, built
		}

		known = known && guardColumns(cond, read)
	}

	var holds qb.Cond = qb.And{Children: where}

	first := holds

	if !guardLast(c.Set, read, known) {
		answer := qb.Case{Whens: []qb.When{{If: holds, Then: one}}, Else: qb.Fragment{SQL: "0"}}
		first = qb.Fragment{SQL: "(@ant_guard := ?) = 1", Args: []qb.Expr{answer}}
		holds = qb.Fragment{SQL: "@ant_guard = 1"}
	}

	for i, a := range c.Set {
		held := holds

		if i == 0 {
			held = first
		}

		c.Set[i].Value = qb.Case{
			Whens: []qb.When{{If: held, Then: a.Value}},
			Else:  qb.Column{Table: model.Table, Name: a.Column},
		}
	}

	c.Where = nil

	return nil
}

// guardLast puts the assignment to a column in read last in set, and reports
// whether every assignment then sees the columns in read as they were. That fails
// with two such assignments, or one whose value may read a column that another
// assignment sets, which moving it would change. Known is false when the guard may
// read columns that read doesn't hold.
func guardLast(set []qb.Assignment, read map[string]bool, known bool) bool {
	if len(set) == 1 {
		return true
	}

	if !known {
		return false
	}

	at := -1

	for i, a := range set {
		switch {
		case !read[strings.ToLower(a.Column)]:
		case at >= 0:
			return false
		default:
			at = i
		}
	}

	if at < 0 || at == len(set)-1 {
		return true
	}

	moved := set[at]

	if column, ok := moved.Value.(qb.Column); !ok || column.Alias != "excluded" {
		if _, ok := qb.ParamOf(moved.Value); !ok {
			return false
		}
	}

	copy(set[at:], set[at+1:])
	set[len(set)-1] = moved

	return true
}

// guardColumns adds to read the columns, in lower case, that node reads, a
// condition or an expression of one, and reports whether it can tell: it can't
// for raw SQL and subqueries, which may read any.
func guardColumns(node any, read map[string]bool) bool {
	all := func(nodes ...any) bool {
		known := true

		for _, n := range nodes {
			known = guardColumns(n, read) && known
		}

		return known
	}

	switch n := node.(type) {
	case nil, qb.Param, *qb.Param:
		return true
	case qb.Column:
		read[strings.ToLower(n.Name)] = true

		return true
	case qb.Compare:
		return all(n.Left, n.Right)
	case *qb.Compare:
		return all(n.Left, n.Right)
	case qb.IsNull:
		return guardColumns(n.Left, read)
	case qb.Between:
		return all(n.Left, n.Low, n.High)
	case qb.In:
		known := n.List() && guardColumns(n.Left, read)

		for _, v := range n.Values {
			known = guardColumns(v, read) && known
		}

		return known
	case qb.Not:
		return guardColumns(n.Child, read)
	case qb.And:
		return guardChildren(n.Children, read)
	case qb.Or:
		return guardChildren(n.Children, read)
	}

	return false
}

func guardChildren(children []qb.Cond, read map[string]bool) bool {
	known := true

	for _, c := range children {
		known = guardColumns(c, read) && known
	}

	return known
}

// upsertReturns reports whether an upsert returns the stored row itself, rather
// than have a SELECT read it back.
func (s *state) upsertReturns() bool {
	return s.dialect.SupportsReturning() && !dialect.SyntaxOf(s.dialect).DuplicateKey
}

// upsertRows runs an upsert and returns the stored row, or ErrNotFound if it did
// nothing. ON DUPLICATE KEY returns the old row even when it changed nothing, so
// there, as with no RETURNING at all, the row count decides. If the conflict
// columns are not known, a confirmed insert is read back by its primary key.
// Checked says the update checks a version,
// which moves on whenever it goes ahead, so no change means it was turned down.
func (s *state) upsertRows(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	stmt *qb.Insert,
	e unsafe.Pointer,
	checked bool,
) (exec.Rows, error) {
	if s.upsertReturns() {
		stmt.Returning = storedColumns(model)

		return s.queryOn(ctx, to, stmt)
	}

	if len(stmt.Conflict.Columns) == 0 {
		return nil, fmt.Errorf(
			"%w: an upsert with no conflict columns on %s",
			ErrUnsupported,
			s.dialect.Name(),
		)
	}

	d := s.dialect

	conflictMatch, byKey, err := upsertConflictMatch(d, model, stmt, e)
	if err != nil {
		return nil, err
	}

	var generated *meta.Field

	if byKey {
		switch k := model.Key(); {
		case k != nil && k.Generated && meta.IsInteger(k.Type) && !slices.Contains(stmt.Columns, k.Column):
			generated = k
		case len(model.Keys) == 0 || slices.ContainsFunc(model.Keys, func(k *meta.Field) bool {
			return !slices.Contains(stmt.Columns, k.Column)
		}):
			return nil, fmt.Errorf(
				"%w: upsert of %s with a NULL or defaulted conflict column needs a supplied or auto-increment primary key",
				ErrUnsupported,
				model.Type.Name(),
			)
		}
	}

	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return nil, err
	}

	s.wrote(ctx)

	result, err := to.ExecContext(ctx, text, args...)
	if err != nil {
		return nil, err
	}

	changed, err := result.RowsAffected()

	switch {
	case err != nil:
		return nil, err
	// No row changed: the conflict did nothing, or its condition, such as a
	// copy's version, turned the update down.
	case changed == 0 && (len(stmt.Conflict.Set) == 0 || checked):
		return nil, ErrNotFound
	}

	read := &qb.Select{Columns: storedColumns(model), From: qb.Source{Table: model.Table}}

	switch {
	case byKey && changed == 1 && generated != nil:
		id, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}

		if id == 0 {
			return nil, fmt.Errorf(
				"ant: upsert of %s did not return a generated primary key",
				model.Type.Name(),
			)
		}

		read.Where = []qb.Cond{qb.Compare{
			Left:  model.ColumnOf(generated),
			Op:    qb.OpEq,
			Right: fieldParam(generated, id),
		}}
	case byKey && changed == 1:
		for _, k := range model.Keys {
			read.Where = append(read.Where, qb.Compare{
				Left:  model.ColumnOf(k),
				Op:    qb.OpEq,
				Right: fieldParam(k, k.Value(e).Interface()),
			})
		}
	default:
		read.Where = conflictMatch
	}

	// With no row changed, the conflict may be on a row the filters hide, which the
	// update left alone, and that is not this model's row to read back. A row that
	// was written is, even where the write put it outside the filters, as closing a
	// task does under a filter for open ones.
	if changed == 0 {
		read.Where = append(read.Where, writeFilters(model)...)
	}

	return s.queryOn(ctx, to, read)
}

func upsertConflictMatch(
	d dialect.Dialect, model *meta.Model, stmt *qb.Insert, e unsafe.Pointer,
) ([]qb.Cond, bool, error) {
	match := make([]qb.Cond, 0, len(stmt.Conflict.Columns))
	duplicate := dialect.SyntaxOf(d).DuplicateKey
	needsKey := false

	for _, name := range stmt.Conflict.Columns {
		column := model.Column(name)
		if column == nil {
			return nil, false, fmt.Errorf(
				"%w: no conflict column %q on %s",
				ErrWrongModel,
				name,
				model.Type.Name(),
			)
		}

		i := slices.Index(stmt.Columns, name)

		if duplicate && i < 0 && !column.Generated {
			// The insert left the column to its default, so the row it met, if
			// any, holds the default and not the field's zero.
			needsKey = true

			match = append(match, qb.Compare{
				Left:  qb.Column{Name: name},
				Op:    qb.OpEq,
				Right: qb.Func{Name: "DEFAULT", Args: []qb.Expr{qb.Column{Name: name}}},
			})

			continue
		}

		var arg qb.Param

		switch {
		case !duplicate || i < 0:
			arg = fieldParam(column, column.Value(e).Interface())
			needsKey = duplicate
		default:
			arg, _ = qb.ParamOf(stmt.Rows[0][i])

			value, null, err := upsertConflictValue(dialect.Arg(d, arg.Value))
			if err != nil {
				return nil, false, err
			}

			arg.Value = value
			stmt.Rows[0][i] = arg
			needsKey = needsKey || null
		}

		match = append(match, qb.Compare{Left: qb.Column{Name: name}, Op: qb.OpEq, Right: arg})
	}

	return match, needsKey, nil
}

func upsertConflictValue(arg any) (any, bool, error) {
	if secret, ok := arg.(qb.Secret); ok {
		value, null, err := upsertConflictValue(secret.V)

		return qb.Secret{V: value}, null, err
	}

	value, err := valuer.Of(arg)
	if err != nil {
		return nil, false, err
	}

	rv := reflect.ValueOf(value)
	for rv.Kind() == reflect.Pointer && !rv.IsNil() {
		rv = rv.Elem()
	}

	return value, !rv.IsValid() ||
		(rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Slice) && rv.IsNil(), nil
}

// insertOptions configures InsertMany.
type insertOptions struct {
	batch    int
	conflict *Conflict
}

// InsertOption configures InsertMany and InsertFrom.
type InsertOption func(*insertOptions)

// BatchSize sets the most rows in one statement. The default is 1000, which is
// also the most SQL Server takes in one.
func BatchSize(n int) InsertOption { return func(o *insertOptions) { o.batch = n } }

// WithConflict applies a Conflict to every row of InsertMany or InsertFrom.
func WithConflict(c *Conflict) InsertOption { return func(o *insertOptions) { o.conflict = c } }

// InsertMany writes many rows quickly, in multi-row statements, and returns how
// many were inserted. It writes all of them or none: several statements run in one
// transaction, and on PostgreSQL a single one after which nothing can fail runs by
// itself, which spares two round trips. Unlike Insert, it ignores
// relations, runs no hooks but Validate and does not track the rows, so a column
// a BeforeInsert hook would set, such as a tenant, must be set on each row. Every
// row is checked against the model's rules, and by its Validate method, before
// any is sent: one bad row stops them all, with an error that says which it is.
// WithoutValidation skips that. What
// the database fills is read back into the structs, as Insert does: generated
// keys, columns with a default a row leaves zero, and read-only columns. Rows
// whose key the database fills from a default go in one at a time, since
// nothing else ties a returned row to its struct, and a database with no
// RETURNING refuses them, as Insert does. With WithConflict, where rows may be
// skipped, nothing is read back, keys and versions included. If it fails, the
// structs are as they were.
func (t *Table[T]) InsertMany[Ctx context.Context](
	ctx Ctx,
	entities []*T,
	options ...InsertOption,
) (int64, error) {
	model, err := t.model()
	if err != nil {
		return 0, err
	}

	return t.state.insertMany(ctx, model, addresses(entities), options)
}

func (s *state) insertMany(
	ctx context.Context,
	model *meta.Model,
	entities []unsafe.Pointer,
	options []InsertOption,
) (int64, error) {
	o := insertOptions{batch: 1000}

	for _, option := range options {
		option(&o)
	}

	if o.batch < 1 {
		return 0, fmt.Errorf("ant: batch size %d", o.batch)
	}

	// A batch is one VALUES list, which SQL Server takes up to 1000 rows of.
	if most := dialect.SyntaxOf(s.dialect).MaxRows; most > 0 {
		o.batch = min(o.batch, most)
	}

	if o.conflict != nil && o.conflict.err != nil {
		return 0, o.conflict.err
	}

	if slices.Contains(entities, nil) {
		return 0, ErrNilEntity
	}

	if len(entities) == 0 {
		return 0, nil
	}

	if model.ReadOnly {
		return 0, fmt.Errorf("%w: %s", ErrReadOnly, model.Type.Name())
	}

	if o.conflict != nil {
		if _, err := o.conflict.clause(model, time.Time{}, nil, nil); err != nil {
			return 0, err
		}

		if err := validateSet(ctx, model, o.conflict.set); err != nil {
			return 0, err
		}
	}

	// A conflict's update can write the zero an insert leaves to a default, so
	// there the zero is checked too, as Upsert does.
	insert := o.conflict == nil || o.conflict.nothing
	if err := validateMany(ctx, s, model, entities, nil, insert); err != nil {
		return 0, err
	}

	for _, e := range entities {
		if err := zeroKey(model, e); err != nil {
			return 0, err
		}
	}

	// Only an outer transaction that ant can settle needs an undo step. The
	// failure cleanup below resets the values itself, which takes no memory per
	// row.
	stamper := newUnit(s)
	visibleTx := s.txOf(ctx)
	recordUndo := visibleTx != nil && visibleTx.sees()

	stamped := node{model: model}

	// One flat slice holds every row's filled values; the transaction gets one
	// closure that restores them all.
	var undo []bulkInsertUndo

	if recordUndo {
		undo = make([]bulkInsertUndo, 0, len(entities))
	}

	// Rows next to each other that got the same stamps, as most batches are one of.
	var stamps []stampedRows

	for i, e := range entities {
		stamped.entity, stamped.stamped = e, stamped.stamped[:0]
		stamper.stamp(&stamped)

		if n := len(stamps); n > 0 && slices.Equal(stamps[n-1].fields, stamped.stamped) {
			stamps[n-1].to = i + 1
		} else {
			stamps = append(stamps, stampedRows{slices.Clone(stamped.stamped), i, i + 1})
		}

		if !recordUndo {
			continue
		}

		for _, field := range stamped.stamped {
			undo = append(undo, bulkInsertUndo{
				entity: e,
				field:  field,
				old:    reflect.Zero(field.Type),
			})
		}

		// Conflict rows are not read back, so only the stamp values changed on
		// their structs before the write.
		if o.conflict == nil {
			for _, field := range databaseFills(model, e) {
				// Stamped fields were appended above; databaseFills only overlaps
				// them for a read-only field the stamp also sets.
				if slices.Contains(stamped.stamped, field) {
					continue
				}

				// databaseFills picks zero fields; only a non-zero read-only value
				// needs its old copy kept.
				old := reflect.Zero(field.Type)

				if current := field.Value(e); !current.IsZero() {
					old = copyOf(field, e)
				}

				undo = append(undo, bulkInsertUndo{
					entity: e,
					field:  field,
					old:    old,
				})
			}
		}
	}

	var (
		total    int64
		assigned []unsafe.Pointer
		filled   []filledRows
	)

	key := model.Key()

	groups := keyGroups(model, entities)

	// Without DEFAULT in a VALUES list, as on SQLite, a statement leaves out the
	// columns its rows leave to their defaults, so its rows must agree on them.
	noDefault := !dialect.Supports(s.dialect, dialect.DefaultKeyword)

	// Without a conflict, the rows of a group leave the same columns to their
	// defaults, so what to read back is the same for all of them. DoNothing
	// writes no update, so its rows need no such split.
	if noDefault || o.conflict == nil || !o.conflict.nothing {
		groups = defaultGroups(model, groups)
	}

	err := s.transactOne(ctx, s.oneStatement(model, groups, o), func(to exec.Executor) error {
		// Asked once, by the first group that has enough rows.
		step, asked := int64(0), false

		for _, group := range groups {
			generated := key != nil && key.Generated && isZeroValue(key.Value(group[0]))
			columns := insertColumns(model, generated)

			if generated && o.conflict == nil && !asked && len(group) >= keyStepRows &&
				o.batch > 1 && !s.dialect.SupportsReturning() {
				var err error

				if step, err = s.keyStep(ctx, to, model); err != nil {
					return err
				}

				asked = true
			}

			if noDefault {
				columns = withoutZeroDefaults(columns, group[0])
			}

			// With a conflict, rows may be skipped or meet a stored row, so
			// nothing is read back but the key, as the doc says.
			if fills := databaseFills(model, group[0]); o.conflict == nil &&
				slices.ContainsFunc(fills, func(f *meta.Field) bool {
					return f != key || !generated
				}) {
				filled = append(filled, filledRows{fields: fills, given: givenZeros(group, fills)})

				n, err := s.insertReadingBack(
					ctx,
					to,
					model,
					group,
					columns,
					fills,
					o.batch,
					step,
					&filled[len(filled)-1].rows,
				)
				if err != nil {
					return err
				}

				total += n

				continue
			}

			size := min(
				o.batch,
				dialect.SyntaxOf(s.dialect).ParameterLimit()/max(len(columns), 1),
			)

			if generated && o.conflict == nil && step == 0 &&
				!s.dialect.SupportsReturning() ||
				len(columns) == 0 {
				size = 1 // LastInsertId reports one key; DEFAULT VALUES is one row
			}

			for batch := range slices.Chunk(group, size) {
				if generated && o.conflict == nil {
					assigned = append(assigned, batch...)
				}

				n, err := s.insertBatch(ctx, to, model, batch, columns, o.conflict, generated, step)
				if err != nil {
					return err
				}

				total += n
			}
		}

		for i := range undo {
			undo[i].filled = copyOf(undo[i].field, undo[i].entity)
		}

		if len(undo) > 0 {
			s.recordRestore(ctx, func() {
				for i := range undo {
					item := &undo[i]

					current := item.field.Value(item.entity)
					if reflect.DeepEqual(current.Interface(), item.filled.Interface()) {
						item.field.Value(item.entity).Set(item.old)
					}
				}
			})
		}

		return nil
	})
	if err != nil {
		for _, e := range assigned {
			key.Value(e).SetZero()
		}

		// The rows are not there, so the entities must not say they have a version,
		// which an Upsert would then look for.
		for _, given := range stamps {
			for _, field := range given.fields {
				clearField(entities[given.from:given.to], field)
			}
		}

		// What was read back was zero before, as the database filled it.
		for _, f := range filled {
			for _, e := range f.rows {
				for _, field := range f.fields {
					field.Value(e).SetZero()
				}
			}

			for _, given := range f.given {
				given.field.Value(given.entity).Set(given.old)
			}
		}

		return 0, err
	}

	// A row that was there already has a version of its own. An Update of an
	// entity with none takes it from the row, and one with a 1 would miss it.
	if o.conflict != nil {
		for _, given := range stamps {
			if v := model.Version; v != nil && slices.Contains(given.fields, v) {
				clearField(entities[given.from:given.to], v)
			}
		}
	}

	return total, nil
}

func clearField(entities []unsafe.Pointer, field *meta.Field) {
	for _, e := range entities {
		field.Value(e).SetZero()
	}
}

// stampedRows are rows of InsertMany, from one up to another, that were given the same
// fields: the version, the times, the kind and a key made in Go.
type stampedRows struct {
	fields   []*meta.Field
	from, to int
}

// filledRows are the rows a group wrote and what the database filled in them.
// Given are the encrypted zeros the application gave them, to go back to.
type filledRows struct {
	fields []*meta.Field
	rows   []unsafe.Pointer
	given  []bulkInsertUndo
}

// givenZeros returns the encrypted values of zero that rows hold in fields, which are
// not the zero of their type.
func givenZeros(rows []unsafe.Pointer, fields []*meta.Field) []bulkInsertUndo {
	var out []bulkInsertUndo

	for _, f := range fields {
		if !valuer.IsSecure(f.Type) {
			continue
		}

		for _, e := range rows {
			if !f.Value(e).IsZero() {
				out = append(out, bulkInsertUndo{entity: e, field: f, old: copyOf(f, e)})
			}
		}
	}

	return out
}

// bulkInsertUndo is a value InsertMany filled on one row. old is its value
// before the write and filled the value read back after it. The restore leaves
// the field alone when the application changed it after the insert.
type bulkInsertUndo struct {
	entity unsafe.Pointer
	field  *meta.Field
	old    reflect.Value
	filled reflect.Value
}

// oneStatement reports whether InsertMany writes groups in one INSERT, after which
// nothing can fail. If the database fills something in, ant reads it back and
// checks it: a trigger that drops one row of many leaves a key too few, and the
// others must not stay then.
func (s *state) oneStatement(model *meta.Model, groups [][]unsafe.Pointer, o insertOptions) bool {
	if len(groups) != 1 {
		return false
	}

	group := groups[0]
	key := model.Key()
	generated := key != nil && key.Generated && isZeroValue(key.Value(group[0]))

	if o.conflict == nil && (generated || len(databaseFills(model, group[0])) > 0) {
		return false
	}

	columns := insertColumns(model, generated)

	if !dialect.Supports(s.dialect, dialect.DefaultKeyword) {
		columns = withoutZeroDefaults(columns, group[0])
	}

	if len(columns) == 0 {
		return len(group) == 1 // DEFAULT VALUES is one row
	}

	most := dialect.SyntaxOf(s.dialect).ParameterLimit() / len(columns)

	return len(group) <= min(o.batch, most)
}

// keyStepRows is the fewest rows worth asking for a keyStep, which takes about as
// long as three inserts.
const keyStepRows = 5

// keyStep returns the distance between the keys the database gives the rows of one
// INSERT into model's table, as Syntax.KeyStep says, or 0 if only the key of one
// row can be known. It is asked on the connection that inserts, as a session has
// its own, and again by each write, as the table can change between them.
func (s *state) keyStep(ctx context.Context, to exec.Executor, model *meta.Model) (int64, error) {
	query := dialect.SyntaxOf(s.dialect).KeyStep
	if query == "" {
		return 0, nil
	}

	rows, err := to.QueryContext(
		s.withTable(s.ownRead(ctx), model.Table),
		query,
		model.Table.Schema,
		model.Table.Name,
	)
	if err != nil {
		return 0, err
	}

	steps, err := collect[int64](rows, nil)
	if err != nil || len(steps) == 0 {
		return 0, err
	}

	return steps[0], nil
}

// insertKeys runs stmt, whose rows leave key to the database, and returns their keys
// in the order of the rows. Without RETURNING, they are step apart from
// LastInsertId on, and a step of 0 is for a statement with one row.
func (s *state) insertKeys(
	ctx context.Context,
	to exec.Executor,
	stmt *qb.Insert,
	key *meta.Field,
	step int64,
) ([]int64, error) {
	returning := s.dialect.SupportsReturning()

	// A row of only defaults has no list of values.
	count := max(len(stmt.Rows), 1)

	if returning {
		stmt.Returning = []qb.Selected{{Value: qb.Column{Name: key.Column}}}
	}

	text, args, err := s.dialect.Render(stmt)
	if err != nil {
		return nil, err
	}

	ctx = s.withTable(ctx, stmt.Table)

	if !returning {
		result, err := to.ExecContext(ctx, text, args...)
		if err != nil {
			return nil, err
		}

		first, err := result.LastInsertId()
		if err != nil {
			return nil, err
		}

		keys := make([]int64, count)

		for i := range keys {
			keys[i] = first + int64(i)*step
		}

		return keys, nil
	}

	rows, err := to.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, err
	}

	keys, err := collect[int64](rows, nil)
	if err != nil {
		return nil, err
	}

	if len(keys) != count {
		return nil, fmt.Errorf(
			"ant: insert returned %d keys for %d rows",
			len(keys),
			count,
		)
	}

	// One statement draws its sequence values in row order, while RETURNING
	// promises no order, so ascending keys match rows in order.
	slices.Sort(keys)

	return keys, nil
}

// databaseFills lists the fields the database fills in the row at entity, which
// an insert reads back: those left zero that have a default or are generated,
// and the read-only ones a trigger or an expression keeps.
func databaseFills(model *meta.Model, entity unsafe.Pointer) []*meta.Field {
	var out []*meta.Field

	for _, f := range model.Writable() {
		if f.FromDatabase() && isZeroValue(f.Value(entity)) {
			out = append(out, f)
		}
	}

	for _, f := range model.Fields {
		if f.ReadOnly && !f.Computed && !f.WriteOnly {
			out = append(out, f)
		}
	}

	return out
}

// insertReadingBack writes a group whose rows leave fills to the database, and
// reads them back into the structs, as Insert does. Rows go in batches when each
// stored row can be tied to its struct: by a key the application gave, or one that
// step gives, as keyStep says, which one SELECT after the insert matches in the
// database, so the database compares keys its own way; or by a generated key through
// RETURNING, which one statement draws in row order. Otherwise, as for a key the
// database fills from a default, a model with no key, or a generated key with neither
// RETURNING nor a step, the rows go in one by one the way Insert writes them,
// refusals included. Written collects the rows whose fills may have been set.
func (s *state) insertReadingBack(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	group []unsafe.Pointer,
	columns []*meta.Field,
	fills []*meta.Field,
	size int,
	step int64,
	written *[]unsafe.Pointer,
) (int64, error) {
	key := model.Key()
	generated := key != nil && key.Generated && slices.Contains(fills, key)

	given := len(model.Keys) > 0 &&
		!slices.ContainsFunc(model.Keys, func(f *meta.Field) bool {
			return slices.Contains(fills, f)
		})

	// The rows of a statement have keys a step apart, which then find them.
	counted := generated && step > 0

	if !given && !counted && (!generated || !s.dialect.SupportsReturning()) {
		u := newUnit(s)

		for _, e := range group {
			n := node{model: model, entity: e}

			// Before the write, so a failure partway through, as in its
			// read-back, still sets what it may have filled back to zero.
			*written = append(*written, e)

			if err := u.create(ctx, to, &n); err != nil {
				return 0, err
			}
		}

		return int64(len(group)), nil
	}

	limit := dialect.SyntaxOf(s.dialect).ParameterLimit()
	size = min(size, limit/max(len(columns), 1))

	if len(columns) == 0 {
		size = 1 // DEFAULT VALUES is one row
	}

	if given || counted {
		// The SELECT binds each key twice: to find the row, and to name it.
		size = min(size, limit/(2*len(model.Keys)))
	}

	for batch := range slices.Chunk(group, size) {
		if counted {
			// Before the write, which sets the keys and can fail after that.
			*written = append(*written, batch...)
		}

		var (
			stored []unsafe.Pointer
			err    error
		)

		if given || counted {
			stored, err = s.readBackByKey(ctx, to, model, batch, columns, fills, step)
		} else {
			stored, err = s.readBackGenerated(ctx, to, model, batch, columns, fills)
		}

		if err != nil {
			return 0, err
		}

		for i, e := range batch {
			for _, f := range fills {
				f.Value(e).Set(f.Value(stored[i]))
				f.InUTC(e)
			}
		}

		if !counted {
			*written = append(*written, batch...)
		}
	}

	return int64(len(group)), nil
}

// readBackGenerated inserts batch, whose generated keys the database draws, and
// returns its stored rows in the order of batch. One statement draws the keys
// in row order, while RETURNING promises no order, so ascending keys put the
// rows in order.
func (s *state) readBackGenerated(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	batch []unsafe.Pointer,
	columns []*meta.Field,
	fills []*meta.Field,
) (stored []unsafe.Pointer, err error) {
	stmt := insertRows(model, batch, columns)
	stmt.Returning = make([]qb.Selected, len(fills))

	for i, f := range fills {
		stmt.Returning[i] = qb.Selected{Value: qb.Column{Name: f.Column}}
	}

	rows, err := s.queryOn(ctx, to, stmt)
	if err != nil {
		return nil, err
	}

	defer func() { err = joinCleanup(err, rows.Close()) }()

	dest := make([]any, len(fills))

	for rows.Next() {
		row := newEntity(model)

		for i, f := range fills {
			dest[i] = f.Dest(row)
		}

		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}

		stored = append(stored, row)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(stored) != len(batch) {
		return nil, fmt.Errorf("ant: insert returned %d rows for %d", len(stored), len(batch))
	}

	key := model.Key()

	slices.SortFunc(stored, func(a, b unsafe.Pointer) int {
		return compareKeys(key.Value(a), key.Value(b))
	})

	return stored, nil
}

// readBackByKey inserts batch, whose keys the application gave or step gives, and
// reads its stored rows back in the order of batch. The SELECT finds them by their keys
// and names each by its place in batch, so the database compares the keys its
// own way, as it stored them: a time at the column's precision, a fixed-width
// text padded, a value its driver.Valuer wrote, a uuid in its own form.
func (s *state) readBackByKey(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	batch []unsafe.Pointer,
	columns []*meta.Field,
	fills []*meta.Field,
	step int64,
) (stored []unsafe.Pointer, err error) {
	generated := slices.Contains(fills, model.Keys[0])

	if _, err := s.insertBatch(ctx, to, model, batch, columns, nil, generated, step); err != nil {
		return nil, err
	}

	place := qb.Case{Whens: make([]qb.When, len(batch))}

	for i, e := range batch {
		place.Whens[i] = qb.When{
			If:   qb.And{Children: keyConditions(model, e)},
			Then: qb.Fragment{SQL: strconv.Itoa(i)},
		}
	}

	read := &qb.Select{
		Columns: []qb.Selected{{Value: place}},
		From:    qb.Source{Table: model.Table},
		Where:   []qb.Cond{keysOf(model, batch)},
	}

	for _, f := range fills {
		read.Columns = append(read.Columns, qb.Selected{Value: qb.Column{Name: f.Column}})
	}

	rows, err := s.queryOn(ctx, to, read)
	if err != nil {
		return nil, err
	}

	defer func() { err = joinCleanup(err, rows.Close()) }()

	stored = make([]unsafe.Pointer, len(batch))
	dest := make([]any, 1+len(fills))

	for rows.Next() {
		var at int

		row := newEntity(model)
		dest[0] = &at

		for i, f := range fills {
			dest[1+i] = f.Dest(row)
		}

		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}

		if at < 0 || at >= len(batch) || stored[at] != nil {
			return nil, fmt.Errorf("ant: insert read back row %d twice", at)
		}

		stored[at] = row
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i, row := range stored {
		if row == nil {
			return nil, fmt.Errorf(
				"ant: insert returned no row for %s %v",
				model.Type.Name(),
				printed(
					model.Keys[0].Value(batch[i]).Interface(),
					model.Keys[0].Sensitive,
				),
			)
		}
	}

	return stored, nil
}

// keysOf matches the rows of batch by their keys.
func keysOf(model *meta.Model, batch []unsafe.Pointer) qb.Cond {
	match := qb.Or{Children: make([]qb.Cond, len(batch))}

	for i, e := range batch {
		match.Children[i] = qb.And{Children: keyConditions(model, e)}
	}

	return match
}

// compareKeys orders two generated keys, which are integers.
func compareKeys(a, b reflect.Value) int {
	if a.CanInt() {
		return cmp.Compare(a.Int(), b.Int())
	}

	return cmp.Compare(a.Uint(), b.Uint())
}

// keyGroups splits entities into those that need a generated key and the rest,
// which need different column lists.
func keyGroups(model *meta.Model, entities []unsafe.Pointer) [][]unsafe.Pointer {
	key := model.Key()
	if key == nil || !key.Generated {
		return [][]unsafe.Pointer{entities}
	}

	var generated, supplied []unsafe.Pointer

	for _, e := range entities {
		if isZeroValue(key.Value(e)) {
			generated = append(generated, e)
		} else {
			supplied = append(supplied, e)
		}
	}

	return slices.DeleteFunc(
		[][]unsafe.Pointer{generated, supplied},
		func(g []unsafe.Pointer) bool {
			return len(g) == 0
		},
	)
}

// defaultGroups splits each group by which columns with a default its entities
// leave zero. The insert leaves those to the database, and a conflict's update
// writes what the rows hold there instead, so each statement holds rows that
// leave the same columns zero, and its update writes their zero. A database
// without DEFAULT in a VALUES list needs the same split, since each statement
// leaves those columns out.
func defaultGroups(model *meta.Model, groups [][]unsafe.Pointer) [][]unsafe.Pointer {
	var defaulted []*meta.Field

	for _, f := range model.Writable() {
		if f.Default {
			defaulted = append(defaulted, f)
		}
	}

	if len(defaulted) == 0 {
		return groups
	}

	var out [][]unsafe.Pointer

	pattern := make([]byte, len(defaulted))

	for _, group := range groups {
		index := map[string]int{}
		first := len(out)

		for _, e := range group {
			for i, f := range defaulted {
				pattern[i] = '0'

				if isZeroValue(f.Value(e)) {
					pattern[i] = '1'
				}
			}

			i, ok := index[string(pattern)]
			if !ok {
				i = len(out) - first
				index[string(pattern)] = i

				out = append(out, nil)
			}

			out[first+i] = append(out[first+i], e)
		}
	}

	return out
}

// withoutZeroDefaults returns columns without those that have a default the
// entity leaves zero, which the database then fills, as Insert leaves them out.
func withoutZeroDefaults(columns []*meta.Field, entity unsafe.Pointer) []*meta.Field {
	return slices.DeleteFunc(slices.Clone(columns), func(f *meta.Field) bool {
		return f.Default && isZeroValue(f.Value(entity))
	})
}

func insertColumns(model *meta.Model, generated bool) []*meta.Field {
	if !generated {
		return model.Writable()
	}

	return slices.DeleteFunc(
		slices.Clone(model.Writable()),
		func(f *meta.Field) bool { return f.Generated },
	)
}

// insertRows builds a multi-row INSERT of batch into columns.
func insertRows(model *meta.Model, batch []unsafe.Pointer, columns []*meta.Field) *qb.Insert {
	stmt := &qb.Insert{
		Table:   model.Table,
		Columns: make([]string, len(columns)),
		Rows:    make([][]qb.Expr, len(batch)),
	}

	for i, f := range columns {
		stmt.Columns[i] = f.Column
	}

	values := newRowBlock(len(batch), len(columns))

	for i, e := range batch {
		stmt.Rows[i] = values.row(i, columns, e)
	}

	if len(columns) == 0 {
		stmt.Rows = nil // a row of only defaults is DEFAULT VALUES
	}

	return stmt
}

func (s *state) insertBatch(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	batch []unsafe.Pointer,
	columns []*meta.Field,
	conflict *Conflict,
	generated bool,
	step int64,
) (int64, error) {
	if conflict != nil {
		// The rows of a batch leave the same columns to their defaults, so the
		// first one's values there are every row's.
		clause, err := conflict.clause(
			model,
			s.settings.timestamp(),
			batch[0],
			nil,
		)
		if err != nil {
			return 0, err
		}

		if err := s.guardSet(ctx, model, clause); err != nil {
			return 0, err
		}

		return runShared(ctx, s, to, batch, len(columns), func(rows []unsafe.Pointer) qb.Statement {
			stmt := insertRows(model, rows, columns)
			stmt.Conflict = clause

			return stmt
		})
	}

	stmt := insertRows(model, batch, columns)

	if !generated {
		return s.runOn(ctx, to, stmt)
	}

	key := model.Key()

	keys, err := s.insertKeys(ctx, to, stmt, key, step)
	if err != nil {
		return 0, err
	}

	for i, e := range batch {
		if err := assignKey(key, e, keys[i]); err != nil {
			return 0, err
		}
	}

	return int64(len(batch)), nil
}

// InsertFrom inserts the rows of a projection, and returns how many. The
// projection's mappings name the columns. Automatic timestamps, the initial
// version, and the discriminator are filled when their mapping is omitted. A
// key made in Go with GenerateKey must be mapped, since one statement inserts
// every row; left out, InsertFrom returns an error and sends nothing.
//
//	db.Archive.InsertFrom(ctx, ant.Project[Archive](db.Posts.Where(old),
//		ant.Into(&Archives.Title, &Posts.Title)))
//
// WithConflict skips or updates the rows a unique constraint already holds, as
// in one INSERT ... SELECT ... ON CONFLICT, which no concurrent insert can race
// into a unique violation. Its update overwrites only the columns the mappings
// name, sets UpdatedAt and moves the version on. SQL Server has no such clause,
// so there WithConflict returns ErrUnsupported. BatchSize has no effect, since
// InsertFrom runs one statement.
func (t *Table[T]) InsertFrom[Ctx context.Context](
	ctx Ctx,
	rows *Projection[T],
	options ...InsertOption,
) (int64, error) {
	model, err := t.model()
	if err != nil {
		return 0, err
	}

	return t.state.insertFrom(ctx, model, &rows.builder, rows.columns, options)
}

func (s *state) insertFrom(
	ctx context.Context,
	model *meta.Model,
	from *builder,
	rows []qb.Selected,
	options []InsertOption,
) (int64, error) {
	var o insertOptions

	for _, option := range options {
		option(&o)
	}

	if o.conflict != nil && o.conflict.err != nil {
		return 0, o.conflict.err
	}

	if err := from.ready(); err != nil {
		return 0, err
	}

	if len(rows) == 0 {
		return 0, ErrNoColumns
	}

	stmt := &qb.Insert{Table: model.Table}

	for _, c := range rows {
		stmt.Columns = append(stmt.Columns, c.Alias)
	}

	if err := assignedTwice(model, "mappings", stmt.Columns); err != nil {
		return 0, err
	}

	if err := keyMapped(model, stmt.Columns); err != nil {
		return 0, err
	}

	now := s.settings.timestamp()

	if o.conflict != nil {
		clause, err := o.conflict.clause(model, now, nil, stmt.Columns)
		if err != nil {
			return 0, err
		}

		if err := validateSet(ctx, model, o.conflict.set); err != nil {
			return 0, err
		}

		if err := s.guardSet(ctx, model, clause); err != nil {
			return 0, err
		}

		stmt.Conflict = clause
	}

	columns := slices.Clone(rows)

	for i, c := range columns {
		if f := model.Column(c.Alias); f != nil {
			columns[i].Value = caseInto(f, c.Value)
			columns[i].Whole = isInteger(valuer.Held(f.Type)) && fractional(c.Value)
		}
	}

	for _, field := range maintainedInsert(model, stmt.Columns, now) {
		stmt.Columns = append(stmt.Columns, field.Column)
		columns = append(columns, qb.Selected{Value: field.Value, Alias: field.Column})
	}

	stmt.From = from.statement(columns)

	return s.run(ctx, stmt)
}

// FirstOrCreate returns the first row that meets conds, or inserts e and returns
// it. If another writer inserts a matching row first and a unique constraint
// stops this insert, it returns that row. In a transaction, on a database with
// row locks, it reads that row with a lock, since the transaction's snapshot may
// not show it, and the row stays locked until the transaction ends: with FOR
// UPDATE on PostgreSQL, ready to change, and with a shared lock on MySQL and
// MariaDB. There, two transactions that lost the same race and then both change
// the row deadlock, and one gets an error IsRetryable accepts. MariaDB's
// snapshot isolation gives such an error to every transaction that loses the
// race, so run it with Attempts. Its reads go to the primary, never to a
// replica, which may not hold the row yet. The bool reports whether e was
// created.
func (t *Table[T]) FirstOrCreate[Ctx context.Context](
	ctx Ctx,
	e *T,
	conds ...Cond,
) (*T, bool, error) {
	if e == nil {
		return nil, false, ErrNilEntity
	}

	t = t.in(ctx)
	primary := OnPrimary(ctx)

	q := t.query().Where(conds...)

	found, err := q.First(primary)
	if err == nil {
		return found, false, nil
	}

	if !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}

	created := error(nil)

	if t.state.tx != nil {
		created = t.state.savepoint(primary, func() error { return t.Insert(primary, e) })
	} else {
		created = t.Insert(primary, e)
	}

	if created == nil {
		return e, true, nil
	}

	if !IsUniqueViolation(created) {
		return nil, false, created
	}

	// In a transaction, the row that stopped the insert may have committed after
	// the transaction's snapshot, which a plain read at MySQL's REPEATABLE READ
	// does not see. A locking read sees the newest row. It locks for update, as
	// the caller usually changes the row next, except where the failed insert
	// already left a shared lock on it: every transaction that lost this race
	// holds one there, so to ask for more deadlocks them all but one, though
	// most only read the row (#379).
	if t.state.tx != nil && dialect.Supports(t.state.dialect, dialect.RowLocks) {
		if dialect.SyntaxOf(t.state.dialect).DuplicateHoldsShare {
			q = q.ForShare()
		} else {
			q = q.ForUpdate()
		}
	}

	// A row that is still not there, as when the conflict was on another
	// unique column, leaves the insert's error. Any other failure of the read
	// is its own, such as a deadlock that a retry can get past.
	found, err = q.First(primary)
	if errors.Is(err, ErrNotFound) {
		return nil, false, created
	}

	if err != nil {
		return nil, false, err
	}

	return found, false, nil
}

// FirstOrNew returns the first row that meets conds, or e, not saved. The bool
// reports whether a row was found. Since the row is to be saved next, it is read
// from the primary, never from a replica, which may not hold it yet.
func (t *Table[T]) FirstOrNew[Ctx context.Context](ctx Ctx, e *T, conds ...Cond) (*T, bool, error) {
	found, err := t.query().Where(conds...).First(OnPrimary(ctx))

	switch {
	case err == nil:
		return found, true, nil
	case errors.Is(err, ErrNotFound):
		return e, false, nil
	}

	return nil, false, err
}

// UpdateMany writes the named columns of each entity to its own row, all or none,
// and returns how many rows changed, which on MySQL and MariaDB
// leaves out a row that already held the values, as Update does. On PostgreSQL and
// SQLite up to 200 rows share a statement. Use it for values that differ per row. Tracked entities keep their snapshots, so prefer SaveChanges for them.
// As a bulk Update does, it moves the version on, sets UpdatedAt unless a field
// names it, and skips rows the model's filters leave out, such as soft-deleted
// ones. The entities themselves are not changed.
//
// Every entity is checked before any is written: the rules of the named columns,
// then its Validate method, which sees the whole entity, so give it whole ones or
// skip the checks with WithoutValidation. One bad entity stops them all.
func (t *Table[T]) UpdateMany[Ctx context.Context](
	ctx Ctx,
	entities []*T,
	fields ...FieldRef,
) (int64, error) {
	model, field, err := t.keyed()
	if err != nil {
		return 0, err
	}

	return t.state.updateMany(ctx, model, field, addresses(entities), fields)
}

func (s *state) updateMany(
	ctx context.Context,
	model *meta.Model,
	field *meta.Field,
	entities []unsafe.Pointer,
	fields []FieldRef,
) (int64, error) {
	if len(fields) == 0 {
		return 0, fmt.Errorf(
			"%w: name the fields to write, as UpdateMany(ctx, rows, &...Name), or write them all with Update(ctx, rows...)",
			ErrNoAssignment,
		)
	}

	columns, named := make([]string, 0, len(fields)), make([]*meta.Field, 0, len(fields))

	for _, ref := range fields {
		if err := ref.fault(); err != nil {
			return 0, err
		}

		if ref.model != model {
			return 0, wrongField(ref.field, ref.model, model)
		}

		columns, named = append(columns, ref.field.Column), append(named, ref.field)
	}

	if err := managedColumns(model, columns, nil); err != nil {
		return 0, err
	}

	if err := assignedTwice(model, "assignments", columns); err != nil {
		return 0, err
	}

	if slices.Contains(entities, nil) {
		return 0, ErrNilEntity
	}

	if err := validateMany(ctx, s, model, entities, named, false); err != nil {
		return 0, err
	}

	var kept []qb.Assignment

	if f := model.Updated; f != nil && !slices.Contains(columns, f.Column) {
		kept = append(kept, qb.Assignment{
			Column: f.Column,
			Value:  qb.Param{Value: timeValue(f, s.settings.timestamp()).Interface()},
		})
	}

	if model.Version != nil {
		kept = append(kept, nextVersion(model))
	}

	filters := modelFilters(source{model: model}, nil)

	// Without a transaction, rows before a failure must stay, so each goes alone.
	together := 1

	if s.settings.autoTx && !uniqueAmong(model, named) {
		together = sharedLimit(s.dialect, model, named)
	}

	var (
		total  int64
		shared bool
	)

	write := func(to exec.Executor) error {
		total, shared = 0, false

		for rest := entities; len(rest) > 0; {
			batch := rest[:distinctRows(field, rest, together)]
			rest = rest[len(batch):]

			if len(batch) > 1 {
				shared = true

				bound := len(model.Keys) + len(named)

				n, err := runShared(
					ctx,
					s,
					to,
					batch,
					bound,
					func(rows []unsafe.Pointer) qb.Statement {
						stmt := sharedUpdate(
							model,
							named,
							len(rows),
							func(i int, f *meta.Field, _ bool) reflect.Value {
								return f.Value(rows[i])
							},
						)
						stmt.Set = append(stmt.Set, kept...)
						stmt.Where = append(stmt.Where, filters...)
						stmt.Keys = model.KeyColumns()

						return stmt
					},
				)
				if err != nil {
					return err
				}

				total += n

				continue
			}

			entity := batch[0]
			stmt := &qb.Update{
				Table: model.Table,
				Where: keyEquals(model, field, field.Value(entity).Interface()),
				Keys:  model.KeyColumns(),
			}

			for _, f := range named {
				stmt.Set = append(stmt.Set, qb.Assignment{
					Column: f.Column,
					Value:  fieldParam(f, f.Value(entity).Interface()),
				})
			}

			stmt.Set = append(stmt.Set, kept...)
			stmt.Where = append(stmt.Where, filters...)

			n, err := s.runOn(ctx, to, stmt)
			if err != nil {
				return err
			}

			total += n
		}

		return nil
	}

	var err error

	if len(entities) > 1 {
		one := distinctRows(field, entities, together) == len(entities)
		err = s.transactOne(ctx, one, write)
	} else {
		err = s.transact(ctx, false, write)
	}

	if shared && refusedForItsTrigger(err) {
		if s.wholly(ctx) {
			return 0, refusedInWhole(model, err)
		}

		together = 1
		err = s.transact(ctx, len(entities) > 1, write)
	}

	if err != nil {
		return 0, err
	}

	return total, nil
}

// distinctRows returns how many entities at the start of rest, one or up to limit,
// are sure to be different rows. One UPDATE writes a row once, with values it picks,
// where one statement each leaves those of the last.
func distinctRows(key *meta.Field, rest []unsafe.Pointer, limit int) int {
	limit = min(limit, len(rest))
	if limit <= 1 {
		return 1
	}

	seen := make(map[any]bool, limit)

	for i, e := range rest[:limit] {
		k, ok := rowKey(key.Value(e))
		if !ok || seen[k] {
			return max(i, 1)
		}

		seen[k] = true
	}

	return limit
}

// rowKey returns what tells the row of a key from others, and false for a key
// that may name the same row as one that differs in Go. A database can compare
// text without regard to case, spaces or punctuation, as citext and a uuid column
// do, so keys that differ in no more than that get the same answer.
func rowKey(v reflect.Value) (any, bool) {
	stored, err := valuer.Of(v.Interface())
	if err != nil {
		return nil, false // the statement that binds it tells
	}

	v = reflect.ValueOf(stored)
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	switch {
	case v.CanInt():
		return v.Int(), true
	case v.CanUint():
		return v.Uint(), true
	case v.Kind() == reflect.String:
		return plainText(v.String())
	case v.Kind() == reflect.Array && v.Type().Elem().Kind() == reflect.Uint8:
		return v.Interface(), true
	}

	return nil, false
}

// plainText returns the letters and digits of s in lower case, and false if s has
// characters beyond ASCII, which a collation may take for others.
func plainText(s string) (string, bool) {
	out := make([]byte, 0, len(s))

	for i := range len(s) {
		switch c := s[i]; {
		case c >= utf8.RuneSelf:
			return "", false
		case 'A' <= c && c <= 'Z':
			out = append(out, c-'A'+'a')
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9':
			out = append(out, c)
		}
	}

	return string(out), true
}

// Truncate removes every row, faster than Delete. On PostgreSQL, MySQL, MariaDB,
// and SQL Server, it runs TRUNCATE TABLE and cannot be used on a table that
// others refer to unless they are empty too. On SQLite, it runs DELETE FROM:
// foreign keys with ON DELETE CASCADE or SET NULL quietly delete or null child
// rows instead of refusing, and AUTOINCREMENT is not reset (like PostgreSQL,
// unlike MySQL and SQL Server). It stops tracking nothing, so call ClearTracked
// if the context holds these rows.
//
// On MySQL and MariaDB it commits the transaction it runs in, even if it fails, so
// neither a Tx nor AllOrNothing can take back what came before it.
func (t *Table[T]) Truncate[Ctx context.Context](ctx Ctx) error {
	model, err := t.model()
	if err != nil {
		return err
	}

	return t.state.truncate(ctx, model.Table)
}

func (s *state) truncate(ctx context.Context, table *qb.TableRef) error {
	name := s.dialect.Quote(table.Name)

	if table.Schema != "" {
		name = s.dialect.Quote(table.Schema) + "." + name
	}

	err := s.asGiven(ctx, func(to exec.Executor) error {
		_, err := to.ExecContext(
			s.withTable(ctx, table),
			dialect.SyntaxOf(s.dialect).TruncateCommand()+name,
		)

		return err
	})
	if err == nil {
		s.wrote(ctx)
	}

	return err
}

// Clone returns a copy of entity with its key and relations cleared, ready to be
// inserted as a new row. A key the database assigns or ant.GenerateKey fills is
// cleared, so the insert makes a new one; a key the application sets itself,
// such as a country code, is kept: it is the copy's own key to insert under.
// The version and the CreatedAt and UpdatedAt stamps are cleared too, so the
// insert stamps the copy as the new row it is, instead of letting it claim
// the old row's version and age.
func Clone[T any](entity *T) *T {
	model := configure[T]()
	out := new(T)
	*out = *entity

	if key := model.Key(); key != nil && (key.Generated || key.Generator != nil) {
		key.Value(unsafe.Pointer(out)).SetZero()
	}

	for _, f := range [...]*meta.Field{model.Version, model.Created, model.Updated} {
		if f != nil {
			f.Value(unsafe.Pointer(out)).SetZero()
		}
	}

	for _, r := range model.Relations {
		reflectZero(r, unsafe.Pointer(out))
	}

	return out
}

// conflictNames names the row an upsert conflicted on by its conflict columns,
// as `slug "a"`, when the entity has no key to name it by. It is empty when the
// entity has a key, or when the conflict has no columns to name.
func conflictNames(model *meta.Model, conflict *Conflict, e unsafe.Pointer) string {
	for _, f := range model.Keys {
		if !isZeroValue(f.Value(e)) {
			return ""
		}
	}

	parts := make([]string, 0, len(conflict.columns))

	for _, name := range conflict.columns {
		f := model.Column(name)
		if f == nil {
			return ""
		}

		if f.Sensitive {
			parts = append(parts, name+" [redacted]")

			continue
		}

		value := f.Value(e)
		for value.Kind() == reflect.Pointer && !value.IsNil() {
			value = value.Elem()
		}

		switch {
		case value.Kind() == reflect.Pointer:
			parts = append(parts, name+" NULL")
		case value.Kind() == reflect.String:
			parts = append(parts, fmt.Sprintf("%s %q", name, value.String()))
		default:
			parts = append(parts, fmt.Sprintf("%s %v", name, value.Interface()))
		}
	}

	return strings.Join(parts, ", ")
}
