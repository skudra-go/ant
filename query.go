package ant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/scan"
	"github.com/skudra-go/ant/internal/track"
	"github.com/skudra-go/ant/qb"
)

// Query is a query for rows of T. Queries are immutable: every builder method
// returns a new query, so one can safely be the base of several others.
// Terminal methods run it.
type Query[T any] struct{ core untyped }

// untyped is all of a Query, none of which depends on its model's type. The compiler
// makes the code of a generic type again for each model, so a method that doesn't need T
// has this receiver and is compiled once (#668). Query has it as a named field: with an
// embedded one, the compiler writes a wrapper of each of its methods, for each model, in
// every package that names the context (decision 354).
type untyped struct {
	builder
	noTracking bool
	resolved   bool          // one instance per row, even with no tracking
	inSlice    bool          // results become copies in a relation, tracked there
	inherited  bool          // selected is the source's list, not an explicit Column
	selected   []*meta.Field // chosen columns, or nil for all; empty is none
	omitted    []*meta.Field
	computed   []computedColumn
	includes   []include
	inJoin     []joinedInclude // relations read in the main statement
}

// computedColumn is the value of a computed field: the expression With gave, or
// the column of a derived source that already holds it.
type computedColumn struct {
	qb.Selected
	field     *meta.Field
	inherited bool // the source's, not an explicit With
}

// newQuery starts a query of T for a context, or for none (see sourceOf).
func newQuery[T any](s *state) *Query[T] {
	return &Query[T]{untyped{state: s, sources: []source{sourceOf[T](s)}}}
}

// as returns q, a query of T, as what it is. The two are one struct.
func as[T any](q *untyped) *Query[T] { return (*Query[T])(unsafe.Pointer(q)) }

// again returns a new query of q's model, with nothing added.
func (q *untyped) again() *untyped {
	of := q.sources[0]

	return &untyped{
		state:      q.state,
		sources:    []source{{model: of.model, memory: of.memory}},
		noTracking: q.noTracking,
	}
}

// next returns a copy of q for a builder method to add to. See builder.cloned
// for what the two share.
func (q *Query[T]) next[_ Lazy]() *Query[T] {
	n := new(Query[T])
	q.core.copyTo(&n.core)

	return n
}

// clone is next for code that is compiled once for every model.
func (q *untyped) clone() *untyped {
	n := new(untyped)
	q.copyTo(n)

	return n
}

// copyTo makes n a copy of q that can be added to.
func (q *untyped) copyTo(n *untyped) {
	*n = *q
	n.builder = q.builder.cloned()
	n.selected = slices.Clip(q.selected)
	n.omitted = slices.Clone(q.omitted)
	n.computed = slices.Clip(q.computed)
	n.includes = slices.Clip(q.includes)
	n.inJoin = slices.Clip(q.inJoin)
}

// model returns T's metadata, configured.
func (q *untyped) model() *meta.Model {
	model := q.sources[0].model
	if !model.Configured() {
		configureModel(model)
	}

	return model
}

// Where adds conditions, all of which must match.
func (q *Query[T]) Where[C Cond](c ...C) *Query[T] {
	n := q.next()
	n.core.addWhere(any(c).([]Cond))

	return n
}

// When applies f only if ok is true, for conditions decided at runtime.
func (q *Query[T]) When[B bool](ok B, f func(*Query[T]) *Query[T]) *Query[T] {
	if !ok {
		return q
	}

	return f(q)
}

// AllRows allows Update and Delete to affect every row the query sees. Without
// it, they return ErrNoCondition unless a condition can exclude rows, which an
// empty ant.And or ant.NotIn cannot. It lifts that guard only: the model's
// filters, such as a tenant's or the soft delete's, still apply, and
// IgnoreFilters is what lifts those.
func (q *Query[T]) AllRows[L Lazy](_ ...L) *Query[T] {
	n := q.next()
	n.core.allRows = true

	return n
}

// OrderBy orders results by field, ascending, replacing any earlier ordering.
// The field is of any type the database orders, such as a number, text, a
// time, a uuid, a decimal, or a pointer or sql.Null of one. Where NULLs go
// depends on the database; Order with NullsFirst or NullsLast says.
func (q *Query[T]) OrderBy[V any](field *V) *Query[T] {
	return q.Order(columnExpr(pointerTo(field)).sort(false))
}

// OrderByDesc orders results by field, descending, replacing any earlier
// ordering.
func (q *Query[T]) OrderByDesc[V any](field *V) *Query[T] {
	return q.Order(columnExpr(pointerTo(field)).sort(true))
}

// Order orders results by terms from Asc and Desc, replacing any earlier
// ordering.
func (q *Query[T]) Order[S Sort](terms ...S) *Query[T] {
	n := q.next()
	n.core.order = nil
	n.core.addOrder(any(terms).([]Sort))

	return n
}

// ThenBy adds an ascending ordering after OrderBy.
func (q *Query[T]) ThenBy[V any](field *V) *Query[T] {
	return then(q, columnExpr(pointerTo(field)).sort(false))
}

// ThenByDesc adds a descending ordering after OrderBy.
func (q *Query[T]) ThenByDesc[V any](field *V) *Query[T] {
	return then(q, columnExpr(pointerTo(field)).sort(true))
}

func then[T any](q *Query[T], term Sort) *Query[T] {
	n := q.next()
	if len(n.core.order) == 0 {
		n.core.fail(ErrThenWithoutOrder)
	}

	n.core.addOrder([]Sort{term})

	return n
}

// Limit caps the number of rows returned. Zero returns none, and a negative
// n is ErrPaging at the terminal call, as it is for Offset.
func (q *Query[T]) Limit[N int](n N) *Query[T] {
	c := q.next()
	c.core.limit = c.core.paging("Limit", int(n))

	return c
}

// Offset skips the first n rows. Without an ordering, which rows are skipped
// is up to the database.
func (q *Query[T]) Offset[N int](n N) *Query[T] {
	c := q.next()
	c.core.offset = c.core.paging("Offset", int(n))

	return c
}

// Tag adds a comment to the SQL, so a query can be found in database logs.
func (q *Query[T]) Tag[S string](name S) *Query[T] {
	n := q.next()
	n.core.comment = string(name)

	return n
}

// Debug logs the SQL and values of each SELECT this query runs, at info level,
// through slog's default logger: its rows, Count, Exists and the aggregates,
// and those of a join or a projection made from it. It is for a moment of
// curiosity at a desk: unlike WithLogger, it shows values, so do not leave it
// in code.
func (q *Query[T]) Debug[L Lazy](_ ...L) *Query[T] {
	n := q.next()
	n.core.debug = true

	return n
}

// Hint adds an optimizer hint, written /*+ hint */ before the statement, in the
// form extensions such as pg_hint_plan read. A database that does not know it sees
// a comment. Prefer fixing the query, since a hint outlives the reason for it.
func (q *Query[T]) Hint[S string](hint S) *Query[T] {
	n := q.next()
	n.core.hint = string(hint)

	return n
}

// ForUpdate locks the selected rows until the transaction ends. The lock is on
// the rows the query returns: Count, Exists, the aggregates, and the total of
// Page take none, and with IncludeJoined the related rows are not locked,
// except on MariaDB, which cannot lock one table of a join.
//
// It returns ErrUnsupported where the lock would hold nothing: on Recursive,
// FromCTE, Values and the set operations, and, except on PostgreSQL, on From and
// FromRaw. Lock the query they read instead, as in From(q.ForUpdate()), or read
// the keys and then lock with Where(In(...)).ForUpdate().
//
// SQLite has no row locks: there it returns ErrUnsupported, except in a writable
// transaction on a DSN with _txlock=immediate or exclusive, which holds the write
// lock already, so the lock is left out of the SQL.
func (q *Query[T]) ForUpdate[L Lazy](_ ...L) *Query[T] { return q.locked(qb.Lock{Mode: "UPDATE"}) }

// ForShare locks the selected rows against changes until the transaction ends,
// while allowing other readers. On SQLite it works as ForUpdate does.
func (q *Query[T]) ForShare[L Lazy](_ ...L) *Query[T] { return q.locked(qb.Lock{Mode: "SHARE"}) }

// NoWait makes a lock fail at once instead of waiting for another transaction.
func (q *Query[T]) NoWait[L Lazy](_ ...L) *Query[T] {
	lock := q.core.currentLock()
	lock.NoWait = true

	return q.locked(lock)
}

// SkipLocked leaves out rows that another transaction has locked, which suits
// job queues.
func (q *Query[T]) SkipLocked[L Lazy](_ ...L) *Query[T] {
	lock := q.core.currentLock()
	lock.SkipLocked = true

	return q.locked(lock)
}

