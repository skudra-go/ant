package ant

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"slices"
	"strings"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/track"
	"github.com/skudra-go/ant/qb"
)

// Lazy is the constraint of a type parameter that Go infers by itself, because only
// one type meets it. Never write it out: db.Users.AllRows() is the whole call.
//
// It is there for the time a build takes. Go compiles a method of Table again for each
// model, in every package that names the struct of tables, called or not. A method with
// a type parameter of its own is compiled only by a package that calls it, so each
// method of Table has one. Where a method takes arguments, the type parameter is the
// type of one of them, as in Where[C Cond](c ...C), which takes conditions and nothing
// else. Lazy is for the methods that take none. See https://antorm.dev/reference/lazy-methods
type Lazy interface{ struct{} }

// Table is a typed entry point to one model. Declare Table fields on a struct
// that embeds Context, and Open populates them.
//
// Its methods have a type parameter that Go infers in a call, which keeps builds fast:
// Lazy says how. So a Table doesn't implement an interface with those methods, and the
// Query that its Query method starts does. A method used as a value needs its type
// argument: db.Users.All[context.Context].
type Table[T any] struct {
	state *state
}

// in returns t as a table of the transaction ctx binds its context to, or t,
// for a write whose tracking that transaction's end settles (#146).
func (t *Table[T]) in[_ Lazy](ctx context.Context) *Table[T] {
	if j := t.state.joined(ctx); j != t.state {
		return &Table[T]{state: j}
	}

	return t
}

func (t *Table[T]) parts() (entity any, at **state) { return (*T)(nil), &t.state }

// query starts a query of the table. It is small enough to be inlined, which keeps
// the query that every other one starts from off the heap: TestAllocationBudgets
// fails if it grows.
func (t *Table[T]) query[_ Lazy]() *Query[T] {
	return &Query[T]{untyped{state: t.state, sources: []source{t.source()}}}
}

// core is query for a method that runs the query rather than returns it. Naming Query
// would have a package that only calls All compile the methods of Query for T too.
func (t *Table[T]) core[_ Lazy]() *untyped {
	return &untyped{state: t.state, sources: []source{t.source()}}
}

// source is not inlined, as query would then cost too much to be.
//
//go:noinline
func (t *Table[T]) source[_ Lazy]() source { return sourceOf[T](t.state) }

// WithDeleted starts a query that includes soft-deleted rows.
func (t *Table[T]) WithDeleted[L Lazy](_ ...L) *Query[T] { return t.query().WithDeleted() }

// OnlyDeleted starts a query for soft-deleted rows.
func (t *Table[T]) OnlyDeleted[L Lazy](_ ...L) *Query[T] { return t.query().OnlyDeleted() }

// IgnoreFilters starts a query with the named global filters off.
func (t *Table[T]) IgnoreFilters[S string](names ...S) *Query[T] {
	return t.query().IgnoreFilters(any(names).([]string)...)
}

// Scope starts a query from reusable logic. See Query.Scope.
func (t *Table[T]) Scope[Q Query[T]](scopes ...func(*Q) *Q) *Query[T] {
	return t.query().Scope(any(scopes).([]func(*Query[T]) *Query[T])...)
}

// Query starts a query with nothing added yet.
func (t *Table[T]) Query[L Lazy](_ ...L) *Query[T] { return t.query() }

// model returns T's metadata, or the error that stops T from being used.
func (t *Table[T]) model[_ Lazy]() (*meta.Model, error) {
	model := configure[T]()

	if t.state == nil {
		return nil, ErrNotOpen
	}

	return model, model.Err()
}

// keyed returns T's metadata and primary key.
func (t *Table[T]) keyed[_ Lazy]() (*meta.Model, *meta.Field, error) {
	model, err := t.model()
	if err != nil {
		return nil, nil, err
	}

	key := model.Key()
	if key == nil {
		return nil, nil, noKey(model)
	}

	return model, key, nil
}

