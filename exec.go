package ant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/scan"
	"github.com/skudra-go/ant/qb"
)

// primaryKey is the context key of OnPrimary.
type primaryKey struct{}

// OnPrimary sends the reads made with ctx to the primary, not a replica.
func OnPrimary(ctx context.Context) context.Context {
	return context.WithValue(ctx, primaryKey{}, true)
}

// reader chooses where a statement runs: a plain SELECT outside a transaction can
// use a replica, unless this context wrote recently.
func (s *state) reader(ctx context.Context, stmt qb.Statement) exec.Executor {
	selecting, ok := stmt.(*qb.Select)
	if !ok {
		s.wrote(ctx)

		return s.exec
	}

	return s.selectReader(ctx, selecting.Lock != nil)
}

// selectReader is reader for a SELECT, which locked says takes row locks.
func (s *state) selectReader(ctx context.Context, locked bool) exec.Executor {
	if len(s.replicas) == 0 || s.txOf(ctx) != nil || locked || ctx.Value(primaryKey{}) != nil {
		return s.exec
	}

	if sticky := s.settings.sticky; sticky > 0 &&
		time.Since(time.Unix(0, s.lastWrite.Load())) < sticky {
		return s.exec
	}

	return s.replicas[s.shared.nextReplica.Add(1)%uint64(len(s.replicas))]
}

func init() {
	exec.Wrote = func(ctx context.Context, db any) {
		if h, ok := db.(Handle); ok && h.context().state != nil {
			h.context().state.wrote(ctx)
		}
	}
}

// wrote records a write made with ctx, for sticky reads. The window runs from the
// last call, so a write calls it when it ends too: one that waits for a lock can
// take longer than the window. A commit starts it again for each context that
// wrote in the transaction (#860).
func (s *state) wrote(ctx context.Context) {
	if s.settings.sticky <= 0 {
		return
	}

	if t := s.txOf(ctx); t != nil {
		t.wroteFrom(s.lastWrite)
	}

	s.lastWrite.Store(time.Now().UnixNano())
}

// written gives the rows of a write, which can go on until they are closed.
func (s *state) written(ctx context.Context, rows exec.Rows) exec.Rows {
	if s.settings.sticky <= 0 {
		return rows
	}

	s.wrote(ctx)

	return &writtenRows{rows, func() { s.wrote(ctx) }}
}

// writtenRows are the rows a write returns, with what to do when it has ended.
type writtenRows struct {
	exec.Rows
	ended func()
}

func (r *writtenRows) Close() error {
	defer r.ended()

	return r.Rows.Close()
}

// query renders and runs a statement that returns rows.
func (s *state) query(ctx context.Context, stmt qb.Statement) (exec.Rows, error) {
	stmt = s.heldLock(ctx, stmt)

	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return nil, err
	}

	rows, err := s.reader(ctx, stmt).QueryContext(s.withTable(ctx, tableOf(stmt)), text, args...)

	if _, ok := stmt.(*qb.Select); ok {
		return rows, err
	}

	if err != nil {
		s.wrote(ctx)

		return nil, err
	}

	return s.written(ctx, rows), nil
}

func (s *state) render(ctx context.Context, stmt qb.Statement) (string, []any, error) {
	if len(s.pivots) != 0 || ctx.Value(pivotModelsKey{}) != nil {
		ctx = context.WithValue(ctx, pivotModelsKey{}, s.pivots)
	}

	return s.dialect.Render(qb.Contextual{Context: ctx, Statement: stmt})
}

// withTable names table on ctx for the context's interceptors, which read it as
// Statement.Table. With no interceptors, or no table, it returns ctx as it is.
func (s *state) withTable(ctx context.Context, table *qb.TableRef) context.Context {
	if len(s.settings.interceptors) == 0 || table == nil {
		return ctx
	}

	if table.Schema == "" {
		return exec.WithTable(ctx, table.Name)
	}

	return exec.WithTable(ctx, table.Schema+"."+table.Name)
}