func (q *untyped) currentLock() qb.Lock {
	if q.lock != nil {
		return *q.lock
	}

	return qb.Lock{Mode: "UPDATE"}
}

func (q *Query[T]) locked[_ Lazy](lock qb.Lock) *Query[T] {
	n := q.next()
	n.core.lock = &lock

	return n
}

// ClearOrder removes any ordering.
func (q *Query[T]) ClearOrder[L Lazy](_ ...L) *Query[T] {
	n := q.next()
	n.core.order = nil

	return n
}

// OrderByRandom shuffles the results.
func (q *Query[T]) OrderByRandom[L Lazy](_ ...L) *Query[T] {
	return q.Order(expression{node: qb.Func{Name: "RANDOM"}}.sort(false))
}

// Latest orders by a time column, newest first. The field is a time of any Go
// type, such as a time.Time, a *time.Time or an sql.Null[time.Time].
func (q *Query[T]) Latest[V any](field *V) *Query[T] { return q.OrderByDesc(field) }

// Oldest orders by a time column, oldest first.
func (q *Query[T]) Oldest[V any](field *V) *Query[T] { return q.OrderBy(field) }

// WithDeleted includes soft-deleted rows.
func (q *Query[T]) WithDeleted[L Lazy](_ ...L) *Query[T] {
	return q.IgnoreFilters(meta.SoftDeleteFilter)
}

// OnlyDeleted returns only soft-deleted rows.
func (q *Query[T]) OnlyDeleted[L Lazy](_ ...L) *Query[T] {
	n := q.WithDeleted()

	// Its fields say which one is the soft delete, before it is configured too.
	model := n.core.sources[0].model
	if soft := model.SoftDelete; soft != nil {
		n.core.where = append(n.core.where, qb.IsNull{Left: model.Col(soft), Negate: true})
		n.core.filtered = true
	}

	return n
}

// IgnoreFilters switches off the named global filters for this query, or all of
// them with no names. The soft delete is one of them, so with no names deleted
// rows come back too: name the filters to lift, as IgnoreFilters("tenant"), to
// keep it. Related queries from Include keep theirs.
func (q *Query[T]) IgnoreFilters[S string](names ...S) *Query[T] {
	n := q.next()
	n.core.ignored = append(n.core.ignored, any(names).([]string)...)
	n.core.ignoreAll = n.core.ignoreAll || len(names) == 0

	return n
}

// Scope applies reusable query logic:
//
//	func Adults(q *ant.Query[User]) *ant.Query[User] {
//		return q.Where(ant.Gte(&Users.Age, 18))
//	}
//
//	db.Users.Query().Scope(Adults).All(ctx)
func (q *Query[T]) Scope[Q Query[T]](scopes ...func(*Q) *Q) *Query[T] {
	out := q

	for _, scope := range any(scopes).([]func(*Query[T]) *Query[T]) {
		out = scope(out)
	}

	return out
}

// Distinct removes duplicate rows.
func (q *Query[T]) Distinct[L Lazy](_ ...L) *Query[T] {
	n := q.next()
	n.core.distinct = true

	return n
}

// NoTracking returns entities the change tracker does not see, including those
// from Include.
func (q *Query[T]) NoTracking[L Lazy](_ ...L) *Query[T] {
	n := q.next()
	n.core.noTracking = true

	return n
}

// NoTrackingResolved is NoTracking, except that one row is one instance in the
// results, as it is with tracking. It suits a read-only query that joins or
// includes the same row many times, and costs less than tracking it.
func (q *Query[T]) NoTrackingResolved[L Lazy](_ ...L) *Query[T] {
	n := q.NoTracking()
	n.core.resolved = true

	return n
}

// Column limits the query to the named columns, and can be repeated. Other
// fields keep their zero value, so the results are never tracked. The columns
// that an Include matches rows by are read as well.
func (q *Query[T]) Column[V any](field *V) *Query[T] {
	n := q.next()

	f, model, err := fieldOf(pointerTo(field))
	if err != nil {
		n.core.fail(err)

		return n
	}

	n.core.refs = append(n.core.refs, model)

	if n.core.inherited {
		n.core.selected = nil
		n.core.inherited = false
	}

	n.core.dropInherited(func(computedColumn) bool { return true })

	n.core.selected = append(n.core.selected, f)

	return n
}

// Omit leaves a column out of the query. Its field keeps its zero value, so the
// results are never tracked. A column that an Include matches rows by is read
// all the same. In an Include, a tracked parent still knows which rows it holds, so
// one taken out of its relation is deleted or unlinked on save.
func (q *Query[T]) Omit[V any](field *V) *Query[T] {
	n := q.next()

	f, model, err := fieldOf(pointerTo(field))
	if err != nil {
		n.core.fail(err)

		return n
	}

	n.core.refs = append(n.core.refs, model)
	n.core.omitted = append(n.core.omitted, f)
	n.core.dropInherited(func(c computedColumn) bool { return c.Alias == f.Column })

	return n
}

// dropInherited removes the computed columns of q's source that match. q is the
// caller's own copy, and the list is copied, since q shares it with others.
func (q *untyped) dropInherited(match func(computedColumn) bool) {
	if len(q.computed) == 0 {
		return
	}

	q.computed = slices.DeleteFunc(slices.Clone(q.computed), func(c computedColumn) bool {
		return c.inherited && match(c)
	})
}

// With fills a field tagged ant:"computed" from an expression, such as a count
// of related rows. The rows are whole, so a session tracks them: the computed
// field is neither compared nor written, and an entity the session already
// holds gets the new value and keeps its unsaved changes. A later With of the
// same field replaces an earlier one, and the value a From source gave it.
func (q *Query[T]) With[V any](field *V, value Expr[V]) *Query[T] {
	n := q.next()
	n.core.compute(pointerTo(field), value.core)

	return n
}

// compute is With, on q itself.
func (q *untyped) compute(field fieldPointer, value expression) {
	f, model, err := fieldOf(field)

	switch {
	case err != nil:
		q.fail(err)
	case value.err != nil:
		q.fail(value.err)
	default:
		q.refs = append(append(q.refs, model), value.refs...)

		column := computedColumn{
			Selected: qb.Selected{Value: value.node, Alias: f.Column},
			field:    f,
		}

		if i := q.computedIndex(f.Column); i >= 0 {
			q.computed = slices.Clone(q.computed)
			q.computed[i] = column
		} else {
			q.computed = append(q.computed, column)
		}
	}
}

// computedIndex returns the position in q.computed of the field stored under
// column, or -1.
func (q *untyped) computedIndex(column string) int {
	return slices.IndexFunc(q.computed, func(c computedColumn) bool { return c.Alias == column })
}

// tracked reports whether results go to the change tracker. A partial row
// cannot be tracked, because its missing fields would look like real values, and
// a derived row may not match any stored row. With only adds computed fields to
// a whole row, and the tracker never compares them.
func (q *untyped) tracked() bool {
	return !q.noTracking && q.state.settings.tracking && q.from == nil &&
		q.selected == nil && len(q.omitted) == 0
}

// keepComputed copies the values With computed from a row the query read into
// the instance the tracker already held for it, which the caller gets instead.
func (q *untyped) keepComputed(instance, row unsafe.Pointer) {
	if instance == row {
		return
	}

	model := q.model()

	for _, c := range q.computed {
		f := model.Column(c.Alias)
		f.Value(instance).Set(f.Value(row))
	}
}

// columns returns the fields the query reads: those Column chose, or all of
// them, less those Omit left out or With computes, and always the ones its
// includes match rows by. The list may be the model's own, so a caller must not
// change it.
func (q *untyped) columns() []*meta.Field {
	fields := q.selected
	if fields == nil {
		fields = q.model().Stored()
	}

	if len(q.omitted) == 0 &&
		(q.selected == nil || len(q.includes) == 0 && len(q.computed) == 0) {
		return fields
	}

	var linked []*meta.Field

	for _, inc := range q.includes {
		linked = append(linked, inc.reads...)
	}

	fields = slices.DeleteFunc(slices.Clone(fields), func(f *meta.Field) bool {
		return slices.Contains(q.omitted, f) && !slices.Contains(linked, f) ||
			f.Computed && q.computedIndex(f.Column) >= 0
	})

	for _, f := range linked {
		if !slices.Contains(fields, f) {
			fields = append(fields, f)
		}
	}

	return fields
}

// need makes q read fields that Column or Omit may have left out, for a caller
// that works from their values, as paging does from the key. q is the caller's
// own copy.
func (q *untyped) need(fields ...*meta.Field) {
	for _, field := range fields {
		if q.selected != nil && !slices.Contains(q.selected, field) {
			q.selected = append(q.selected, field)
		}

		q.omitted = slices.DeleteFunc(q.omitted, func(f *meta.Field) bool { return f == field })
	}
}