// checkKey requires K to be the key's type, or an integer for an integer key,
// so an untyped constant works with an int64 key. The error names the function
// called, the key field of model, both types, and the type to pass.
func checkKey[K any](model *meta.Model, key *meta.Field) error {
	k := reflect.TypeFor[K]()
	if k == key.Type || k.Kind() == key.Type.Kind() && k.ConvertibleTo(key.Type) ||
		meta.IsInteger(k) && meta.IsInteger(key.Type) {
		return nil
	}

	call := calledName()
	if call != "" {
		call += " "
	}

	return fmt.Errorf(
		"%w: %sgot a key of type %s, and %s.%s is %s; pass a key of type %s",
		ErrKeyType,
		call,
		k,
		model.Type.Name(),
		key.Short,
		key.Type,
		key.Type,
	)
}

// keyParts is the error for FindKey given n parts for a key of another number
// of columns. It names the model's key columns, in the order FindKey takes them.
func keyParts(model *meta.Model, n int) error {
	keys := make([]string, len(model.Keys))

	for i, f := range model.Keys {
		keys[i] = f.Short
	}

	fix := "pass one part per key column, in key order: " + strings.Join(keys, ", ")

	if len(keys) == 0 {
		fix = "give " + model.Type.Name() + " a primary key"
	}

	return fmt.Errorf(
		"%w: Table.FindKey got %d %s, and %s has %d key %s; %s",
		ErrKeyType,
		n,
		plural(n, "part", "parts"),
		model.Type.Name(),
		len(keys),
		plural(len(keys), "column", "columns"),
		fix,
	)
}

// plural is one for a count of 1, and many for any other count.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}

func keyEquals(model *meta.Model, key *meta.Field, v any) []qb.Cond {
	return []qb.Cond{qb.CompareValue(model.ColumnOf(key), qb.OpEq, keyValue(key, v))}
}

// Insert writes entities and the new entities related to them, parents first,
// in one transaction, so either all are saved or none are. Generated keys and
// foreign keys are filled in. A zero value in a generated key means the database
// assigns it, and every other field is written as it is, zero or not. A related
// entity that already has a generated key is linked, not inserted.
func (t *Table[T]) Insert[Ctx context.Context](ctx Ctx, entities ...*T) error {
	return t.insert(ctx, entities, true)
}

// InsertOnly writes entities and ignores their relation fields.
func (t *Table[T]) InsertOnly[Ctx context.Context](ctx Ctx, entities ...*T) error {
	return t.insert(ctx, entities, false)
}

func (t *Table[T]) insert[_ Lazy](ctx context.Context, entities []*T, related bool) error {
	model, err := t.model()
	if err != nil {
		return err
	}

	return t.in(ctx).state.insert(ctx, model, addresses(entities), related)
}

// insert writes entities of model, given by their addresses.
func (s *state) insert(
	ctx context.Context,
	model *meta.Model,
	entities []unsafe.Pointer,
	related bool,
) error {
	ctx, release, err := s.claim(ctx, s.touchesTracker())
	if err != nil {
		return err
	}

	defer release()

	// Again, with each changed row alone, if their one UPDATE missed a row or a
	// trigger refused it.
	for again := false; ; again = true {
		u := newUnit(s)
		u.alone, u.resumed = again, again

		for _, e := range entities {
			if e == nil {
				return ErrNilEntity
			}

			if err := u.insert(model, e, related); err != nil {
				return err
			}
		}

		if err := u.run(ctx); !u.clashed(err) {
			return err
		}
	}
}

