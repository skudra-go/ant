package exec

import (
	"context"
	"database/sql"
	"errors"
	"runtime"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
)

// Statement is one SQL statement on its way to the database.
type Statement struct {
	SQL     string
	Args    []any
	Replica bool // read from a replica
}

// Outcome is what happened to a statement.
type Outcome struct {
	Duration time.Duration
	Err      error
}

// Interceptor observes statements. Before can replace the context, and stop the
// statement by returning an error.
type Interceptor interface {
	Before(ctx context.Context, s *Statement) (context.Context, error)
	After(ctx context.Context, s *Statement, o Outcome)
}

// Observed runs statements through interceptors.
type Observed struct {
	Executor
	Interceptors []Interceptor
	Replica      bool
	Detailed     bool
}

// Error is a failed statement. Its message is the driver's own, unless Detailed
// is set, so SQL only reaches logs and users on request.
type Error struct {
	SQL      string
	Err      error
	Detailed bool
}

func (e *Error) Error() string {
	msg := e.Err.Error()

	// The drivers' messages say only that the table is not there (#301).
	// Migrations run on every database ant migrates (#454), and so does
	// EnsureCreated, so the hint must not send anyone to PostgreSQL alone (#479).
	if undefinedTable(e.Err) {
		msg += "; the table does not exist: create it with EnsureCreated, or with a migration"
	}

	if e.Detailed {
		return msg + " [sql: " + e.SQL + "]"
	}

	return msg
}

// undefinedTable reports whether err is a database's error for a table that
// does not exist, which dialects give as PostgreSQL's code 42P01.
func undefinedTable(err error) bool {
	var e interface{ SQLState() string }
	if errors.As(err, &e) {
		return e.SQLState() == "42P01"
	}

	return dialect.StateOf(err) == "42P01"
}

// Unwrap returns the driver's error.
func (e *Error) Unwrap() error { return e.Err }

// Plain runs statements with no interceptors, and records which one failed.
type Plain struct {
	Executor
	Detailed bool
}

// ExecContext implements Executor.
func (p *Plain) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := p.Executor.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, &Error{query, err, p.Detailed}
	}

	return result, nil
}

// QueryContext implements Executor.
func (p *Plain) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	rows, err := p.Executor.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, &Error{query, err, p.Detailed}
	}

	// Kept so an error the rows end with names the statement too, as a failed
	// insert on MariaDB or SQL Server reports one only then. Settle forgets it.
	statements.put(rows, statement{query, p.Detailed})

	return rows, nil
}

// Wrap returns e with error context, and interceptors if there are any.
func Wrap(e Executor, interceptors []Interceptor, replica, detailed bool) Executor {
	if len(interceptors) == 0 {
		return &Plain{e, detailed}
	}

	return &Observed{e, interceptors, replica, detailed}
}

func (o *Observed) before(ctx context.Context, s *Statement) (context.Context, func(error), error) {
	for i, in := range o.Interceptors {
		next, err := in.Before(ctx, s)
		if err != nil {
			for _, earlier := range o.Interceptors[:i] {
				earlier.After(ctx, s, Outcome{Err: err})
			}

			return ctx, nil, err
		}

		ctx = next
	}

	start := time.Now()

	return ctx, func(err error) {
		outcome := Outcome{Duration: time.Since(start), Err: err}

		if answered, ok := err.(answeredAt); ok {
			outcome = Outcome{Duration: answered.at.Sub(start), Err: answered.err}
		}

		for _, interceptor := range slices.Backward(o.Interceptors) {
			interceptor.After(ctx, s, outcome)
		}
	}, nil
}

// ExecContext implements Executor.
func (o *Observed) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	s := &Statement{SQL: query, Args: args, Replica: o.Replica}

	ctx, done, err := o.before(ctx, s)
	if err != nil {
		return nil, err
	}

	result, err := o.Executor.ExecContext(ctx, s.SQL, s.Args...)
	done(err)

	if err != nil {
		return nil, &Error{s.SQL, err, o.Detailed}
	}

	return result, nil
}

// QueryContext implements Executor.
func (o *Observed) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	s := &Statement{SQL: query, Args: args, Replica: o.Replica}

	ctx, done, err := o.before(ctx, s)
	if err != nil {
		return nil, err
	}

	rows, err := o.Executor.QueryContext(ctx, s.SQL, s.Args...)
	if err != nil {
		done(err)

		return nil, &Error{s.SQL, err, o.Detailed}
	}

	// The outcome waits for the rows: MariaDB's RETURNING and SQL Server's
	// OUTPUT report a failed insert while its rows are read, and PostgreSQL an
	// error on a later row, which After got as a success (#423). The duration
	// still ends when the database answered.
	answered := time.Now()

	hold(rows, s.SQL, o.Detailed, func(err error) { done(answeredAt{err, answered}) })

	return rows, nil
}