// selection returns the select list. For a query that chose and left out no
// column, which most are, it is the model's own list, made once: appending to
// it copies it, and no caller changes it in place.
func (q *untyped) selection() []qb.Selected {
	q.configure()

	root := q.sources[0]

	if q.selected == nil && len(q.omitted) == 0 && len(q.computed) == 0 && root.alias == "" {
		return root.model.Selection()
	}

	fields := q.columns()

	out := make([]qb.Selected, 0, len(fields)+len(q.computed))

	for _, f := range fields {
		out = append(out, qb.Selected{Value: root.col(f)})
	}

	for _, c := range q.computed {
		out = append(out, c.Selected)
	}

	return out
}

// ready is the builder's ready, which names a field of a model outside the
// query from its conditions and orderings. A Query also holds the columns it
// chose and the relations it includes, so one of those is named too.
func (q *untyped) ready() error {
	err := q.faults()

	ref := q.outside()
	if ref == nil {
		return err
	}

	used := q.fieldUsed(ref)
	if used.name == "" {
		used = q.chosen(ref)
	}

	return errors.Join(err, q.wrongModel(ref, used))
}

// chosen returns a field of m among the columns the query chose or left out,
// or a relation of m among those it includes, and the method that added it, or
// the zero usage.
func (q *untyped) chosen(m *meta.Model) usage {
	for i, fields := range [][]*meta.Field{q.selected, q.omitted} {
		for _, f := range fields {
			if m.Has(f) {
				return usage{name: f.Name, clause: [...]string{"Column", "Omit"}[i]}
			}
		}
	}

	for _, c := range q.computed {
		// The field With fills is kept by its column alone. It is m's when m
		// maps a field to that column and no model the query reads from does.
		if f := m.Column(c.Alias); f != nil && !q.maps(c.Alias) {
			return usage{name: f.Name, clause: "With"}
		}

		if name := fieldRead(c.Value, m); name != "" {
			return usage{name: name, clause: "With"}
		}
	}

	for _, inc := range q.includes {
		if inc.relation.Owner == m {
			return usage{
				name:     inc.relation.Name,
				clause:   "Include",
				relation: true,
			}
		}
	}

	for _, inc := range q.inJoin {
		if inc.relation.Owner == m {
			return usage{
				name:     inc.relation.Name,
				clause:   "IncludeJoined",
				relation: true,
			}
		}
	}

	return usage{}
}

// maps reports whether a model the query reads from maps a field to column.
func (q *untyped) maps(column string) bool {
	return slices.ContainsFunc(q.sources, func(s source) bool {
		return s.model != nil && s.model.Column(column) != nil
	})
}

func (q *untyped) readyToRead() error {
	if err := q.ready(); err != nil {
		return err
	}

	if len(q.columns())+len(q.computed) == 0 {
		return ErrNoColumns
	}

	return nil
}

// fetch runs stmt and returns entities with their includes loaded.
func (q *untyped) fetch(ctx context.Context, stmt *qb.Select) ([]unsafe.Pointer, error) {
	return q.fetchWith(ctx, stmt.Limit, func(ctx context.Context) (exec.Rows, error) {
		q.addJoined(stmt)

		return q.query(ctx, stmt)
	})
}

// fetchSQL is fetch for a statement already rendered, as the cache of shapes
// gives one.
func (q *untyped) fetchSQL(
	ctx context.Context,
	limit *int,
	text string,
	args []any,
) ([]unsafe.Pointer, error) {
	return q.fetchWith(ctx, limit, func(ctx context.Context) (exec.Rows, error) {
		return q.state.querySQL(q.state.withTable(ctx, q.model().Table), text, args)
	})
}

// read returns the rows of q's read with the given row count, from the cache of
// shapes where it takes q, and the usual way otherwise. key adds a condition
// on the primary key, as Find does.
func (q *untyped) read(
	ctx context.Context,
	limit *int,
	key *meta.Field,
	value any,
) ([]unsafe.Pointer, error) {
	if key != nil {
		value = keyValue(key, value)
	}

	if text, args, ok := q.cachedSQL(key, value, limit); ok {
		return q.fetchSQL(ctx, limit, text, args)
	}

	n := q

	if key != nil {
		n = q.clone()
		n.where = append(n.where, keyEquals(q.model(), key, value)...)
	}

	stmt := n.statement(n.selection())
	stmt.Limit = limit

	return n.fetch(ctx, stmt)
}

// fetchWith claims the tracker, runs the query that query makes, and returns
// its entities with their includes loaded. limit is the statement's row count,
// or nil.
func (q *untyped) fetchWith(
	ctx context.Context,
	limit *int,
	query func(context.Context) (exec.Rows, error),
) ([]unsafe.Pointer, error) {
	ctx, release, err := q.state.claim(ctx, q.tracked())
	if err != nil {
		return nil, err
	}

	defer release()

	rows, err := query(ctx)
	if err != nil {
		return nil, err
	}

	if len(q.inJoin) == 0 && len(q.computed) == 0 {
		if err := q.state.checkColumns(rows, q.model()); err != nil {
			return nil, err
		}
	}

	var items []unsafe.Pointer

	if len(q.inJoin) > 0 {
		items, err = q.collectJoined(ctx, rows)
	} else {
		most := 0

		if limit != nil {
			most = *limit
		}

		items, err = q.sources[0].collect(rows, most, q.state.models)
	}

	if err != nil {
		return nil, err
	}

	if q.resolved {
		items = resolveIdentity(q.model(), items)
	}

	model := q.model()

	if hooksOf(model).afterLoad {
		// In a transaction, what the hook runs with its ctx runs there (#144).
		ctx := callersRead(q.state.bound(ctx))

		for _, item := range items {
			err := runHook(model, item, func(e AfterLoader) error { return e.AfterLoad(ctx) })
			if err != nil {
				return nil, err
			}
		}
	}

	if q.tracked() && !q.inSlice {
		var read []unsafe.Pointer

		// A joined query swaps in the tracked instances as it reads.
		if (q.lock != nil || len(q.computed) > 0) && len(q.inJoin) == 0 {
			read = slices.Clone(items)
		}

		// The tracker swaps in the instances it already holds.
		q.state.tracker.LoadAll(model, items)

		for i, row := range read {
			q.keepComputed(items[i], row)

			if err := q.refreshLocked(ctx, items[i], row); err != nil {
				return nil, err
			}
		}
	}

	if err := q.load(ctx, items); err != nil {
		return nil, err
	}

	if hooksOf(model).afterInclude && ctx.Value(skipHooks{}) == nil {
		ctx := callersRead(q.state.bound(ctx))

		for _, item := range items {
			err := runHook(model, item, func(e AfterIncluder) error { return e.AfterInclude(ctx) })
			if err != nil {
				return nil, err
			}
		}
	}

	return items, nil
}

// refreshLocked puts a row that a locking read returned into the instance the
// tracker already held for it, so that the caller sees the row as it stands
// under the lock, and a change made under the lock starts from it (#223). The
// values are taken as Reload takes them, and a rollback takes them back the same
// way. An instance with unsaved changes, edits or a removal, keeps them while
// its row is still as it was loaded, and is a ConcurrencyError once the row
// moved, since those changes were made to values the row no longer holds.
func (q *untyped) refreshLocked(ctx context.Context, instance, row unsafe.Pointer) error {
	if q.lock == nil || instance == row {
		return nil
	}

	// An entity added, or marked modified, holds what the application gave it
	// to write rather than values it loaded, so it is left as it is.
	entry := q.state.tracker.Get(instance)
	if entry == nil || !entry.HasOriginal() || entry.State == track.Added ||
		entry.State == track.Modified {
		return nil
	}

	columns := q.columns()
	if entry.Matches(row, columns) {
		return nil
	}

	if entry.State == track.Deleted || entry.Dirty() || entry.KeyChanged() {
		key, _ := entry.OriginalKey()

		return concurrencyError(q.model(), key)
	}

	before := q.sources[0].alloc(1)
	q.sources[0].copy(before, instance)

	for _, f := range columns {
		f.Value(instance).Set(f.Value(row))
	}

	q.state.record(ctx, q.state.tracker.Reloaded(entry, before))

	return nil
}

func (q *untyped) load(ctx context.Context, items []unsafe.Pointer) error {
	if len(items) == 0 {
		return nil
	}

	for _, inc := range q.includes {
		if err := inc.load(ctx, items, q.state != nil && q.tracked()); err != nil {
			return err
		}
	}

	return nil
}