// Update writes every column of each entity to the row with its key, in one
// transaction, or returns ErrNotFound if a row is not there.
//
//	user := &User{ID: id, Name: in.Name, Email: in.Email, Age: in.Age}
//	err := db.Users.Update(ctx, user)
//
// It writes the zero values too, so a field left out of the entity is cleared in the
// row. That suits a PUT, or an entity read whole and edited. To change some columns,
// as a PATCH does, use Where and Query.Update, or a Session and SaveChanges, which
// write only those.
//
// UpdatedAt is set, and these keep what the row has: CreatedAt, the fields an update
// never writes, and a WriteOnly field that is zero, since no read fills it. An entity
// that does not hold its CreatedAt or version gets them from the row. Relation fields
// are ignored, so set the foreign key itself.
//
// An entity that carries a version is checked against the row's, and a stale one
// returns ErrConcurrency. Soft-deleted rows, and those the model's other filters leave
// out, are not found. Rules, hooks and observers run as they do for SaveChanges.
func (t *Table[T]) Update[Ctx context.Context](ctx Ctx, entities ...*T) error {
	model, err := t.model()
	if err != nil {
		return err
	}

	if len(model.Keys) == 0 {
		return noKey(model)
	}

	return t.in(ctx).state.update(ctx, model, addresses(entities))
}

// update writes every column of entities of model, given by their addresses.
func (s *state) update(ctx context.Context, model *meta.Model, entities []unsafe.Pointer) error {
	ctx, release, err := s.claim(ctx, s.touchesTracker())
	if err != nil {
		return err
	}

	defer release()

	u := newUnit(s)

	for _, e := range entities {
		if e == nil {
			return ErrNilEntity
		}

		if err := unsetKey(model, e); err != nil {
			return err
		}

		if err := u.whole(model, e); err != nil {
			return err
		}
	}

	return u.run(ctx)
}

// unsetKey refuses an update of an entity whose generated key is zero, which no row
// has: the key was not copied into it. A zero the application may have chosen is
// looked for as any key is.
func unsetKey(model *meta.Model, entity unsafe.Pointer) error {
	if len(model.Keys) != 1 {
		return nil
	}

	f := model.Keys[0]

	if !isZeroValue(f.Value(entity)) ||
		(!f.Generated && f.Generator == nil && meta.IsInteger(f.Type)) {
		return nil
	}

	return fmt.Errorf(
		"%w: %s.%s is not set, and Update finds the row by it: set it first, or use Insert for a new row",
		ErrZeroKey,
		model.Type.Name(),
		f.Short,
	)
}

// Find returns the entity with the given primary key, or ErrNotFound. A tracked
// entity is returned without a query, with any unsaved changes, unless it was
// tracked before a bulk delete of its model: Delete, ForceDelete,
// DeleteReturning, Prune or a Merge that deletes. Then Find reads the row, and
// returns the tracked entity if it is still there.
func (t *Table[T]) Find[K comparable](ctx context.Context, key K) (*T, error) {
	model, field, err := t.keyed()
	if err != nil {
		return nil, err
	}

	if err := checkKey[K](model, field); err != nil {
		return nil, err
	}

	ctx, release, err := t.state.claim(ctx, t.state.settings.tracking)
	if err != nil {
		return nil, err
	}

	defer release()

	if t.state.settings.tracking && len(model.Filters) == 0 {
		if v, ok := field.KeyValue(key); ok {
			if e := t.state.tracker.Current(model, v); e != nil && e.State != track.Deleted {
				return (*T)(e.Entity), nil
			}
		}
	}

	found, err := t.core().find(ctx, field, key)

	return (*T)(found), err
}

// FindKey returns the entity with a composite primary key, given its parts in
// key order, or ErrNotFound.
func (t *Table[T]) FindKey[Ctx context.Context](ctx Ctx, parts ...any) (*T, error) {
	model, err := t.model()
	if err != nil {
		return nil, err
	}

	found, err := t.core().findKey(ctx, model, parts)

	return (*T)(found), err
}

