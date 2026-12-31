package exec

import (
	"context"
	"database/sql"
	"slices"
	"sync"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/qb"
)

// Statement is one SQL statement on its way to the database.
type Statement struct {
	SQL     string
	Args    []any
	Replica bool // read from a replica
	// Table is the one table the statement reads or writes, from the model ant
	// built it for. It is empty for raw SQL, transaction controls, and a
	// statement that names several tables, such as a join.
	Table string
}

type tableKey struct{}

// WithTable returns ctx naming the table of the statement an Observed runs on
// it next.
func WithTable(ctx context.Context, table string) context.Context {
	return context.WithValue(ctx, tableKey{}, table)
}

// takeTable returns the table WithTable put on ctx, and ctx without it, so a
// statement run on the context an interceptor is given names its own table.
func takeTable(ctx context.Context) (context.Context, string) {
	table, _ := ctx.Value(tableKey{}).(string)
	if table == "" {
		return ctx, ""
	}

	return context.WithValue(ctx, tableKey{}, ""), table
}

type ownReadKey struct{}

// WithOwnRead returns ctx saying whether the reads on it are ant's own, such as a
// read ant repeats for one call, and not ones the application wrote. The N+1
// warning leaves ant's own reads out.
func WithOwnRead(ctx context.Context, own bool) context.Context {
	return context.WithValue(ctx, ownReadKey{}, own)
}

// IsOwnRead reports whether WithOwnRead marked ctx for ant's own reads.
func IsOwnRead(ctx context.Context) bool {
	own, _ := ctx.Value(ownReadKey{}).(bool)

	return own
}

// Outcome is what happened to a statement. For a query, Duration is measured
// until the database answers, but the final After is held until the returned
// rows are closed, so Err also carries an error the driver reports while rows
// are read (a deferred RETURNING/OUTPUT error, a later row, or a scan failure).
type Outcome struct {
	Duration time.Duration
	Err      error
	rows     int64
	counted  bool
}

// Rows returns the rows an INSERT, UPDATE, DELETE or MERGE affected, or the
// rows the caller read from a query, and false for any other statement.
func (o Outcome) Rows() (int64, bool) { return o.rows, o.counted }

// Interceptor observes every statement a context runs, for logging, metrics,
// and tracing. Before can replace the context, and stop the
// statement by returning an error.
//
// Deliberate exception: schema introspection run by EnsureCreated (and the
// live-schema inspection it uses) is not observed. It needs the concrete
// *sql.Rows that schema.Querier returns and is bound to the transaction/
// connection the DDL runs on, while the observing Executor returns the
// exec.Rows seam; routing it through the observer would lose that binding and
// its replica/guarded path. The DDL statements themselves still go through the
// observing ExecContext. TestEnsureCreatedIntrospectionBypassesInterceptors
// pins this boundary.
type Interceptor interface {
	Before(ctx context.Context, s *Statement) (context.Context, error)
	After(ctx context.Context, s *Statement, o Outcome)
}

// Observed runs statements through interceptors.
type Observed struct {
	Executor
	Config
}

// Config says how a context's statements run and how their rows are read.
type Config struct {
	Interceptors []Interceptor
	Replica      bool
	Detailed     bool // put the SQL in an error's message
	LateErrors   bool // dialect.Syntax.LateErrors
	SwapsGUIDs   bool // dialect.Syntax.SwapsGUIDs
	Postgres     bool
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
	return dialect.StateOf(err) == "42P01"
}

// Unwrap returns the driver's error.
func (e *Error) Unwrap() error { return e.Err }

// Bare returns args for the driver, with the value of each secret in its place: a
// driver.Valuer cannot give a value that only the driver can encode, such as a
// netip.Addr. args itself, which interceptors hold, is left as it is.
func Bare(args []any) []any {
	out := args

	for i, arg := range args {
		if p, ok := arg.(*qb.Secret); ok && p != nil {
			arg = *p
		}

		secret, ok := arg.(qb.Secret)
		if !ok {
			continue
		}

		if &out[0] == &args[0] {
			out = slices.Clone(args)
		}

		out[i] = secret.V
	}

	return out
}

// Plain runs statements with no interceptors, and records which one failed.
type Plain struct {
	Executor
	Config
}

// ExecContext implements Executor.
func (p *Plain) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	result, err := p.Executor.ExecContext(ctx, query, Bare(args)...)
	if err != nil {
		return nil, &Error{query, err, p.Detailed}
	}

	return result, nil
}

// QueryContext implements Executor.
func (p *Plain) QueryContext(ctx context.Context, query string, args ...any) (Rows, error) {
	rows, err := p.Executor.QueryContext(ctx, query, Bare(args)...)
	if err != nil {
		return nil, &Error{query, err, p.Detailed}
	}

	rows = p.postgresArrays(rows)

	// Keeping the statement costs each query an allocation, so a database that
	// reports a failure when the statement is sent goes without.
	if p.LateErrors || p.SwapsGUIDs || p.Detailed {
		return p.named(rows, query), nil
	}

	return rows, nil
}