// tableOf returns the one table stmt reads or writes, or nil when it names
// several, through a join, a set operation or a common table expression, or
// reads from a subquery. A SELECT of one EXISTS, as Exists builds, names the
// table its inner select reads (#570).
func tableOf(stmt qb.Statement) *qb.TableRef {
	switch st := stmt.(type) {
	case *qb.Select:
		combinesSources := len(st.With) > 0 ||
			len(st.Joins) > 0 ||
			len(st.Sets) > 0

		if combinesSources {
			return nil
		}

		if st.From.Table != nil {
			return st.From.Table
		}

		if len(st.Columns) != 1 {
			return nil
		}

		exists, ok := st.Columns[0].Value.(qb.Exists)
		if !ok {
			return nil
		}

		for subquery := exists.Select; subquery != nil; subquery = subquery.From.Sub {
			if tableUnder := tableOf(subquery); tableUnder != nil {
				return tableUnder
			}

			subqueryCombinesSources := len(subquery.With) > 0 ||
				len(subquery.Joins) > 0 ||
				len(subquery.Sets) > 0

			if subqueryCombinesSources {
				return nil
			}
		}

		return nil
	case *qb.Insert:
		return st.Table
	case *qb.Update:
		return st.Table
	case *qb.Delete:
		return st.Table
	case *qb.Merge:
		return st.Table
	default:
		return nil
	}
}

// heldLock leaves the row lock off a SELECT in a transaction that holds the
// database's write lock from its start, on a database with no row locks, where
// the lock is already held and could not be written.
func (s *state) heldLock(ctx context.Context, stmt qb.Statement) qb.Statement {
	sel, ok := stmt.(*qb.Select)
	if !ok || sel.Lock == nil || dialect.Supports(s.dialect, dialect.RowLocks) {
		return stmt
	}

	if t := s.txOf(ctx); t == nil || !t.writeLocked {
		return stmt
	}

	unlocked := *sel
	unlocked.Lock = nil

	return &unlocked
}

// queryOn is query on a chosen executor, as a write's own read must be.
func (s *state) queryOn(
	ctx context.Context,
	to exec.Executor,
	stmt qb.Statement,
) (exec.Rows, error) {
	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return nil, err
	}

	return s.rowsOn(ctx, to, stmt, text, args)
}

// rowsOn runs a read stmt, already rendered as text and args, on a chosen
// executor.
func (s *state) rowsOn(
	ctx context.Context,
	to exec.Executor,
	stmt qb.Statement,
	text string,
	args []any,
) (exec.Rows, error) {
	s.wrote(ctx)

	return to.QueryContext(s.withTable(s.ownRead(ctx), tableOf(stmt)), text, args...)
}

// querySQL runs a SELECT with no row locks, already rendered.
func (s *state) querySQL(ctx context.Context, text string, args []any) (exec.Rows, error) {
	return s.selectReader(ctx, false).QueryContext(ctx, text, args...)
}

// run renders and runs a write, returning the rows affected.
func (s *state) run(ctx context.Context, stmt qb.Statement) (int64, error) {
	if !s.rollsBackCanceled(ctx) && !s.wholly(ctx) {
		return s.runOn(ctx, s.exec, stmt)
	}

	var affected int64

	err := s.transact(ctx, true, func(to exec.Executor) (err error) {
		affected, err = s.runOn(ctx, to, stmt)

		return err
	})
	if err != nil {
		return 0, err
	}

	return affected, nil
}

// runOn is run on a chosen executor.
func (s *state) runOn(ctx context.Context, to exec.Executor, stmt qb.Statement) (int64, error) {
	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return 0, err
	}

	return s.execOn(ctx, to, stmt, text, args)
}

// execOn runs stmt, rendered as text and args, and returns how many rows it wrote.
func (s *state) execOn(
	ctx context.Context,
	to exec.Executor,
	stmt qb.Statement,
	text string,
	args []any,
) (int64, error) {
	s.wrote(ctx)

	defer s.wrote(ctx)

	result, err := to.ExecContext(s.withTable(ctx, tableOf(stmt)), text, args...)
	if err != nil {
		return 0, err
	}

	return result.RowsAffected()
}

// debugStatement logs a statement for Query.Debug.
func (s *state) debugStatement(ctx context.Context, stmt qb.Statement) {
	text, args, err := s.render(ctx, s.heldLock(ctx, stmt))
	if err != nil {
		return
	}

	slog.InfoContext(ctx, "ant: query", "sql", text, "values", loggedArgs(args))
}