func (q *untyped) findKey(
	ctx context.Context,
	model *meta.Model,
	parts []any,
) (unsafe.Pointer, error) {
	if len(model.Keys) == 0 || len(parts) != len(model.Keys) {
		return nil, keyParts(model, len(parts))
	}

	for i, f := range model.Keys {
		q.where = append(q.where, keyEquals(model, f, parts[i])...)
	}

	if err := q.readyToRead(); err != nil {
		return nil, err
	}

	found, err := q.first(ctx, nil, nil)
	if errors.Is(err, ErrNotFound) {
		// One part is the key itself, as Find prints it.
		if len(parts) == 1 {
			return nil, notFound(model, parts[0])
		}

		return nil, notFound(model, slices.Clone(parts))
	}

	return found, err
}

// DeleteByID removes the entity with the given primary key, and stops tracking
// it, or returns ErrNotFound. Like bulk Delete, it runs no model hooks and does
// not invoke SaveInterceptor or Observer callbacks.
func (t *Table[T]) DeleteByID[K comparable](ctx context.Context, key K) error {
	model, field, err := t.keyed()
	if err != nil {
		return err
	}

	if err := checkKey[K](model, field); err != nil {
		return err
	}

	ctx, release, err := t.state.claim(ctx, t.state.touchesTracker())
	if err != nil {
		return err
	}

	defer release()

	q := t.core()
	q.where = keyEquals(model, field, key)
	q.filtered = true

	// Delete would mark every tracked row of the model as maybe deleted, where
	// this one names the row it deletes.
	n, err := q.deleteRows(ctx, false)
	if err != nil {
		return err
	}

	if n == 0 {
		return notFound(model, key)
	}

	if v, ok := field.KeyValue(key); ok {
		t.state.record(ctx, t.state.tracker.ForgetRow(model, v))
	}

	return nil
}

// pruneBatch caps the rows one Prune statement removes.
const pruneBatch = 1000

// Prune removes rows that meet conds for good, soft-deleted or not, in batches, so
// that clearing out old rows does not hold one long transaction. It returns how
// many went, and stops at the first error.
func (t *Table[T]) Prune[Ctx context.Context](ctx Ctx, conds ...Cond) (int64, error) {
	q := t.WithDeleted().Where(conds...).Limit(pruneBatch)

	var total int64

	for {
		n, err := q.ForceDelete(ctx)

		total += n

		if err != nil || n < pruneBatch {
			return total, err
		}
	}
}

// Reload overwrites the columns of e with the stored row, found by e's primary
// key, or returns ErrNotFound. Relations are left alone. The row is read from the
// primary, never from a replica, which may still hold the older row.
func (t *Table[T]) Reload[Ctx context.Context](ctx Ctx, e *T) error {
	model, err := t.model()
	if err != nil {
		return err
	}

	if len(model.Keys) == 0 {
		return noKey(model)
	}

	if e == nil {
		return ErrNilEntity
	}

	q := t.core()
	q.ignored = []string{meta.SoftDeleteFilter}

	return q.reload(ctx, model, unsafe.Pointer(e))
}

// reload reads the row of e, an entity of model, over it. The query is one with
// nothing added but the rows it may see.
func (q *untyped) reload(ctx context.Context, model *meta.Model, e unsafe.Pointer) error {
	s := q.state

	ctx, release, err := s.claim(ctx, s.touchesTracker())
	if err != nil {
		return err
	}

	defer release()

	q.where = keyConditions(model, e)

	rows, err := s.query(OnPrimary(ctx), q.statement(q.selection()))
	if err != nil {
		return err
	}

	entry := s.tracker.Get(e)

	// The row is read into a value of its own and copied over, so that a
	// Scanner that fills the map, slice, or pointee e holds leaves before as it
	// was.
	read := newEntity(model)
	if err := readInto(rows, model.Type, read, s.models); err != nil {
		if errors.Is(err, ErrNotFound) {
			return notFoundRow(model, e)
		}

		return err
	}

	before := copyEntity(model, e)

	for _, f := range q.columns() {
		f.Value(e).Set(f.Value(read))
	}

	if entry != nil {
		// In a transaction, a rollback takes the read back with the rows it
		// read: the values, and the state and snapshot.
		s.record(ctx, s.tracker.Reloaded(entry, before))
	}

	return nil
}