// All returns every matching row, as an empty slice if there are none. Rows are
// pointers, as a session knows an entity by its address: a change made through one is
// what SaveChanges saves, and the same row read twice is the same pointer. Raw and the
// projections give values, which nothing tracks.
func (q *Query[T]) All[Ctx context.Context](ctx Ctx) ([]*T, error) {
	return typed[T](q.core.all(ctx))
}

func (q *untyped) all(ctx context.Context) ([]unsafe.Pointer, error) {
	if err := q.readyToRead(); err != nil {
		return nil, err
	}

	return q.read(ctx, q.limit, nil, nil)
}

// Check runs T's field rules against every matching row and returns the
// *ValidationError of each one that fails, joined. It reads the rows the query
// selects: Where and Limit narrow the set, and with neither it reads the whole
// table. Rows are streamed as copies, so Check writes nothing and cannot change
// the entities it reads.
//
// Rules name only the model's own fields, so Include and IncludeJoined add
// nothing to a check: Check reads the base rows with those includes dropped
// instead of refusing. A failure while reading the rows is returned alone,
// not joined with the validation failures, so a dropped connection is not
// mistaken for a client validation failure.
func (q *Query[T]) Check[Ctx context.Context](ctx Ctx) error { return q.core.check(ctx) }

func (q *untyped) check(ctx context.Context) error {
	rows, err := q.checked()
	if err != nil || rows == nil {
		return err
	}

	var (
		failures []error
		broken   error
	)

	model := q.model()
	row := newEntity(model)

	rows.stream(ctx, row, func(err error) bool {
		if err != nil {
			broken = err

			return false
		}

		if err := checkRules(model, row, false); err != nil {
			failures = append(failures, err)
		}

		return true
	})

	if broken != nil {
		return broken
	}

	return errors.Join(failures...)
}

// checked returns the query whose rows Check reads, or nil if the model has no rules.
func (q *untyped) checked() (*untyped, error) {
	if err := q.readyToRead(); err != nil {
		return nil, err
	}

	if len(q.model().Rules) == 0 {
		return nil, nil
	}

	// Includes load relations after the base rows are read, and rules cannot
	// name relation fields. Read a copy without them so Each's Include guard
	// and a joined main statement neither abort the check nor multiply rows.
	n := q.clone()
	n.includes = nil
	n.inJoin = nil

	return n, nil
}

// atMost returns the smaller of limit and n, treating nil as no limit.
func atMost(limit *int, n int) *int {
	if limit != nil && *limit < n {
		return limit
	}

	return &n
}

// First returns the first matching row, or ErrNotFound. Without an ordering,
// which row is first is up to the database.
func (q *Query[T]) First[Ctx context.Context](ctx Ctx) (*T, error) {
	found, err := q.core.one(ctx)

	return (*T)(found), err
}

func (q *untyped) one(ctx context.Context) (unsafe.Pointer, error) {
	if err := q.readyToRead(); err != nil {
		return nil, err
	}

	return q.first(ctx, nil, nil)
}

// first reads the first row of a query that is ready, with a condition on the primary
// key if key is set.
func (q *untyped) first(
	ctx context.Context,
	key *meta.Field,
	keyValue any,
) (unsafe.Pointer, error) {
	found, err := q.read(ctx, atMost(q.limit, 1), key, keyValue)

	switch {
	case err != nil:
		return nil, err
	case len(found) == 0:
		if key == nil {
			keyValue = nil
		}

		return nil, notFound(q.model(), keyValue)
	}

	return found[0], nil
}

// Single returns the only matching row. It returns ErrNotFound if there are
// none, and ErrMultipleRows if there are several.
func (q *Query[T]) Single[Ctx context.Context](ctx Ctx) (*T, error) {
	found, err := q.core.single(ctx)

	return (*T)(found), err
}

func (q *untyped) single(ctx context.Context) (unsafe.Pointer, error) {
	if err := q.readyToRead(); err != nil {
		return nil, err
	}

	found, err := q.read(ctx, atMost(q.limit, 2), nil, nil)

	switch {
	case err != nil:
		return nil, err
	case len(found) == 0:
		return nil, notFound(q.model(), nil)
	case len(found) > 1:
		return nil, ErrMultipleRows
	}

	return found[0], nil
}

// ToSQL returns the SELECT that All would run with ctx, which the global filters read.
func (q *Query[T]) ToSQL[Ctx context.Context](ctx Ctx) (string, []any, error) {
	if err := q.core.err; err != nil {
		return "", nil, err
	}

	if q.core.state == nil {
		return "", nil, ErrNotOpen
	}

	stmt := q.core.statement(q.core.selection())
	q.core.addJoined(stmt)

	return q.core.state.render(ctx, q.core.state.heldLock(ctx, stmt))
}

// UpdateSQL returns the statement Update would run, for sending it some other
// way, such as in a pipelined batch.
func (q *Query[T]) UpdateSQL[Ctx context.Context](
	ctx Ctx,
	set ...Assignment,
) (string, []any, error) {
	stmt, n, err := q.core.update(ctx, set)
	if err != nil {
		return "", nil, err
	}

	return n.state.render(ctx, stmt)
}

// DeleteSQL returns the statement Delete would run.
func (q *Query[T]) DeleteSQL[Ctx context.Context](ctx Ctx) (string, []any, error) {
	stmt, err := q.core.delete(false)
	if err != nil {
		return "", nil, err
	}

	return q.core.state.render(ctx, stmt)
}

// Explain returns the database's plan for the statement All runs, one line per
// row the database returns: EXPLAIN on PostgreSQL, EXPLAIN FORMAT=TREE on MySQL,
// EXPLAIN FORMAT=JSON on MariaDB, and the details of EXPLAIN QUERY PLAN on
// SQLite. SQL Server has no such statement, so it returns ErrUnsupported.
func (q *Query[T]) Explain[Ctx context.Context](ctx Ctx) (string, error) {
	return q.core.explain(ctx)
}

func (q *untyped) explain(ctx context.Context) (string, error) {
	if err := q.readyToRead(); err != nil {
		return "", err
	}

	syntax := dialect.SyntaxOf(q.state.dialect)
	if syntax.Lacks(dialect.ExplainPlan) {
		return "", fmt.Errorf(
			"%w: %s on %s",
			ErrUnsupported,
			dialect.ExplainPlan,
			q.state.dialect.Name(),
		)
	}

	stmt := q.statement(q.selection())
	q.addJoined(stmt)

	text, args, err := q.state.render(ctx, q.state.heldLock(ctx, stmt))
	if err != nil {
		return "", err
	}

	rows, err := q.state.exec.QueryContext(
		q.state.withTable(ctx, tableOf(stmt)),
		syntax.ExplainCommand()+text,
		args...,
	)
	if err != nil {
		return "", err
	}

	lines, err := lastColumns(rows)
	if err != nil {
		return "", err
	}

	return strings.Join(lines, "\n"), nil
}

// lastColumns reads the last column of each row as text.
func lastColumns(rows exec.Rows) (out []string, err error) {
	defer func() { err = joinCleanup(err, rows.Close()) }()

	columns, err := rows.Columns()
	if err != nil || len(columns) == 0 {
		return nil, err
	}

	dest := make([]any, len(columns))

	for i := range dest {
		dest[i] = new(sql.RawBytes)
	}

	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}

		out = append(out, string(*dest[len(dest)-1].(*sql.RawBytes)))
	}

	return out, rows.Err()
}

// Find returns the entity with the given primary key, within this query's
// conditions, or ErrNotFound.
func (q *Query[T]) Find[K comparable](ctx context.Context, key K) (*T, error) {
	field := q.core.model().Key()
	if field == nil {
		return nil, noKey(q.core.model())
	}

	if err := checkKey[K](q.core.model(), field); err != nil {
		return nil, err
	}

	found, err := q.core.find(ctx, field, key)

	return (*T)(found), err
}

// find reads the row whose primary key, in field, is value.
func (q *untyped) find(
	ctx context.Context,
	field *meta.Field,
	value any,
) (unsafe.Pointer, error) {
	if err := q.readyToRead(); err != nil {
		return nil, err
	}

	return q.first(ctx, field, value)
}

// Each streams matching rows, stopping after the first error. Values are
// copies, so streamed rows are not tracked. In a transaction, or on a context
// from UseConn, the rows stream on its one connection until the loop ends, and
// a statement inside the loop on that context returns ErrQueryInEach, except on
// SQLite, whose connection can run it. Collect what the loop needs and act
// after it, or read the rows with All or Chunk.
func (q *Query[T]) Each[Ctx context.Context](ctx Ctx) iter.Seq2[T, error] {
	return each[T](ctx, &q.core)
}