// Wrap returns e with error context, and interceptors if there are any.
func Wrap(e Executor, c Config) Executor {
	if len(c.Interceptors) == 0 {
		return &Plain{e, c}
	}

	return &Observed{e, c}
}

// Observe reports a statement whose operation does not run through an
// Executor, such as database/sql's transaction controls.
func Observe(
	ctx context.Context,
	interceptors []Interceptor,
	detailed bool,
	text string,
	run func(context.Context) error,
) error {
	if len(interceptors) == 0 {
		if err := run(ctx); err != nil {
			return &Error{text, err, detailed}
		}

		return nil
	}

	o := &Observed{Config: Config{Interceptors: interceptors, Detailed: detailed}}
	s := &Statement{SQL: text}

	ctx, start, emit, err := o.before(ctx, s)
	if err != nil {
		return err
	}

	err = run(ctx)
	emit(Outcome{Duration: time.Since(start), Err: err})

	if err != nil {
		return &Error{s.SQL, err, detailed}
	}

	return nil
}

func (o *Observed) before(
	ctx context.Context,
	s *Statement,
) (context.Context, time.Time, func(Outcome), error) {
	for i, in := range o.Interceptors {
		next, err := in.Before(ctx, s)
		if err != nil {
			for _, earlier := range slices.Backward(o.Interceptors[:i]) {
				earlier.After(ctx, s, Outcome{Err: err})
			}

			return ctx, time.Time{}, nil, err
		}

		ctx = next
	}

	start := time.Now()

	emit := func(outcome Outcome) {
		for _, interceptor := range slices.Backward(o.Interceptors) {
			interceptor.After(ctx, s, outcome)
		}
	}

	return ctx, start, emit, nil
}

// ExecContext implements Executor.
func (o *Observed) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	ctx, table := takeTable(ctx)
	s := &Statement{
		SQL:     query,
		Args:    args,
		Replica: o.Replica,
		Table:   table,
	}

	ctx, start, emit, err := o.before(ctx, s)
	if err != nil {
		return nil, err
	}

	result, err := o.Executor.ExecContext(ctx, s.SQL, Bare(s.Args)...)
	outcome := Outcome{Duration: time.Since(start), Err: err}

	if err != nil {
		emit(outcome)

		return nil, &Error{s.SQL, err, o.Detailed}
	}

	switch Operation(s.SQL) {
	case "insert", "update", "delete", "merge":
		if rows, err := result.RowsAffected(); err == nil {
			outcome.rows, outcome.counted = rows, true
		}
	}

	emit(outcome)

	return result, nil
}

// QueryContext implements Executor.
func (o *Observed) QueryContext(ctx context.Context, query string, args ...any) (Rows, error) {
	ctx, table := takeTable(ctx)
	s := &Statement{
		SQL:     query,
		Args:    args,
		Replica: o.Replica,
		Table:   table,
	}

	ctx, start, emit, err := o.before(ctx, s)
	if err != nil {
		return nil, err
	}

	rows, err := o.Executor.QueryContext(ctx, s.SQL, Bare(s.Args)...)

	// Duration ends when the database answers, as the metrics docs state; the
	// error is only known once the rows are read, so the final After is held
	// until the wrapped rows close (#423).
	answered := time.Since(start)

	if err != nil {
		emit(Outcome{Duration: answered, Err: err})

		return nil, &Error{s.SQL, err, o.Detailed}
	}

	// A Reader has read every row by now, and knows when the first came.
	if r, ok := rows.(interface{ AnsweredAt() time.Time }); ok {
		answered = r.AnsweredAt().Sub(start)
	}

	observed := &observedRows{
		Rows: o.postgresArrays(rows),
		finish: func(err error, read int64) {
			emit(Outcome{
				Duration: answered,
				Err:      err,
				rows:     read,
				counted:  true,
			})
		},
	}

	return o.named(observed, s.SQL), nil
}

// observedRows finalizes the interceptor outcome when the rows finish. A
// driver can report an error while the rows are read (MariaDB/SQL Server
// RETURNING/OUTPUT, a later PostgreSQL row, or a scan conversion failure) after
// QueryContext returned nil; the immediate call could not see it (#423).
type observedRows struct {
	Rows
	finish func(err error, read int64)
	once   sync.Once
	err    error
	read   int64
}

func (r *observedRows) Next() bool {
	if r.Rows.Next() {
		r.read++

		return true
	}

	if err := r.Rows.Err(); err != nil {
		r.err = err
	}

	return false
}

func (r *observedRows) Scan(dest ...any) error {
	err := r.Rows.Scan(dest...)
	if err != nil {
		r.err = err
	}

	return err
}

// Columns records a failure so a caller that closes after Columns fails still
// finalizes After with that error.
func (r *observedRows) Columns() ([]string, error) {
	columns, err := r.Rows.Columns()
	if err != nil {
		r.err = err
	}

	return columns, err
}

func (r *observedRows) Close() error {
	closeErr := r.Rows.Close()

	r.once.Do(func() {
		err := r.err
		if err == nil {
			err = r.Rows.Err()
		}

		if err == nil {
			err = closeErr
		}

		r.finish(err, r.read)
	})

	return closeErr
}