// Where starts a query with conditions.
func (t *Table[T]) Where[C Cond](c ...C) *Query[T] { return t.query().Where(any(c).([]Cond)...) }

// AllRows starts a query whose Update or Delete affects every row the model's
// filters let it see.
func (t *Table[T]) AllRows[L Lazy](_ ...L) *Query[T] { return t.query().AllRows() }

// Unfiltered is AllRows. It never lifted the model's filters.
//
// Deprecated: Use AllRows, or IgnoreFilters to lift the model's filters.
func (t *Table[T]) Unfiltered[L Lazy](_ ...L) *Query[T] { return t.query().AllRows() }

// OrderBy starts a query ordered by field, ascending.
func (t *Table[T]) OrderBy[V any](field *V) *Query[T] { return t.query().OrderBy(field) }

// OrderByDesc starts a query ordered by field, descending.
func (t *Table[T]) OrderByDesc[V any](
	field *V,
) *Query[T] {
	return t.query().OrderByDesc(field)
}

// Order starts a query ordered by terms from Asc and Desc.
func (t *Table[T]) Order[S Sort](terms ...S) *Query[T] {
	return t.query().Order(any(terms).([]Sort)...)
}

// GroupByExpr starts a query grouped by an expression.
func (t *Table[T]) GroupByExpr[V any](e Expr[V]) *Grouped { return t.query().GroupByExpr(e) }

// Limit starts a query capped at n rows.
func (t *Table[T]) Limit[N int](n N) *Query[T] { return t.query().Limit(int(n)) }

// Offset starts a query that skips n rows.
func (t *Table[T]) Offset[N int](n N) *Query[T] { return t.query().Offset(int(n)) }

// Include starts a query that loads a one-to-many relation. See Query.Include.
func (t *Table[T]) Include[R any](rel *[]R, shape ...func(*Query[R]) *Query[R]) *Query[T] {
	return t.query().Include(rel, shape...)
}

// IncludeOne starts a query that loads a many-to-one or one-to-one relation.
func (t *Table[T]) IncludeOne[R any](rel **R, shape ...func(*Query[R]) *Query[R]) *Query[T] {
	return t.query().IncludeOne(rel, shape...)
}

// IncludeJoined starts a query that reads a relation in the same statement. See
// Query.IncludeJoined.
func (t *Table[T]) IncludeJoined[R any](rel **R) *Query[T] { return t.query().IncludeJoined(rel) }

// Join starts a query joined through a relation. See Query.Join.
func (t *Table[T]) Join[J any](rel **J) *Join2[T, J] { return t.query().Join(rel) }

// JoinMany starts a query joined through a one-to-many relation.
func (t *Table[T]) JoinMany[J any](rel *[]J) *Join2[T, J] { return t.query().JoinMany(rel) }

// LeftJoin starts a query left-joined through a relation.
func (t *Table[T]) LeftJoin[J any](rel **J) *Join2[T, J] { return t.query().LeftJoin(rel) }

// LeftJoinMany starts a query left-joined through a one-to-many relation.
func (t *Table[T]) LeftJoinMany[J any](rel *[]J) *Join2[T, J] { return t.query().LeftJoinMany(rel) }

// JoinOn starts a query joined on conditions.
func (t *Table[T]) JoinOn[J any](on ...Cond) *Join2[T, J] {
	return joinWith[T, J](t.query(), qb.InnerJoin, on)
}

// LeftJoinOn starts a query left-joined on conditions.
func (t *Table[T]) LeftJoinOn[J any](on ...Cond) *Join2[T, J] {
	return joinWith[T, J](t.query(), qb.LeftJoin, on)
}