// each streams the rows of q, a query of T.
func each[T any](ctx context.Context, q *untyped) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		// One value is scanned into for every row, and the consumer gets a copy, which
		// saves an allocation per row.
		var row T

		q.stream(ctx, unsafe.Pointer(&row), func(err error) bool { return yield(row, err) })
	}
}

// stream reads the rows of q one at a time into the entity at row, and calls next after
// each, until next returns false. An error is the last call, with row empty.
func (q *untyped) stream(ctx context.Context, row unsafe.Pointer, next func(error) bool) {
	rows, on, err := q.streamed(ctx)
	if err != nil {
		next(err)

		return
	}

	// The connection streams until the loop ends, so in a transaction it
	// refuses the loop's own statements meanwhile.
	on.start()
	defer on.stop()
	defer rows.Close()

	model := q.model()

	into, err := scan.For(rows, model.Type, q.state.models)
	if err != nil {
		next(err)

		return
	}

	entity := reflect.NewAt(model.Type, row).Elem()

	for rows.Next() {
		// A scan leaves a field with no column as it was.
		entity.SetZero()

		if err := into(row); err != nil {
			entity.SetZero()
			next(err)

			return
		}

		if !next(nil) {
			return
		}
	}

	if err := rows.Err(); err != nil {
		entity.SetZero()
		next(err)
	}
}

// streamed runs the SELECT of Each, and returns its rows and what counts the loops
// that read on their connection.
func (q *untyped) streamed(ctx context.Context) (exec.Rows, *streams, error) {
	// A joined include could stream, but Each reads rows one model at a
	// time, so it is refused as Include is rather than left nil.
	if len(q.includes) > 0 || len(q.inJoin) > 0 {
		return nil, nil, ErrIncludeInEach
	}

	if err := q.readyToRead(); err != nil {
		return nil, nil, err
	}

	var (
		rows exec.Rows
		err  error
	)

	streaming := ctx

	if q.state.pastSQL {
		streaming = exec.Streaming(ctx)
	}

	if text, args, ok := q.cachedSQL(nil, nil, q.limit); ok {
		rows, err = q.state.querySQL(
			q.state.withTable(streaming, q.model().Table),
			text,
			args,
		)
	} else {
		rows, err = q.query(streaming, q.statement(q.selection()))
	}

	if err != nil {
		return nil, nil, err
	}

	return rows, q.state.streamsOf(ctx), nil
}

// bulkTarget returns the conditions a bulk write uses, global filters included.
// SQL has no LIMIT on UPDATE and DELETE, so a limited query selects its rows by
// key. So does a query on a derived source, such as From, a set operation, or
// Recursive, because UPDATE and DELETE name only the table, and the rows the
// source picks would otherwise be lost.
func (q *untyped) bulkTarget() ([]qb.Cond, error) {
	if q.limit == nil && q.offset == nil && q.from == nil && len(q.with) == 0 {
		return q.conditions(), nil
	}

	model := q.model()

	key := model.Key()
	if key == nil {
		return nil, noKey(model)
	}

	// A source without the key cannot say which rows it came from, and some
	// databases would resolve the key to the table being written instead.
	if q.from != nil && !q.fromKey {
		if q.from.Raw != nil {
			return nil, errors.New(
				"ant: Update and Delete cannot use FromRaw, whose columns ant cannot see",
			)
		}

		return nil, fmt.Errorf(
			"ant: Update and Delete on a derived source need it to select %s.%s",
			model.Type.Name(),
			key.Short,
		)
	}

	column := q.sources[0].col(key)
	sub := q.statement([]qb.Selected{{Value: column}})

	// Order matters only to paging, and SQL Server refuses it in a subquery
	// without OFFSET.
	if q.limit == nil && q.offset == nil {
		sub.Order = nil
	}

	return []qb.Cond{qb.In{Left: column, Sub: sub}}, nil
}