// answeredAt is a statement's error with the time the database answered it,
// for an outcome reported once its rows are read.
type answeredAt struct {
	err error
	at  time.Time
}

func (a answeredAt) Error() string {
	if a.err == nil {
		return ""
	}

	return a.err.Error()
}

// held are the outcomes that wait for their rows to be settled, by the rows'
// address: a key that holds no reference, so rows nobody settles can still be
// collected, and a cleanup reports them then.
var held sync.Map // uintptr -> *heldOutcome

type heldOutcome struct {
	once     sync.Once
	dones    []func(error)
	mu       sync.Mutex
	sql      string
	detailed bool
}

func (h *heldOutcome) report(err error) {
	h.once.Do(func() {
		h.mu.Lock()
		dones := h.dones
		h.mu.Unlock()

		// The innermost executor held its outcome first, and reports first,
		// as it did when outcomes were reported at once.
		for _, done := range dones {
			done(err)
		}
	})
}

func hold(rows *sql.Rows, query string, detailed bool, done func(error)) {
	id := uintptr(unsafe.Pointer(rows))

	h, loaded := held.LoadOrStore(id, &heldOutcome{sql: query, detailed: detailed})
	outcome := h.(*heldOutcome)

	outcome.mu.Lock()
	outcome.dones = append(outcome.dones, done)
	outcome.mu.Unlock()

	if !loaded {
		runtime.AddCleanup(
			rows,
			func(id uintptr) {
				if h, ok := held.LoadAndDelete(id); ok {
					h.(*heldOutcome).report(nil)
				}
			},
			id,
		)
	}
}

// Settle reports the outcome of the statement rows came from to the
// interceptors that wait for it, with err, the error the rows ended with: a
// scan's, rows.Err's or Close's. Rows from an executor with no interceptors
// have none waiting. Call it once the rows are read, before or after Close.
func Settle(rows *sql.Rows, err error) {
	if h, ok := held.LoadAndDelete(uintptr(unsafe.Pointer(rows))); ok {
		h.(*heldOutcome).report(err)
	}

	statements.forget(rows)
}

// Failed returns err, the error rows ended with, as an *Error that names the
// statement the rows came from, as an error from QueryContext does: MariaDB's
// RETURNING and SQL Server's OUTPUT report a failed insert only once its rows
// are read, and PostgreSQL an error on a later row. A nil err, one that is an
// *Error already, or rows Settle has forgotten, give err as it is. Call it
// before Settle.
func Failed(rows *sql.Rows, err error) error {
	if err == nil {
		return nil
	}

	if _, ok := errors.AsType[*Error](err); ok {
		return err
	}

	if s, ok := statements.get(rows); ok {
		return &Error{s.sql, err, s.detailed}
	}

	h, ok := held.Load(uintptr(unsafe.Pointer(rows)))
	if !ok {
		return err
	}

	outcome := h.(*heldOutcome)

	return &Error{outcome.sql, err, outcome.detailed}
}

// statement is the query rows came from, for an error they end with.
type statement struct {
	sql      string
	detailed bool
}

// statements are the queries of the rows a Plain executor gave out, by the
// rows' address, until Settle. They are in plain maps under a lock, in shards
// by address, where a sync.Map would allocate on every query.
var statements registry

type registry struct {
	shards [32]struct {
		mu sync.Mutex
		m  map[uintptr]statement
	}
}

func (r *registry) shard(rows *sql.Rows) (*sync.Mutex, *map[uintptr]statement, uintptr) {
	id := uintptr(unsafe.Pointer(rows))
	// Allocations are aligned, so the low bits are the same for every rows.
	s := &r.shards[(id>>6)%uintptr(len(r.shards))]

	return &s.mu, &s.m, id
}

func (r *registry) put(rows *sql.Rows, s statement) {
	mu, m, id := r.shard(rows)
	mu.Lock()

	if *m == nil {
		*m = map[uintptr]statement{}
	}

	(*m)[id] = s
	mu.Unlock()
}

func (r *registry) get(rows *sql.Rows) (statement, bool) {
	mu, m, id := r.shard(rows)
	mu.Lock()
	s, ok := (*m)[id]
	mu.Unlock()

	return s, ok
}

func (r *registry) forget(rows *sql.Rows) {
	mu, m, id := r.shard(rows)
	mu.Lock()
	delete(*m, id)
	mu.Unlock()
}