// RightJoinOn starts a query right-joined on conditions.
func (t *Table[T]) RightJoinOn[J any](on ...Cond) *Join2[T, J] {
	return joinWith[T, J](t.query(), qb.RightJoin, on)
}

// FullJoinOn starts a query fully joined on conditions.
func (t *Table[T]) FullJoinOn[J any](on ...Cond) *Join2[T, J] {
	return joinWith[T, J](t.query(), qb.FullJoin, on)
}

// CrossJoin starts a query that pairs every row with every row of J.
func (t *Table[T]) CrossJoin[J any]() *Join2[T, J] {
	return joinWith[T, J](t.query(), qb.CrossJoin, nil)
}

// NoTracking starts a query whose results are not tracked.
func (t *Table[T]) NoTracking[L Lazy](_ ...L) *Query[T] { return t.query().NoTracking() }

// Count returns the number of rows.
func (t *Table[T]) Count[Ctx context.Context](ctx Ctx) (int64, error) {
	return t.core().count(ctx)
}

// Exists reports whether the table has any rows.
func (t *Table[T]) Exists[Ctx context.Context](ctx Ctx) (bool, error) {
	return t.core().exists(ctx)
}

// GroupBy starts a query grouped by a column. See Query.GroupBy.
func (t *Table[T]) GroupBy[V any](field *V) *Grouped { return t.query().GroupBy(field) }

// Distinct starts a query that removes duplicate rows.
func (t *Table[T]) Distinct[L Lazy](_ ...L) *Query[T] { return t.query().Distinct() }

// Column starts a query limited to the named column. See Query.Column.
func (t *Table[T]) Column[V any](field *V) *Query[T] { return t.query().Column(field) }

// Omit starts a query that leaves a column out. See Query.Omit.
func (t *Table[T]) Omit[V any](field *V) *Query[T] { return t.query().Omit(field) }

// With starts a query that fills a computed field. See Query.With.
func (t *Table[T]) With[V any](field *V, value Expr[V]) *Query[T] {
	return t.query().With(field, value)
}

// All returns every row.
func (t *Table[T]) All[Ctx context.Context](ctx Ctx) ([]*T, error) {
	return typed[T](t.core().all(ctx))
}

// First returns the first row, or ErrNotFound.
func (t *Table[T]) First[Ctx context.Context](ctx Ctx) (*T, error) {
	found, err := t.core().one(ctx)

	return (*T)(found), err
}

// Single returns the only row. See Query.Single.
func (t *Table[T]) Single[Ctx context.Context](ctx Ctx) (*T, error) {
	found, err := t.core().single(ctx)

	return (*T)(found), err
}

// Each streams every row.
func (t *Table[T]) Each[Ctx context.Context](ctx Ctx) iter.Seq2[T, error] {
	return each[T](ctx, t.core())
}

// Page returns one page of the table in the order of its key, counted from 1, with
// the total row count. For another order, or some of the rows, start with OrderBy
// or Where. A model without a key returns ErrNoKey. See Query.Page.
//
//	page, err := db.Users.Page(ctx, 1, 20)
func (t *Table[T]) Page[Ctx context.Context](ctx Ctx, number, size int) (*Page[T], error) {
	q := t.core()
	if err := q.orderByKey(); err != nil {
		return nil, err
	}

	return pageOf[T](ctx, q, number, size)
}

// orderByKey orders q by its model's key.
func (q *untyped) orderByKey() error {
	model := q.model()
	if len(model.Keys) == 0 {
		return noKey(model)
	}

	for _, key := range model.Keys {
		q.order = append(q.order, qb.Order{Value: q.sources[0].col(key)})
	}

	return nil
}

// After returns the page of the table that follows cursor, in the order of its
// key. The cursor is empty for the first page. See Query.After.
func (t *Table[T]) After[Ctx context.Context](
	ctx Ctx,
	cursor string,
	size int,
) (*CursorPage[T], error) {
	return pageAfter[T](ctx, t.core(), cursor, size)
}