// checkColumns enforces WithStrict.
func (s *state) checkColumns(rows exec.Rows, model *meta.Model) error {
	if !s.settings.strict {
		return nil
	}

	columns, err := rows.Columns()
	if err != nil {
		// Close so an observing executor's deferred After still runs with
		// this error; callers do not close after a failed check.
		return joinCleanup(err, rows.Close())
	}

	for _, name := range columns {
		if model.Column(name) == nil {
			return errors.Join(
				fmt.Errorf("%w: %s on %s", ErrUnknownColumn, name, model.Type.Name()),
				rows.Close(),
			)
		}
	}

	return nil
}

// collectKeys reads rows of keys and closes them. Each column is read into the
// type of the key field it holds, as its model reads that key, and given as
// meta.KeyValue gives it, so a key from a join table is found by the key it
// holds. Read into an interface, a NUMERIC or BIGINT UNSIGNED column came as
// text, which matched no integer key (#206).
func collectKeys(rows exec.Rows, fields ...*meta.Field) (out [][]any, err error) {
	defer func() { err = joinCleanup(err, rows.Close()) }()

	values := make([]reflect.Value, len(fields))
	dests := make([]any, len(fields))

	for rows.Next() {
		for i, f := range fields {
			values[i] = reflect.New(f.Type)

			dests[i] = values[i].Interface()

			if read := meta.ReaderFor(f.Type); read != nil {
				dests[i] = read(values[i].UnsafePointer())
			}
		}

		if err := rows.Scan(dests...); err != nil {
			return nil, err
		}

		keys := make([]any, len(fields))

		for i, v := range values {
			keys[i], _ = fields[i].KeyValue(v.Elem().Interface())
		}

		out = append(out, keys)
	}

	return out, rows.Err()
}

// collect reads all rows and closes them.
func collect[T any](rows exec.Rows, models []*meta.Model) (out []T, err error) {
	defer func() { err = joinCleanup(err, rows.Close()) }()

	into, err := scan.For(rows, reflect.TypeFor[T](), models)
	if err != nil {
		return nil, err
	}

	out = []T{}

	// One value is scanned into for every row and copied into the results,
	// which saves an allocation per row. It is cleared first, since a scan
	// leaves a field with no column as it was.
	var v, zero T

	for rows.Next() {
		v = zero

		if err := into(unsafe.Pointer(&v)); err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	return out, rows.Err()
}

// entityBlock is the most entities one block holds. A block lives as long as
// any entity in it, so it is kept small enough for that to cost little.
const entityBlock = 1024

// collect reads all rows as entities of s and closes them. They are allocated in
// blocks, which saves most of the per-row allocations. limit is the most rows
// the statement can return, or 0 if it has no limit: the first block is no
// larger, so that reading one row by its key does not allocate eight.
func (s source) collect(
	rows exec.Rows,
	limit int,
	models []*meta.Model,
) (out []unsafe.Pointer, err error) {
	defer func() { err = joinCleanup(err, rows.Close()) }()

	into, err := scan.For(rows, s.model.Type, models)
	if err != nil {
		return nil, err
	}

	first := 8
	if limit > 0 && limit < first {
		first = limit
	}

	out = make([]unsafe.Pointer, 0, first)

	var next entities

	for rows.Next() {
		if next.left == 0 {
			next = s.entities(min(max(len(out), first), entityBlock))
		}

		v := next.take(1)

		if err := into(v); err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	return out, rows.Err()
}

// entities is a block of entities of one model, side by side in memory, not all
// taken yet.
type entities struct {
	at   unsafe.Pointer // of the first one left, or nil
	left int
	size uintptr // of one
}

// entities allocates a block of n of s's entities.
func (s source) entities(n int) entities {
	return entities{at: s.alloc(n), left: n, size: s.model.Type.Size()}
}

// take returns the address of the next n entities. There are at least that many.
func (e *entities) take(n int) unsafe.Pointer {
	taken := e.at
	e.left -= n

	// An address past the end would be in whatever the block is followed by.
	if e.at = nil; e.left > 0 {
		e.at = unsafe.Add(taken, uintptr(n)*e.size)
	}

	return taken
}

// typed returns items, which are all *T, as what they are. It shares their memory.
func typed[T any](items []unsafe.Pointer, err error) ([]*T, error) {
	return unsafe.Slice((**T)(unsafe.Pointer(unsafe.SliceData(items))), len(items)), err
}

// addresses is typed the other way around: it returns the addresses of entities.
func addresses[T any](entities []*T) []unsafe.Pointer {
	first := unsafe.Pointer(unsafe.SliceData(entities))

	return unsafe.Slice((*unsafe.Pointer)(first), len(entities))
}

// newEntity returns the address of a new, empty entity of model.
func newEntity(model *meta.Model) unsafe.Pointer { return reflect.New(model.Type).UnsafePointer() }

// copyEntity returns the address of a copy of e, an entity of model.
func copyEntity(model *meta.Model, e unsafe.Pointer) unsafe.Pointer {
	out := reflect.New(model.Type)
	out.Elem().Set(reflect.NewAt(model.Type, e).Elem())

	return out.UnsafePointer()
}

// first reads one row and closes the rows, or returns ErrNotFound.
func first[T any](rows exec.Rows, models []*meta.Model) (*T, error) {
	v := new(T)
	if err := readInto(rows, reflect.TypeFor[T](), unsafe.Pointer(v), models); err != nil {
		return nil, err
	}

	return v, nil
}

// readInto scans one row into the t at v and closes the rows, or returns
// ErrNotFound.
func readInto(rows exec.Rows, t reflect.Type, v unsafe.Pointer, models []*meta.Model) (err error) {
	defer func() { err = joinCleanup(err, rows.Close()) }()

	into, err := scan.For(rows, t, models)
	if err != nil {
		return err
	}

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}

		return ErrNotFound
	}

	return into(v)
}