// keyColumns returns the columns of the model's primary key if q's rows carry
// all of them, or nil.
func (q *untyped) keyColumns() []string {
	keys := q.model().Keys
	columns := q.columns()
	out := make([]string, 0, len(keys))

	for _, f := range keys {
		if !slices.Contains(columns, f) {
			return nil
		}

		out = append(out, f.Column)
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// keyIndex returns the position of the model's stored key in q's selection, or
// -1 if q's rows do not carry it, so that a bulk write on a source made from q
// can find the rows they came from. A set operation matches columns by
// position, so its sides must agree on it. A computed column under the key's
// name would make it ambiguous.
func (q *untyped) keyIndex() int {
	key := q.model().Key()

	switch {
	case key == nil, q.from != nil && !q.fromKey:
		return -1
	case q.computedIndex(key.Column) >= 0:
		return -1
	}

	return slices.Index(q.columns(), key)
}

// update returns the statement for Update.
func (q *untyped) update(ctx context.Context, a []Assignment) (*qb.Update, *untyped, error) {
	n := q.clone()

	if len(a) == 0 {
		n.fail(fmt.Errorf("%w: pass what to set, as ant.Set(&...Name, value)", ErrNoAssignment))
	}

	set := make([]qb.Assignment, 0, len(a))

	for _, assignment := range a {
		if assignment.err != nil {
			n.fail(assignment.err)

			continue
		}

		// Every join is in by now, so an assignment to another model's field is
		// said here, where its field is still known, rather than by ready.
		if _, ok := n.sourceFor(assignment.model); !ok {
			used := usage{clause: "Set"}

			if f := assignment.model.Column(assignment.node.Column); f != nil {
				used.name = f.Name
			}

			n.fail(n.wrongModel(assignment.model, used))

			continue
		}

		n.refs = append(n.refs, assignment.refs...)
		set = append(set, assignment.node)
	}

	if err := n.writable(); err != nil {
		return nil, nil, err
	}

	where, err := n.bulkTarget()
	if err != nil {
		return nil, nil, err
	}

	model := n.model()
	if model.ReadOnly {
		return nil, nil, fmt.Errorf("%w: %s", ErrReadOnly, model.Type.Name())
	}

	if err := managedColumns(model, nil, set); err != nil {
		return nil, nil, err
	}

	if err := assignedTwice(model, "assignments", assignedColumns(set)); err != nil {
		return nil, nil, err
	}

	if err := validateSet(ctx, model, set); err != nil {
		return nil, nil, err
	}

	set = stamps(model, set, n.state.settings.timestamp())

	return &qb.Update{
		Table: model.Table,
		Set:   set,
		Where: where,
		Keys:  model.KeyColumns(),
	}, n, nil
}

// Update applies assignments to every matching row and returns the number of
// rows changed. Zero values are written like any other value. With Limit or
// Offset, it changes only the rows the query selects. MySQL and MariaDB count
// only the rows whose values changed, so there a matched row that already held
// them counts zero: don't read zero as "not found". A value given with Set is
// checked against the field's rules first (see ModelBuilder.Validate), but the
// model's Validate method needs an entity and does not run.
//
// On MySQL and MariaDB the rows can still change after ctx ended and Update
// returned its error, because the server finishes the statement. In a Tx, or with
// WithRollbackOnCancel, they do not (#686).
func (q *Query[T]) Update[Ctx context.Context](ctx Ctx, a ...Assignment) (int64, error) {
	stmt, n, err := q.core.update(ctx, a)
	if err != nil {
		return 0, err
	}

	return n.state.run(ctx, stmt)
}

// UpdateReturning is Update, returning the changed rows. They are not tracked.
func (q *Query[T]) UpdateReturning[Ctx context.Context](ctx Ctx, a ...Assignment) ([]*T, error) {
	stmt, n, err := q.core.update(ctx, a)
	if err != nil {
		return nil, err
	}

	stmt.Returning = n.returning()

	return typed[T](n.readRows(ctx, stmt))
}

// stamps adds what every UPDATE of model's rows writes: UpdatedAt, unless set
// assigns it, and the version moved on, so holders of a loaded copy see the
// write as a conflict.
func stamps(model *meta.Model, set []qb.Assignment, now time.Time) []qb.Assignment {
	if updated := model.Updated; updated != nil &&
		!slices.ContainsFunc(set, func(a qb.Assignment) bool {
			return a.Column == updated.Column
		}) {
		set = append(
			set,
			qb.Assignment{
				Column: updated.Column,
				Value:  qb.Param{Value: timeValue(updated, now).Interface()},
			},
		)
	}

	if v := model.Version; v != nil {
		set = append(
			set,
			qb.Assignment{
				Column: v.Column,
				Value: qb.Binary{
					Left:  qb.Column{Name: v.Column},
					Op:    "+",
					Right: qb.Param{Value: 1},
				},
			},
		)
	}

	return set
}

// delete returns the statement for Delete: an UPDATE for a soft-deleted model.
func (q *untyped) delete(force bool) (qb.Statement, error) {
	if err := q.writable(); err != nil {
		return nil, err
	}

	model := q.model()
	if model.ReadOnly {
		return nil, fmt.Errorf("%w: %s", ErrReadOnly, model.Type.Name())
	}

	where, err := q.bulkTarget()
	if err != nil {
		return nil, err
	}

	if soft := model.SoftDelete; soft != nil && !force {
		deleted := meta.DeletedAt{
			Null: sql.Null[time.Time]{V: q.state.settings.timestamp(), Valid: true},
		}

		return &qb.Update{
			Table: model.Table,
			Where: where,
			Set: stamps(
				model,
				[]qb.Assignment{{Column: soft.Column, Value: qb.Param{Value: deleted}}},
				q.state.settings.timestamp(),
			),
			Keys: model.KeyColumns(),
		}, nil
	}

	return &qb.Delete{Table: model.Table, Where: where, Keys: model.KeyColumns()}, nil
}

// Delete removes every matching row and returns the number removed. A model with
// a DeletedAt field is soft-deleted. With Limit or Offset, it removes only the
// rows the query selects. Tracked instances of those rows stay tracked, so prefer
// Remove with SaveChanges for loaded entities. Table.Find no longer answers from
// the instances tracked before it, and reads the row. On MySQL and MariaDB it can
// still happen after ctx ended, as an Update can.
func (q *Query[T]) Delete[Ctx context.Context](ctx Ctx) (int64, error) {
	n, err := q.core.deleteRows(ctx, false)
	q.core.swept(n)

	return n, err
}

// ForceDelete removes rows for real, even from a soft-deleted model. Use
// WithDeleted to reach rows that are already soft-deleted. Tracked instances
// stay tracked, as with Delete.
func (q *Query[T]) ForceDelete[Ctx context.Context](ctx Ctx) (int64, error) {
	n, err := q.core.deleteRows(ctx, true)
	q.core.swept(n)

	return n, err
}

func (q *untyped) deleteRows(ctx context.Context, force bool) (int64, error) {
	stmt, err := q.delete(force)
	if err != nil {
		return 0, err
	}

	return q.state.run(ctx, stmt)
}

// swept tells the tracker that n of the model's rows were deleted, so that Find
// does not answer with a tracked instance of one of them.
func (q *untyped) swept(n int64) {
	if n > 0 && q.state != nil {
		q.state.tracker.Swept(q.model())
	}
}

// Restore undeletes matching soft-deleted rows and returns how many.
// After Recursive, From or a set operation such as Union, it returns an error unless
// WithDeleted was called on the query they read from, which leaves deleted rows out.
func (q *Query[T]) Restore[Ctx context.Context](ctx Ctx) (int64, error) {
	return q.core.restore(ctx)
}

func (q *untyped) restore(ctx context.Context) (int64, error) {
	soft := q.model().SoftDelete
	if soft == nil {
		return 0, ErrNotSoftDeleted
	}

	n := q.clone()
	n.ignored = append(n.ignored, meta.SoftDeleteFilter)

	n.where = append(n.where, qb.IsNull{Left: q.model().Col(soft), Negate: true})

	if err := n.writable(); err != nil {
		return 0, err
	}

	if n.fromLive {
		return 0, errors.New(
			"ant: Restore cannot reach deleted rows that the query it reads from left out: " +
				"call WithDeleted on the query before Recursive or RecursiveOne, and on the one given " +
				"to From or FromCTE or on both sides of a set operation",
		)
	}

	where, err := n.bulkTarget()
	if err != nil {
		return 0, err
	}

	return n.state.run(ctx, &qb.Update{
		Table: n.model().Table,
		Where: where,
		Set: stamps(
			n.model(),
			[]qb.Assignment{{Column: soft.Column, Value: qb.Param{Value: nil}}},
			n.state.settings.timestamp(),
		),
		Keys: n.model().KeyColumns(),
	})
}

// DeleteReturning is Delete, returning the removed rows.
func (q *Query[T]) DeleteReturning[Ctx context.Context](ctx Ctx) ([]*T, error) {
	stmt, err := q.core.delete(false)
	if err != nil {
		return nil, err
	}

	switch s := stmt.(type) {
	case *qb.Delete:
		s.Returning = q.core.returning()
	case *qb.Update:
		s.Returning = q.core.returning()
	}

	gone, err := typed[T](q.core.readRows(ctx, stmt))
	q.core.swept(int64(len(gone)))

	return gone, err
}

func (q *untyped) returning() []qb.Selected {
	fields := q.model().Stored()

	out := make([]qb.Selected, len(fields))

	for i, f := range fields {
		out[i] = qb.Selected{Value: qb.Column{Name: f.Column}}
	}

	return out
}

func (q *untyped) readRows(ctx context.Context, stmt qb.Statement) ([]unsafe.Pointer, error) {
	if !q.state.rollsBackCanceled(ctx) && !q.state.wholly(ctx) {
		rows, err := q.state.query(ctx, stmt)
		if err != nil {
			return nil, err
		}

		return q.sources[0].collect(rows, 0, q.state.models)
	}

	var out []unsafe.Pointer

	err := q.state.transact(ctx, true, func(to exec.Executor) error {
		rows, err := q.state.queryOn(ctx, to, stmt)
		if err != nil {
			return err
		}

		out, err = q.sources[0].collect(rows, 0, q.state.models)

		return err
	})
	if err != nil {
		return nil, err
	}

	return out, nil
}

// writable returns every error that stops a bulk write from running.
func (b *builder) writable() error {
	err := b.ready()

	if !b.narrowed() && !b.allRows {
		err = errors.Join(
			err,
			fmt.Errorf("%w: add Where, or call AllRows() to affect every row", ErrNoCondition),
		)
	}

	return err
}

// inheritColumns makes a derived table's fields the default selection, those it
// computes included, which are read by name and not computed again. A set's
// first member names its columns; the rest match them by position.
func (q *untyped) inheritColumns(sub *untyped) {
	q.dropInherited(func(computedColumn) bool { return true })
	q.fromKeyless = sub.keyColumns() == nil

	if q.selected != nil && !q.inherited {
		return
	}

	q.selected = nil
	q.inherited = sub.selected != nil || len(sub.omitted) > 0

	if q.inherited {
		q.selected = sub.columns()
	}

	for _, c := range sub.computed {
		omitted := slices.ContainsFunc(q.omitted, func(f *meta.Field) bool {
			return f.Column == c.Alias
		})

		if omitted || q.computedIndex(c.Alias) >= 0 {
			continue
		}

		q.computed = append(q.computed, computedColumn{
			Selected: qb.Selected{
				Value: qb.Column{Table: q.model().Table, Name: c.Alias, Alias: q.sources[0].alias},
				Alias: c.Alias,
			},
			field:     c.field,
			inherited: true,
		})
	}
}

// From reads from sub instead of the table. Conditions, ordering, and paging
// apply to its results, and they are not tracked.
func (q *Query[T]) From[Q Query[T]](sub *Q) *Query[T] {
	return as[T](q.core.derived(&any(sub).(*Query[T]).core, false, ""))
}

// derived returns q reading from sub instead of the table: a derived table, or with
// cte, one that a WITH clause names.
func (q *untyped) derived(sub *untyped, cte bool, name string) *untyped {
	n := q.clone()

	if err := sub.problems(); err != nil {
		n.fail(err)

		return n
	}

	read := sub.statement(sub.selection())
	n.from = &qb.Source{Sub: read, Alias: n.model().Table.Name}

	if cte {
		n.with = append(n.with, qb.CTE{Name: name, Select: read})
		n.from = &qb.Source{Name: name, Alias: n.model().Table.Name}
	}

	n.inheritColumns(sub)
	n.fromKey = sub.keyIndex() >= 0
	n.fromFiltered = sub.narrowed()
	n.fromLive = sub.givesLive()

	return n
}

// FromCTE names sub in a WITH clause, and reads from it.
func (q *Query[T]) FromCTE[S string](name S, sub *Query[T]) *Query[T] {
	return as[T](q.core.derived(&sub.core, true, string(name)))
}

// problems returns what stops q being used as a subquery.
func (q *untyped) problems() error {
	if q.err != nil {
		return q.err
	}

	// A sub-statement reads q's own columns only, so a joined include would be
	// silently left nil, which means not loaded.
	if len(q.includes) > 0 || len(q.inJoin) > 0 {
		return ErrIncludeInSubquery
	}

	return nil
}

func (q *untyped) set(kind string, all bool, other *untyped) *untyped {
	n := q.clone()

	if err := errors.Join(q.problems(), other.problems()); err != nil {
		n.fail(err)

		return n
	}

	left, right := q.selection(), other.selection()
	if !q.alignComputed(other, left, right) {
		n.fail(
			fmt.Errorf(
				"ant: both sides of %s must select the same computed fields at the same positions",
				kind,
			),
		)

		return n
	}

	combined := q.member(left)
	combined.Sets = append(
		combined.Sets,
		qb.SetOp{Kind: kind, All: all, Select: other.member(right)},
	)

	out := q.again()
	out.from = &qb.Source{Sub: combined, Alias: q.model().Table.Name}
	out.inheritColumns(q)
	out.fromKey = q.keyIndex() >= 0 && q.keyIndex() == other.keyIndex()
	out.fromFiltered = setFiltered(kind, q.narrowed(), other.narrowed())
	// Deleted rows are missing from the result where the same rule holds: from
	// both sides of a union, either of an intersection, and EXCEPT's first.
	out.fromLive = setFiltered(kind, q.givesLive(), other.givesLive())

	return out
}

// alignComputed puts right's computed fields in left's order. Stored columns
// keep their SQL positions. Only a query's own selection has computed fields.
func (q *untyped) alignComputed(other *untyped, left, right []qb.Selected) bool {
	if q.selected == nil && other.selected == nil {
		if len(q.computed) != len(other.computed) {
			return false
		}

		if len(q.computed) == 0 {
			return true
		}

		if len(left) != len(right) {
			return false
		}

		left = left[len(left)-len(q.computed):]
		right = right[len(right)-len(other.computed):]
	}

	name := func(columns []qb.Selected, i int) string {
		if i >= len(columns) {
			return ""
		}

		c := columns[i]
		if c.Alias != "" {
			return c.Alias
		}

		if col, ok := c.Value.(qb.Column); ok {
			if f := q.model().Column(col.Name); f != nil && f.Computed {
				return col.Name
			}
		}

		return ""
	}

	for i := range max(len(left), len(right)) {
		a, b := name(left, i), name(right, i)
		if a == b {
			continue
		}

		if a == "" || b == "" {
			return false
		}

		j := i + 1
		for j < len(right) && name(right, j) != a {
			j++
		}

		if j == len(right) {
			return false
		}

		right[i], right[j] = right[j], right[i]
	}

	return true
}

// member returns q as one side of a set operation. Its ordering and paging are
// its own, but a SELECT's ORDER BY and LIMIT would apply to the whole set, and
// some databases refuse them on a member. So a paged member becomes a derived
// table, and an ordering with no paging, which cannot change which rows a set
// holds, is left out. So does one with a WITH clause, which SQLite and MariaDB take
// before the whole set alone, where the other side could read its names.
func (q *untyped) member(columns []qb.Selected) *qb.Select {
	stmt := q.statement(columns)

	if stmt.Limit == nil && stmt.Offset == nil {
		stmt.Order = nil

		if len(stmt.With) == 0 {
			return stmt
		}
	}

	return &qb.Select{
		Columns: []qb.Selected{{Value: qb.Star{}}},
		From:    qb.Source{Sub: stmt, Alias: q.model().Table.Name},
	}
}

// setFiltered reports whether a set operation can leave rows out, so that a
// bulk write on it passes the ErrNoCondition guard. A union has every row
// unless both sides are filtered, and an intersection has none outside a
// filtered side. EXCEPT counts only its first side, because a second side that
// matches nothing would leave every row.
func setFiltered(kind string, left, right bool) bool {
	switch kind {
	case "UNION":
		return left && right
	case "INTERSECT":
		return left || right
	default:
		return left
	}
}

// Union returns the rows of q or other, without duplicates. Each side's own
// ordering and paging pick its rows first, and conditions, ordering, and paging
// added afterward apply to the combined rows.
func (q *Query[T]) Union[Q Query[T]](other *Q) *Query[T] {
	return as[T](q.core.set("UNION", false, &any(other).(*Query[T]).core))
}

// UnionAll is Union, keeping duplicates.
func (q *Query[T]) UnionAll[Q Query[T]](other *Q) *Query[T] {
	return as[T](q.core.set("UNION", true, &any(other).(*Query[T]).core))
}

// Intersect returns the rows in both q and other.
func (q *Query[T]) Intersect[Q Query[T]](other *Q) *Query[T] {
	return as[T](q.core.set("INTERSECT", false, &any(other).(*Query[T]).core))
}

// Except returns the rows of q that are not in other.
func (q *Query[T]) Except[Q Query[T]](other *Q) *Query[T] {
	return as[T](q.core.set("EXCEPT", false, &any(other).(*Query[T]).core))
}

// Recursive extends q with rows reached by repeatedly following a one-to-many
// relation of the same model, such as a folder and everything under it. The
// relation's Where conditions hold for every row it reaches, not for the rows q
// starts from. The key and the columns the relation is followed by are read even
// if Column or Omit left them out. It returns ErrNotImplemented for a
// many-to-many or HasManyThrough relation, and for a field that the source of
// From or a set operation computed, which the rows it reaches do not have: call
// With before Recursive, or Omit the field.
func (q *Query[T]) Recursive[R []T](rel *R) *Query[T] {
	return as[T](q.core.follow(linkOf(pointerTo(any(rel).(*[]T)))))
}

// RecursiveOne extends q with rows reached by repeatedly following a many-to-one
// relation of the same model, such as a folder and all its ancestors. The
// relation's conditions apply, and columns are read, as in Recursive.
func (q *Query[T]) RecursiveOne[R interface{ *T }](rel *R) *Query[T] {
	return as[T](q.core.follow(linkOf(pointerTo(any(rel).(**T)))))
}

// recursiveName is the WITH name of a recursive query.
const recursiveName = "ant_tree"

// follow extends q with the rows that r, a relation of its model, reaches again and
// again. Err is why r is none.
func (q *untyped) follow(r *meta.Relation, link meta.Link, err error) *untyped {
	out := q.again()

	if err != nil {
		out.fail(err)

		return out
	}

	if err := q.problems(); err != nil {
		out.fail(err)

		return out
	}

	if q.lock != nil {
		out.fail(fmt.Errorf(
			"%w: a row lock does not reach the rows that Recursive and RecursiveOne add: "+
				"read the keys and then lock with Where(ant.In(...)).ForUpdate()",
			ErrUnsupported,
		))

		return out
	}

	model := q.model()
	if r.Owner != model {
		out.fail(out.wrongModel(r.Owner, usage{
			name:     r.Name,
			clause:   calledName(),
			relation: true,
		}))

		return out
	}

	if err := recursable(r); err != nil {
		out.fail(err)

		return out
	}

	if f := q.sourceComputed(); f != nil {
		out.fail(fmt.Errorf(
			"%w: Recursive and RecursiveOne reach rows of the table, which have no computed %s.%s: "+
				"call With again immediately before this recursive step, or Omit the field",
			ErrNotImplemented,
			model.Type.Name(),
			f.Name,
		))

		return out
	}

	q = q.clone()
	q.need(recursiveReads(r, link)...)

	if !q.fromKeyless {
		q.need(model.Keys...)
	}

	step := &qb.Select{
		Columns: q.selection(),
		From:    qb.Source{Table: model.Table},
		Where:   append(q.filters(q.sources[0]), recursiveScope(r, link)...),
		Joins: []qb.Join{{
			Source: qb.Source{Name: recursiveName},
			On: []qb.Cond{qb.Compare{
				Left:  model.Col(link.Foreign),
				Op:    qb.OpEq,
				Right: qb.Column{Alias: recursiveName, Name: link.Local.Column},
			}},
		}},
	}

	seed := q.member(q.selection())
	seed.Sets = []qb.SetOp{{Kind: "UNION", Select: step}}
	out.with = []qb.CTE{{Name: recursiveName, Select: seed, Key: q.keyColumns()}}
	out.recursive = true
	out.from = &qb.Source{Name: recursiveName, Alias: model.Table.Name}
	out.inheritColumns(q)
	out.fromKey = q.keyIndex() >= 0
	out.fromFiltered = q.narrowed()
	out.fromLive = q.fromLive || q.leavesOutDeleted()

	return out
}

// givesLive reports whether a query that reads from q sees no deleted row. The
// soft-delete filter applies to q's own table, not to a source it reads from.
func (q *untyped) givesLive() bool {
	if q.from != nil {
		return q.fromLive
	}

	return q.leavesOutDeleted()
}

// leavesOutDeleted reports whether q's soft-delete filter is in force.
func (q *untyped) leavesOutDeleted() bool {
	return q.model().SoftDelete != nil && !q.ignoreAll &&
		!slices.Contains(q.ignored, meta.SoftDeleteFilter)
}

// sourceComputed returns a computed field that q reads as a column of its source
// rather than from its own With, or nil.
func (q *untyped) sourceComputed() *meta.Field {
	for _, c := range q.computed {
		if c.inherited {
			return c.field
		}
	}

	for _, f := range q.columns() {
		if f.Computed {
			return f
		}
	}

	return nil
}

// recursable returns the error for a relation that one join of the model's own
// table cannot follow: a join table holds its links, or it picks one row of many.
func recursable(r *meta.Relation) error {
	var why string

	switch {
	case r.Pivot != nil:
		why = "goes through a join table"
	case r.Pick != nil:
		why = "picks one row with Latest or Oldest"
	default:
		return nil
	}

	return fmt.Errorf(
		"%w: Recursive and RecursiveOne follow a foreign key of the model, and %s.%s %s",
		ErrNotImplemented,
		r.Owner.Type.Name(),
		r.Name,
		why,
	)
}

// recursiveReads returns the fields each step of a recursive query reads from the
// rows before it: the relation's own side of the key, and the type of a morph
// relation, which recursiveScope takes from them.
func recursiveReads(r *meta.Relation, link meta.Link) []*meta.Field {
	reads := []*meta.Field{link.Local}

	if link.BelongsTo && r.MorphField != nil && r.Owner.Has(r.MorphField) {
		reads = append(reads, r.MorphField)
	}

	return reads
}

// recursiveScope returns the relation's scope for each step of a recursive
// query: conditions on the target read the rows the step adds, and a morph
// condition of a many-to-one relation reads the rows it came from.
func recursiveScope(r *meta.Relation, link meta.Link) []qb.Cond {
	out := make([]qb.Cond, 0, len(r.Scope))

	for _, c := range r.Scope {
		if link.BelongsTo && ownerSide(r, c) {
			c = qb.Aliased(c, r.Owner.Table, recursiveName)
		}

		out = append(out, c)
	}

	return out
}

// Join joins through a many-to-one or one-to-one relation. Unmatched rows are
// dropped.
func (q *Query[T]) Join[J any](
	rel **J,
) *Join2[T, J] {
	return joinThrough[T, J](q, qb.InnerJoin, rel)
}

// JoinMany joins through a one-to-many relation, with one result per related
// row.
func (q *Query[T]) JoinMany[J any](rel *[]J) *Join2[T, J] {
	return joinThrough[T, J](q, qb.InnerJoin, rel)
}

// LeftJoin joins through a many-to-one or one-to-one relation, keeping
// unmatched rows. Their joined value is nil in Select.
func (q *Query[T]) LeftJoin[J any](rel **J) *Join2[T, J] {
	return joinThrough[T, J](q, qb.LeftJoin, rel)
}

// LeftJoinMany joins through a one-to-many relation, keeping rows with no
// related row.
func (q *Query[T]) LeftJoinMany[J any](rel *[]J) *Join2[T, J] {
	return joinThrough[T, J](q, qb.LeftJoin, rel)
}

// JoinOn joins J on conditions rather than a relation.
func (q *Query[T]) JoinOn[J any](
	on ...Cond,
) *Join2[T, J] {
	return joinWith[T, J](q, qb.InnerJoin, on)
}

// LeftJoinOn joins J on conditions, keeping unmatched rows of T.
func (q *Query[T]) LeftJoinOn[J any](on ...Cond) *Join2[T, J] {
	return joinWith[T, J](q, qb.LeftJoin, on)
}

// JoinUsing joins J on a column with the same name in both tables. It renders
// as ON with the column of each table, so J's global filters apply as they do
// with JoinOn, and it works on databases with no JOIN ... USING.
func (q *Query[T]) JoinUsing[J, V any](field *V) *Join2[T, J] {
	n := q.next()

	f, _, err := fieldOf(pointerTo(field))
	if err != nil {
		n.core.fail(err)

		return &Join2[T, J]{builder: n.core.builder}
	}

	root := n.core.sources[0]

	joinOn(&n.core.builder, qb.InnerJoin, sourceOf[J](n.core.state), nil)

	joined := n.core.joined[len(n.core.joined)-1]

	n.core.joins[len(n.core.joins)-1].On = []qb.Cond{
		qb.Compare{
			Left:  qb.Column{Table: root.model.Table, Alias: root.alias, Name: f.Column},
			Op:    qb.OpEq,
			Right: qb.Column{Table: joined.model.Table, Alias: joined.alias, Name: f.Column},
		},
	}

	return &Join2[T, J]{builder: n.core.builder}
}

// RightJoinOn joins J on conditions, keeping unmatched rows of J. Their T value
// is nil in Select.
func (q *Query[T]) RightJoinOn[J any](on ...Cond) *Join2[T, J] {
	return joinWith[T, J](q, qb.RightJoin, on)
}

// FullJoinOn joins J on conditions, keeping unmatched rows of both.
func (q *Query[T]) FullJoinOn[J any](on ...Cond) *Join2[T, J] {
	return joinWith[T, J](q, qb.FullJoin, on)
}

// CrossJoin pairs every row of T with every row of J.
func (q *Query[T]) CrossJoin[J any]() *Join2[T, J] { return joinWith[T, J](q, qb.CrossJoin, nil) }

// JoinSub joins the results of another query. Probes of J refer to its columns,
// so sub can filter, group, or limit first. Its global filters already applied.
func JoinSub[T, J any](q *Query[T], sub *Query[J], on ...Cond) *Join2[T, J] {
	return joinQuery(q, qb.InnerJoin, sub, false, on)
}

// LeftJoinSub is JoinSub, keeping rows of T with no match.
func LeftJoinSub[T, J any](q *Query[T], sub *Query[J], on ...Cond) *Join2[T, J] {
	return joinQuery(q, qb.LeftJoin, sub, false, on)
}

// JoinLateral joins a query that runs once per row of T, so its conditions can
// refer to T's columns. With Limit, this reads the top rows per parent, which a
// plain join cannot express:
//
//	ant.JoinLateral(db.Users.Query(), db.Posts.
//		Where(ant.EqCol(&Posts.UserID, &Users.ID)).
//		OrderByDesc(&Posts.CreatedAt).Limit(3))
func JoinLateral[T, J any](q *Query[T], sub *Query[J], on ...Cond) *Join2[T, J] {
	return joinQuery(q, qb.InnerJoin, sub, true, on)
}

// LeftJoinLateral is JoinLateral, keeping rows of T with no match.
func LeftJoinLateral[T, J any](q *Query[T], sub *Query[J], on ...Cond) *Join2[T, J] {
	return joinQuery(q, qb.LeftJoin, sub, true, on)
}

func joinQuery[T, J any](
	q *Query[T],
	kind qb.JoinKind,
	sub *Query[J],
	lateral bool,
	conds []Cond,
) *Join2[T, J] {
	n := q.next()

	if err := sub.core.problems(); err != nil {
		n.core.fail(err)
		n.core.addSource(sourceOf[J](n.core.state), kind)

		return &Join2[T, J]{builder: n.core.builder}
	}

	s := n.core.addSource(sourceOf[J](n.core.state), kind)

	on := make([]qb.Cond, 0, len(conds))

	for _, c := range conds {
		if c.err != nil {
			n.core.fail(c.err)

			continue
		}

		n.core.refs = append(n.core.refs, c.refs...)
		on = append(on, c.node)
	}

	alias := s.alias
	if alias == "" {
		alias = s.model.Table.Name
	}

	n.core.refs = append(n.core.refs, sub.core.outerRefs()...)
	n.core.joined = append(n.core.joined, source{}) // the subquery applied its own filters

	n.core.joins = append(n.core.joins, qb.Join{
		Kind:    kind,
		Source:  qb.Source{Sub: sub.core.statement(sub.core.selection()), Alias: alias},
		On:      on,
		Lateral: lateral,
	})

	return &Join2[T, J]{builder: n.core.builder}
}

func joinThrough[T, J, V any](q *Query[T], kind qb.JoinKind, rel *V) *Join2[T, J] {
	n := q.next()

	r, link, err := linkOf(pointerTo(rel))
	if err != nil {
		n.core.fail(err)
		n.core.addSource(sourceOf[J](n.core.state), kind)
	} else {
		joinRelation(&n.core.builder, kind, sourceOf[J](n.core.state), r, link)
	}

	return &Join2[T, J]{builder: n.core.builder}
}

func joinWith[T, J any](q *Query[T], kind qb.JoinKind, on []Cond) *Join2[T, J] {
	n := q.next()
	joinOn(&n.core.builder, kind, sourceOf[J](n.core.state), on)

	return &Join2[T, J]{builder: n.core.builder}
}