// streams counts the Each loops reading rows on one connection, a
// transaction's or a context's from UseConn. Where that connection cannot run a
// statement meanwhile, each of its statements checks the count first, so a
// statement in the loop gets ErrQueryInEach, not the driver's "bad connection"
// or a wait for rows nobody reads (#163). A nil count, the pool's and SQLite's,
// counts nothing and refuses nothing.
type streams struct{ open atomic.Int32 }

// newStreams returns the count for a new connection of d, or nil if d's
// connections run statements while they stream.
func newStreams(d dialect.Dialect) *streams {
	if dialect.SyntaxOf(d).RunsWhileStreaming {
		return nil
	}

	return new(streams)
}

// start counts a loop that has begun reading rows, and stop its end.
func (s *streams) start() {
	if s != nil {
		s.open.Add(1)
	}
}

func (s *streams) stop() {
	if s != nil {
		s.open.Add(-1)
	}
}

// check refuses a statement while a loop reads rows.
func (s *streams) check() error {
	if s != nil && s.open.Load() > 0 {
		return ErrQueryInEach
	}

	return nil
}

// guard returns e, refusing statements while a loop reads rows.
func (s *streams) guard(e exec.Executor) exec.Executor {
	if s == nil {
		return e
	}

	return guarded{e, s}
}

// guarded is an executor on one connection that refuses statements while an
// Each loop reads rows on it.
type guarded struct {
	exec.Executor
	streams *streams
}

func (g guarded) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := g.streams.check(); err != nil {
		return nil, err
	}

	return g.Executor.ExecContext(ctx, query, args...)
}

func (g guarded) QueryContext(ctx context.Context, query string, args ...any) (exec.Rows, error) {
	if err := g.streams.check(); err != nil {
		return nil, err
	}

	return g.Executor.QueryContext(ctx, query, args...)
}

// stream yields rows until the consumer stops or an error occurs.
func stream[T any](rows exec.Rows, yield func(T, error) bool, models []*meta.Model) {
	defer rows.Close()

	var zero T

	into, err := scan.For(rows, reflect.TypeFor[T](), models)
	if err != nil {
		yield(zero, err)

		return
	}

	// One value is scanned into for every row, and the consumer gets a copy,
	// which saves an allocation per row. It is cleared first, since a scan
	// leaves a field with no column as it was.
	var v T

	for rows.Next() {
		v = zero

		if err := into(unsafe.Pointer(&v)); err != nil {
			yield(zero, err)

			return
		}

		if !yield(v, nil) {
			return
		}
	}

	if err := rows.Err(); err != nil {
		yield(zero, err)
	}
}
