package ant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/track"
)

// txState is an open transaction, shared by nested Tx calls.
type txState struct {
	// tx is the transaction, which ant commits or rolls back, and run is what
	// its statements run on: tx itself, or a handle from UseExecutor, which has
	// no tx and which its owner ends.
	tx  *sql.Tx
	run Executor
	// late stands in for tx in a transaction whose BEGIN goes with its first
	// statement. Only a write that ant opened the transaction for gets one, as
	// CurrentTx has no *sql.Tx to give for it.
	late         exec.LateTx
	done         bool
	interceptors []exec.Interceptor
	detailed     bool
	// writers are the last write of each context with sticky reads that wrote in
	// the transaction, whose windows start again on commit.
	writers   []*atomic.Int64
	writersMu sync.Mutex
	// lost is set when the database ended the transaction on its own, as a
	// deadlock does on MySQL and SQL Server, which ant learns when returning to
	// a savepoint fails. Statements on it are refused, since database/sql would
	// run them outside any transaction, and it can only be rolled back.
	lost error
	// whole says a failed write fails the transaction (AllOrNothing), so writes
	// take no savepoint. failed is set once one did: statements are refused until
	// the savepoint of the Tx it was in is rolled back, or the transaction is.
	whole   bool
	failed  error
	depth   int                     // nested savepoints so far, for naming
	undo    []undoStep              // tracker changes to settle when it ends
	pending []func(context.Context) // observers to run after commit
	// external marks a transaction from UseTx, which its caller ends, so ant
	// never learns whether it committed. open counts the savepoints ant has
	// open in it, whose end ant does see.
	external bool
	open     int
	// writeLocked says the transaction holds the database's write lock from its
	// start, so a row lock in it adds nothing (dialect.BeginLocker). It is unknown,
	// and false, for one from UseTx.
	writeLocked bool
	// ctx is the context the transaction began with, and stop stops the
	// rollback that waits for it to end. taken is the connection ant took for
	// the transaction, given back when it ends.
	ctx  context.Context
	stop func() bool
	// stopped closes once the rollback for an ended context has given the
	// connection back. waited means ended has dealt with that rollback.
	stopped chan struct{}
	waited  bool
	// end is what the driver did with the transaction. The rollback for an
	// ended context sets it too, so ended waits for stopped before reading it.
	end   txEnd
	taken *sql.Conn
	// read runs the transaction's queries on taken past database/sql, if the
	// pool's driver has a Reader.
	read exec.Reader
	// tracked lists the entries the transaction's operations began tracking,
	// which a rollback forgets.
	tracked []trackedRange
}

// trackedRange is the entries one operation in a transaction began tracking:
// those numbered after from and by to. An operation that tracks holds its
// tracker's claim while it runs, so no other operation's entries fall between.
type trackedRange struct {
	tracker  *track.Tracker
	from, to uint64
}

// track notes that an operation began tracking the entries of tracker numbered
// after from and by to. Each operation keeps a range of its own, so a
// savepoint's rollback forgets exactly the operations made since it opened.
func (t *txState) track(tracker *track.Tracker, from, to uint64) {
	if to > from {
		t.tracked = append(t.tracked, trackedRange{tracker, from, to})
	}
}

// forgetTracked forgets the entries the transaction's operations began tracking
// since its range at index from: what they loaded, added, or reached through a
// relation, whose rows the rollback took back, so the next SaveChanges does not
// write them again (#145, #224). What was tracked before stays, with its
// changes, since the tracker cannot tell an edit made inside the transaction
// from one made before it. It writes to tracked entries, so it runs as settle
// does, after the reversal of the rollback.
func (t *txState) forgetTracked(ctx context.Context, from int) {
	ranges := slices.Clone(t.tracked[min(from, len(t.tracked)):])
	t.tracked = t.tracked[:min(from, len(t.tracked))]

	var trackers []*track.Tracker

	for _, r := range ranges {
		if !slices.Contains(trackers, r.tracker) {
			trackers = append(trackers, r.tracker)
		}
	}

	for _, tracker := range trackers {
		do := func() {
			for _, r := range ranges {
				if r.tracker == tracker {
					tracker.ForgetBetween(r.from, r.to)
				}
			}
		}

		if holding(ctx, tracker) {
			do()
		} else {
			tracker.Settle(do)
		}
	}
}

// sees reports whether ant will learn how the changes made in t now end: in a
// transaction of its own always, and in one from UseTx only inside a savepoint
// ant opened, which it releases or rolls back itself.
func (t *txState) sees() bool { return !t.external || t.open > 0 }

// undoStep is one tracker change the transaction settles: undone if it rolls
// back, kept if it commits. A session made inside a transaction has a tracker of
// its own, so each step names the tracker it changes.
type undoStep struct {
	tracker *track.Tracker
	change  track.Change
}

// record hands tracker changes to the transaction the write ran in, s's own or
// the one ctx is bound to, which settles them when it ends. A change made
// outside a transaction stands at once, and is kept, as is one made where ant
// cannot see the transaction end: holding it would keep its history for good.
func (s *state) record(ctx context.Context, changes ...track.Change) {
	t := s.txOf(ctx)

	for _, c := range changes {
		if t == nil || !t.sees() {
			c.Keep()

			continue
		}

		t.undo = append(t.undo, undoStep{s.tracker, c})
	}
}

// recordRestore hands a value-restore closure to the transaction the write
// runs in, so a rollback takes back values a bulk write filled without adding
// the rows to the tracker. Outside a transaction the closure is not retained.
func (s *state) recordRestore(ctx context.Context, restore func()) {
	s.record(ctx, track.Restore(restore))
}

// boundKey is the context.Context key for the transaction a ctx is bound to on
// one pool, by InTx or by ant for a hook. Each pool has its own, so a binding on
// one leaves another's in place.
type boundKey struct {
	pool *sql.DB
}

// binding is a transaction that a ctx carries to every context on its pool.
type binding struct {
	db      *sql.DB
	tx      *txState
	streams *streams
	exec    exec.Executor // runs on the transaction, with no interceptors
}

// InTx returns ctx bound to the transaction h is in. Any context on the same
// connection pool that is in no transaction of its own, such as the root from
// Open, a repository or service built with it, or a session, runs what it is
// given the result for in that transaction: its queries and writes, and its
// SaveChanges and Tx in a savepoint there. A transaction's end settles what
// they did to their trackers, as it does for the transaction's own context.
// Inside Tx, which passes on the caller's ctx, bind it for code that holds
// another context:
//
//	db.Tx(ctx, func(tx *AppDB) error {
//		ctx := ant.InTx(ctx, tx)
//
//		return accounts.Close(ctx, id) // holds db, runs in tx
//	})
//
// The ctx a hook gets is bound to the transaction of its write already. A
// context in a transaction of its own, or on a connection from UseConn, keeps
// to it. Given h in no transaction, InTx returns ctx bound to none, so what it
// runs goes to the pool, as for writing what must stay if the transaction rolls
// back. A ctx is bound to one transaction, which runs one statement at a time,
// so goroutines that share the ctx take turns, as with tx. Once the transaction
// ends, statements given the ctx fail with ErrTxDone or sql.ErrTxDone rather
// than run outside it (#144, #146).
func InTx(ctx context.Context, h Handle) context.Context {
	s := h.context().state

	switch {
	case s == nil:
		return ctx
	case s.tx == nil:
		return context.WithValue(ctx, boundKey{s.db}, (*binding)(nil))
	}

	return s.bound(ctx)
}

// bound returns ctx bound to the transaction s is in, or ctx outside one.
func (s *state) bound(ctx context.Context) context.Context {
	if s.tx == nil {
		return ctx
	}

	return s.bind(ctx, s.tx, s.streams, s.exec)
}

// bind returns ctx bound to t, which runs statements through e.
func (s *state) bind(
	ctx context.Context,
	t *txState,
	on *streams,
	e exec.Executor,
) context.Context {
	return context.WithValue(ctx, boundKey{s.db}, &binding{s.db, t, on, bare(e)})
}

// bare returns e without the interceptors and error detail it was wrapped in,
// for a context that wraps it in its own, keeping a savepoint's guard.
func bare(e exec.Executor) exec.Executor {
	switch e := e.(type) {
	case savepointExec:
		return savepointExec{bare(e.Executor), e.sp}
	case *exec.Plain:
		return e.Executor
	case *exec.Observed:
		return e.Executor
	}

	return e
}

// boundOn returns the transaction ctx is bound to, if it is one on pool.
func boundOn(ctx context.Context, pool *sql.DB) *binding {
	b, _ := ctx.Value(boundKey{pool}).(*binding)
	if b == nil || b.db != pool {
		return nil
	}

	return b
}

// boundIn returns the transaction ctx binds s to: one on s's pool, when s is in
// no transaction of its own and on no connection from UseConn.
func (s *state) boundIn(ctx context.Context) *binding {
	if s == nil || s.tx != nil || s.conn != nil {
		return nil
	}

	return boundOn(ctx, s.db)
}

// txOf returns the transaction s runs in for ctx: its own, the one ctx binds it
// to, or nil.
func (s *state) txOf(ctx context.Context) *txState {
	if s.tx != nil {
		return s.tx
	}

	if b := s.boundIn(ctx); b != nil {
		return b.tx
	}

	return nil
}

// streamsOf returns the count of Each loops on the connection s runs on for ctx.
func (s *state) streamsOf(ctx context.Context) *streams {
	if b := s.boundIn(ctx); b != nil {
		return b.streams
	}

	return s.streams
}

// joined returns s as a context of the transaction ctx binds it to, so that its
// writes take savepoints there and the transaction's end settles its tracker,
// or s itself. It keeps s's tracker, settings and interceptors.
func (s *state) joined(ctx context.Context) *state {
	b := s.boundIn(ctx)
	if b == nil {
		return s
	}

	c := *s
	c.tx, c.streams, c.begun = b.tx, b.streams, nil
	c.exec = exec.Wrap(b.exec, s.settings.running(false))

	return &c
}

// routed runs a context's statements on its pool, or in the transaction ctx is
// bound to when that is one on the same pool.
type routed struct {
	pool *sql.DB
	exec.Executor
}

func (r routed) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if b := boundOn(ctx, r.pool); b != nil {
		return b.exec.ExecContext(ctx, query, args...)
	}

	return r.Executor.ExecContext(ctx, query, args...)
}

func (r routed) QueryContext(ctx context.Context, query string, args ...any) (exec.Rows, error) {
	if b := boundOn(ctx, r.pool); b != nil {
		return b.exec.QueryContext(ctx, query, args...)
	}

	return r.Executor.QueryContext(ctx, query, args...)
}

// wroteFrom notes a context that wrote in the transaction, by its last write.
func (t *txState) wroteFrom(lastWrite *atomic.Int64) {
	t.writersMu.Lock()
	defer t.writersMu.Unlock()

	if !slices.Contains(t.writers, lastWrite) {
		t.writers = append(t.writers, lastWrite)
	}
}

// startWindows starts the sticky window again, after the commit, for s, which began
// the transaction, and for each other context that wrote in it through InTx.
func (t *txState) startWindows(s *state) {
	t.writersMu.Lock()
	defer t.writersMu.Unlock()

	if len(t.writers) == 0 {
		return
	}

	now := time.Now().UnixNano()

	for _, lastWrite := range t.writers {
		lastWrite.Store(now)
	}

	s.lastWrite.Store(now)
}

// committed keeps the tracker changes the transaction made and runs what was
// waiting for the commit.
func (t *txState) committed(ctx context.Context) {
	steps := t.undo
	t.undo, t.tracked = nil, nil

	settle(ctx, steps, track.Change.Keep)

	pending := t.pending
	t.pending = nil

	for _, f := range pending {
		f(ctx)
	}
}

// settle runs each step's change, by tracker, in the order given. It writes to
// tracked entries, so each tracker's run while it is claimed: at once if ctx's
// operation holds it, and otherwise through Tracker.Settle, which never waits.
func settle(ctx context.Context, steps []undoStep, run func(track.Change)) {
	var trackers []*track.Tracker

	for _, step := range steps {
		if !slices.Contains(trackers, step.tracker) {
			trackers = append(trackers, step.tracker)
		}
	}

	for _, tracker := range trackers {
		var work []track.Change

		for _, step := range steps {
			if step.tracker == tracker {
				work = append(work, step.change)
			}
		}

		do := func() {
			for _, c := range work {
				run(c)
			}
		}

		if holding(ctx, tracker) {
			do()
		} else {
			tracker.Settle(do)
		}
	}
}

// txOptions holds what TxOption configures.
type txOptions struct {
	sql sql.TxOptions
	// attempts is zero until Attempts sets it, which leaves the context's retry
	// policy in force.
	attempts int
	whole    bool
	// late lets BEGIN go with the first statement, where the driver can do that.
	late bool
}

// TxOption configures a transaction.
type TxOption func(*txOptions)

func resolveTx(options []TxOption) txOptions {
	var o txOptions

	for _, option := range options {
		option(&o)
	}

	return o
}

// Isolation sets the transaction isolation level.
func Isolation(level sql.IsolationLevel) TxOption {
	return func(o *txOptions) { o.sql.Isolation = level }
}

// ReadOnly makes the transaction read-only.
func ReadOnly() TxOption { return func(o *txOptions) { o.sql.ReadOnly = true } }

// AllOrNothing makes a write that fails fail the whole transaction. The rest of
// f's statements return ErrTxDone, and Tx rolls back and returns the write's error
// even if f does not. Without it, SaveChanges and other writes of several
// statements take a savepoint, so that f can go on after one fails. This spares
// those savepoints, which are two round trips each, for the usual f that returns
// the first error it gets.
//
// A failed read fails nothing, and Raw(...).All and First are reads, even of SQL that
// writes and returns its rows. Return their errors from f, as without the option.
//
// A Tx inside f is still a savepoint, so a write that fails in it fails only that
// one, if f does not return its error. Given to a Tx inside a transaction, the
// option holds until that Tx ends.
func AllOrNothing() TxOption { return func(o *txOptions) { o.whole = true } }

// child returns a context state bound to a transaction.
func (s *state) child(t *txState) *state {
	c := *s

	// A transaction ant begins on a context from UseConn is on that connection,
	// so it shares its count of Each loops. Any other has a connection of its
	// own.
	if t.external || c.conn == nil {
		c.streams = newStreams(s.dialect)
	}

	var to exec.Executor = txExec{t, dialect.SyntaxOf(s.dialect).RetryEndsTx}

	// One that ant begins has its settings already.
	if set := s.settings.setTx(); set != nil && t.external {
		to = exec.SettingTx(to, set)
	}

	c.exec = exec.Wrap(c.streams.guard(to), s.settings.running(false))
	c.tx = t

	return &c
}

// beginner starts transactions, on the pool or on one connection.
type beginner interface {
	BeginTx(ctx context.Context, options *sql.TxOptions) (*sql.Tx, error)
}

func (s *state) starter() beginner {
	if s.conn != nil {
		return s.conn
	}

	return s.db
}

// begin starts a transaction that ant ends itself. go-mssqldb, as of v1.11.2,
// rolls back with the context the transaction began with, and if that context
// has ended, it leaves a goroutine reading the connection after the connection
// went back to the pool, where the next statement on it races that goroutine.
// So the transaction begins on a context that does not end, on a connection
// taken with ctx, which still bounds the wait for one. Its statements run with
// their own contexts, and if ctx ends first, the transaction is rolled back
// from a goroutine of its own, as database/sql would do, but with a context the
// driver can finish on.
func (s *state) begin(ctx context.Context, o txOptions) (*txState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// On a context from UseConn, the connection may be streaming an Each loop's
	// rows, and could not begin.
	if err := s.streams.check(); err != nil {
		return nil, err
	}

	t := &txState{
		ctx:          ctx,
		writeLocked:  s.settings.beginLocks && !o.sql.ReadOnly,
		interceptors: s.settings.interceptors,
		detailed:     s.settings.detailed,
		whole:        o.whole,
	}

	on := s.starter()

	if s.conn == nil {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return nil, err
		}

		t.taken, on = conn, conn

		// The settings are made in the transaction before it is used.
		if start := exec.LateStarterOf(s.db); start != nil && o.late && s.settings.setTx() == nil {
			t.late = start(conn)
		} else {
			t.read = exec.ReaderOf(s.db)
		}
	}

	var tx *sql.Tx

	begun := false

	defer func() {
		if begun {
			return
		}

		if tx != nil {
			_ = tx.Rollback()
		}

		t.giveBack()
	}()

	err := exec.Observe(
		ctx,
		t.interceptors,
		t.detailed,
		"BEGIN",
		func(ctx context.Context) error {
			if t.late != nil {
				return nil
			}

			var err error

			tx, err = on.BeginTx(context.WithoutCancel(ctx), &o.sql)

			return err
		},
	)
	if err != nil {
		return nil, err
	}

	if set := s.settings.setTx(); set != nil {
		if err := set(ctx, exec.Tx(tx)); err != nil {
			return nil, err
		}
	}

	begun = true

	if tx != nil {
		t.tx, t.run = tx, tx
	}

	t.stopped = make(chan struct{})

	t.stop = context.AfterFunc(ctx, func() {
		defer close(t.stopped)

		_ = t.rollbackNow(withoutClaims{context.WithoutCancel(ctx)})

		t.giveBack()
	})

	return t, nil
}

// joinCleanup returns err unchanged when the cleanup after it (a rollback, or
// closing rows or a pool) succeeded, so a caller sees the error it was given,
// and err == ErrX still holds (#426). Only a failed cleanup is joined to it.
func joinCleanup(err, cleanup error) error {
	if cleanup == nil {
		return err
	}

	return errors.Join(err, cleanup)
}

// commit commits the transaction, gives back its connection, and then keeps
// its changes in the tracker and runs its observers, even when an interceptor
// panics after the commit. If the context it began with has ended, it rolls
// back instead, as database/sql does. A transaction from UseTx began
// elsewhere, and has neither.
func (t *txState) commit(ctx context.Context, s *state) error {
	defer func() {
		if t.end == txCommitted {
			t.startWindows(s)

			t.committed(ctx)
		}
	}()

	defer t.giveBack()

	if t.ended() {
		return joinCleanup(t.ctx.Err(), t.rollback(ctx))
	}

	defer t.rollbackIfOpen()

	return exec.Observe(
		ctx,
		t.interceptors,
		t.detailed,
		"COMMIT",
		func(context.Context) error {
			if err := t.ctx.Err(); err != nil {
				t.end = txRolledBack

				return joinCleanup(err, t.ending().Rollback())
			}

			err := t.ending().Commit()

			t.end = txCommitted

			if err != nil {
				t.end = txRolledBack
			}

			return err
		},
	)
}

// txEnd is what the driver did with a transaction.
type txEnd uint8

const (
	txOpen txEnd = iota
	txCommitted
	txRolledBack
)

// rollbackIfOpen rolls back a transaction the driver has not ended, as when an
// interceptor panics before COMMIT or ROLLBACK runs.
func (t *txState) rollbackIfOpen() {
	if t.end == txOpen {
		t.end = txRolledBack
		_ = t.ending().Rollback()
	}
}

// ending returns what ends the transaction.
func (t *txState) ending() interface {
	Commit() error
	Rollback() error
} {
	if t.late != nil {
		return t.late
	}

	return t.tx
}

// ended stops the rollback that waits for the context the transaction began
// with, and reports whether that context has ended. If that rollback has begun,
// it waits for it, so the connection is back in the pool when Tx returns.
func (t *txState) ended() bool {
	if t.stop == nil {
		return false
	}

	if !t.waited {
		t.waited = true

		if !t.stop() {
			<-t.stopped
		}
	}

	return t.ctx.Err() != nil
}

// rollback rolls the transaction back and gives back its connection. A
// transaction that is already over, as when its context ended, is not an error.
func (t *txState) rollback(ctx context.Context) error {
	defer t.giveBack()

	t.ended()

	if t.end != txOpen {
		return nil
	}

	return t.rollbackNow(context.WithoutCancel(ctx))
}

// rollbackNow rolls back without checking the context watcher or returning the
// connection. The watcher uses it itself, and rollback uses it after stopping
// or waiting for the watcher.
//
// Once the context the transaction began with has ended, the driver has taken
// the connection, as pgx does when a statement's context ends, so its ROLLBACK
// fails with the close, though nothing could commit: the server rolled the
// transaction back with the connection. That error is not the ROLLBACK's
// outcome, or interceptors count a transaction the context ended twice (#571).
// A driver's error while the context is live is its outcome, as before.
func (t *txState) rollbackNow(ctx context.Context) error {
	defer t.rollbackIfOpen()

	err := exec.Observe(
		ctx,
		t.interceptors,
		t.detailed,
		"ROLLBACK",
		func(context.Context) error {
			t.end = txRolledBack

			err := t.ending().Rollback()

			if t.ctx.Err() != nil {
				return nil
			}

			return err
		},
	)

	if err != nil && !errors.Is(err, sql.ErrTxDone) {
		return err
	}

	return nil
}

// giveBack returns the connection ant took for the transaction to the pool,
// once the transaction has let go of it. Doing so twice does nothing.
func (t *txState) giveBack() {
	if t.taken != nil {
		_ = t.taken.Close()
	}
}

// rollsBackCanceled reports whether a write of one statement with ctx needs a
// transaction for the server to undo it when ctx ends (WithRollbackOnCancel).
func (s *state) rollsBackCanceled(ctx context.Context) bool {
	return s.settings.cancelable && s.settings.autoTx && ctx.Done() != nil && s.txOf(ctx) == nil &&
		dialect.SyntaxOf(s.dialect).FinishesCanceled
}

// transact runs write. With several set, it uses a transaction of its own, or
// a savepoint in an open one, so that it either finishes or leaves no trace. A
// ctx bound to a transaction on s's pool puts it in that one.
func (s *state) transact(ctx context.Context, several bool, write func(exec.Executor) error) error {
	return s.transactHooked(
		ctx,
		several,
		false,
		func(_ context.Context, to exec.Executor) error { return write(to) },
		nil,
	)
}

// asGiven runs a statement that ant leaves as it is, as one of Raw: it takes no
// transaction for it, not even for WithRollbackOnCancel, since it may begin or end
// one. In a transaction of AllOrNothing, one that fails fails the transaction.
func (s *state) asGiven(ctx context.Context, run func(exec.Executor) error) error {
	if !s.wholly(ctx) {
		return run(s.exec)
	}

	return s.transact(ctx, false, run)
}

// alone is the executor of a write that is one statement and has no transaction
// around it, so it can't become several.
type alone struct{ exec.Executor }

// errSplit says that a write that ran alone needs more than one statement. Nothing
// was sent.
var errSplit = errors.New("ant: the write needs several statements")

// transactOne is transact for a write of several rows. If they go in one statement,
// and the database writes all of a statement or none of it, it opens no transaction,
// which spares two round trips. In an open transaction it takes a savepoint all the
// same, since the caller may handle the error and go on.
//
// Only PostgreSQL qualifies. MySQL and MariaDB finish a statement whose context has
// ended (#686), and on SQL Server and SQLite a trigger can fail a statement and
// leave rows it wrote (#838).
func (s *state) transactOne(
	ctx context.Context,
	one bool,
	write func(exec.Executor) error,
) error {
	if one && s.txOf(ctx) == nil && dialect.SyntaxOf(s.dialect).WholeStatements {
		err := s.transact(ctx, false, func(to exec.Executor) error { return write(alone{to}) })
		if !errors.Is(err, errSplit) {
			return err
		}
	}

	return s.transact(ctx, true, write)
}

// transactHooked is transact for a write whose hooks run, if hooked: write gets
// ctx bound to the transaction it runs in, so that what a hook runs with it,
// through any context on the pool, sees the write and waits on none of its
// locks (#144). Once the write has succeeded, and its own transaction, if it
// opened one, has committed, it runs after, if set, with ctx. It does so even
// when an interceptor panics after that COMMIT, as a Tx keeps its tracker
// changes and observers then (decision 226).
func (s *state) transactHooked(
	ctx context.Context,
	several, hooked bool,
	write func(context.Context, exec.Executor) error,
	after func(context.Context),
) error {
	s = s.joined(ctx)

	inner := ctx

	if hooked {
		inner = s.bound(ctx)
	}

	several = several || s.rollsBackCanceled(ctx)
	whole := s.tx != nil && s.tx.whole

	if whole || !several || !s.settings.autoTx {
		run := func() error { return write(inner, s.exec) }

		if whole {
			run = func() error {
				return s.orFail(ctx, func() error { return write(inner, s.exec) })
			}
		}

		err := run()

		s.wrote(ctx)

		if err != nil {
			return err
		}

		if after != nil {
			after(ctx)
		}

		return nil
	}

	if s.tx != nil {
		err := s.savepoint(ctx, func() error { return write(inner, s.exec) })

		s.wrote(ctx)

		if err != nil {
			return err
		}

		if after != nil {
			after(ctx)
		}

		return nil
	}

	// A hook could ask for the *sql.Tx.
	t, err := s.begin(ctx, txOptions{late: !hooked})
	if err != nil {
		return err
	}

	// The write runs as a Tx's would: a failure that ends the transaction stops
	// what follows. Hooks get the state a Tx gives, whose Each loops also guard
	// the connection; a write with none runs no loop, so it skips that copy.
	run := exec.Wrap(
		txExec{t, dialect.SyntaxOf(s.dialect).RetryEndsTx},
		s.settings.running(false),
	)

	if hooked {
		in := s.child(t)
		inner = in.bound(ctx)
		run = in.exec
	}

	// What a hook did through its bound ctx is settled with the write: the
	// tracker changes of its writes, and the entities it began tracking. A write
	// that panics is rolled back as one that fails.
	err = orUndo(
		func() error { return write(inner, run) },
		func() {
			t.abort(ctx)
			_ = t.rollback(ctx)
		},
	)
	if err != nil {
		t.abort(ctx)

		return joinCleanup(err, t.rollback(ctx))
	}

	defer func() {
		if after != nil && t.end == txCommitted {
			after(ctx)
		}
	}()

	// SaveChanges records its write on the parent before opening this
	// transaction. Refresh the window on commit even if no hook wrote
	// through the child and the original window has already expired.
	if s.settings.sticky > 0 {
		t.wroteFrom(s.lastWrite)
	}

	if err := t.commit(ctx, s); err != nil {
		t.abort(ctx)

		return err
	}

	return nil
}

// nestedTx runs f in a savepoint, honouring the options it was given. A
// savepoint cannot carry options of its own: read-only is the one PostgreSQL
// allows to change inside a transaction, until the savepoint ends, and an
// isolation level cannot change there at all. Dropping either silently would
// remove a guard exactly when the caller believed it was adding one, so a
// database that cannot change read-only there returns ErrUnsupported.
func (s *state) nestedTx[DB any](ctx context.Context, f func(tx *DB) error, o txOptions) error {
	if o.sql.Isolation != 0 {
		return ErrNestedIsolation
	}

	if o.sql.ReadOnly && !dialect.Supports(s.dialect, dialect.ReadOnlyInTx) {
		return fmt.Errorf("%w: %s on %s", ErrUnsupported, dialect.ReadOnlyInTx, s.dialect.Name())
	}

	was := s.tx.whole
	s.tx.whole = was || o.whole

	defer func() { s.tx.whole = was }()

	if !o.sql.ReadOnly {
		return s.savepoint(ctx, func() error { return f(s.self.(*DB)) })
	}

	return s.savepoint(ctx, func() error {
		if _, err := s.exec.ExecContext(ctx, "SET TRANSACTION READ ONLY"); err != nil {
			return err
		}

		return f(s.self.(*DB))
	})
}

// savepoint runs body in a savepoint ant opens in the transaction s is in. A body
// that panics is rolled back as one that fails, since a caller that recovers can
// go on to commit the transaction (#779).
func (s *state) savepoint(ctx context.Context, body func() error) error {
	sp, err := s.openSavepoint(ctx)
	if err != nil {
		return err
	}

	return orUndo(
		func() error {
			if err := body(); err != nil {
				return joinCleanup(err, s.rollbackSavepoint(ctx, sp))
			}

			return s.releaseSavepoint(ctx, sp)
		},
		func() { s.undoSavepoint(ctx, sp) },
	)
}

// orUndo runs body, and undo if body doesn't return. That is when it panics, and when
// it ends its goroutine, as t.FailNow does and so every failed require in a test:
// recover says nothing of that, and a transaction left open would keep its locks and
// its connection, for the next test to wait for. The panic goes on once undo ran.
func orUndo(body func() error, undo func()) error {
	returned := false

	defer func() {
		if !returned {
			undo()
		}
	}()

	err := body()
	returned = true

	return err
}

// orFail runs the body of a write in a transaction of AllOrNothing, which fails
// with it.
func (s *state) orFail(ctx context.Context, body func() error) error {
	root := s.tx
	before := root.here()

	err := orUndo(body, func() { root.fail(ctx, before, errWritePanic) })
	if err != nil {
		root.fail(ctx, before, err)
	}

	return err
}

// wholly reports whether a write with ctx is in a transaction of AllOrNothing,
// which has no savepoint to undo the write to, so it can't run again another way.
func (s *state) wholly(ctx context.Context) bool {
	t := s.joined(ctx).tx

	return t != nil && t.whole
}

// errWritePanic is why a transaction of AllOrNothing failed when a write
// panicked.
var errWritePanic = errors.New("it panicked")

// fail records that a write failed in a transaction of AllOrNothing, and takes
// back what ant noted of it.
func (t *txState) fail(ctx context.Context, before *savepointState, cause error) {
	t.returnTo(ctx, before)

	if t.failed == nil {
		t.failed = fmt.Errorf(
			"%w: a write in it failed, with ant.AllOrNothing: %w",
			ErrTxDone,
			cause,
		)
	}
}

// broken returns why no statement can run in the transaction, or nil.
func (t *txState) broken() error {
	if t.lost != nil {
		return t.lost
	}

	return t.failed
}

// here returns a savepointState of where the transaction stands, with no
// savepoint of the database's behind it.
func (t *txState) here() *savepointState {
	return &savepointState{
		mark:    len(t.undo),
		waiting: len(t.pending),
		tracked: len(t.tracked),
	}
}

// returnTo takes back the tracker changes and observers since sp, and forgets
// what the transaction began tracking. A savepoint opened before sp and ended
// first has taken these back already.
func (t *txState) returnTo(ctx context.Context, sp *savepointState) {
	t.rollbackTo(ctx, min(sp.mark, len(t.undo)))
	t.forgetTracked(ctx, sp.tracked)
	t.pending = t.pending[:min(sp.waiting, len(t.pending))]
}

// savepointState is a savepoint ant opened in a transaction: by a nested Tx or
// a write, which ends it when its body returns, or by Begin, whose context ends
// it with Commit or Rollback. mark, waiting, and tracked are where the
// transaction's tracker changes, observers, and tracked entries stood when it
// opened. ctx is the context Begin opened it with, without its tracker claims.
type savepointState struct {
	name    string
	ctx     context.Context
	mark    int
	waiting int
	tracked int
	done    bool
	// closed is set once ending it has begun, so open counts it only once when
	// an interceptor panics during that and it is rolled back.
	closed bool
}

// close stops counting sp among the open savepoints of the transaction t.
func (sp *savepointState) close(t *txState) {
	if !sp.closed {
		sp.closed = true
		t.open--
	}
}

// openSavepoint opens a savepoint in s's transaction.
func (s *state) openSavepoint(ctx context.Context) (*savepointState, error) {
	root := s.tx
	root.depth++
	name := fmt.Sprintf("ant_sp_%d", root.depth)

	save, _, _ := dialect.SyntaxOf(s.dialect).SavepointCommands()
	if _, err := s.exec.ExecContext(ctx, save+name); err != nil {
		return nil, err
	}

	root.open++

	sp := root.here()
	sp.name = name

	return sp, nil
}

// rollbackSavepoint returns the transaction to sp, and takes back the tracker
// changes and observers since it opened, and forgets what it began tracking.
func (s *state) rollbackSavepoint(ctx context.Context, sp *savepointState) error {
	root := s.tx
	sp.close(root)

	root.returnTo(ctx, sp)

	// A write that failed did so after sp opened, or it could not have opened.
	root.failed = nil

	// The caller's context may be cancelled, and the transaction must still
	// return to the savepoint.
	_, back, _ := dialect.SyntaxOf(s.dialect).SavepointCommands()
	_, err := s.exec.ExecContext(context.WithoutCancel(ctx), back+sp.name)
	sp.done = true

	// The savepoint is gone only if the transaction is: a deadlock on MySQL or
	// SQL Server rolls the whole of it back.
	if err != nil {
		root.lose(ctx, err)

		return root.lost
	}

	return nil
}

// undoSavepoint returns the transaction to sp after a panic. If an interceptor
// panics during that too, the transaction may still hold the work since sp, so
// it can only be rolled back.
func (s *state) undoSavepoint(ctx context.Context, sp *savepointState) {
	defer func() {
		if !sp.done {
			s.tx.lose(ctx, errSavepointPanic)
		}
	}()

	_ = s.rollbackSavepoint(ctx, sp)
}

// errSavepointPanic is why a transaction is lost when returning to a savepoint
// panicked.
var errSavepointPanic = errors.New("returning to a savepoint panicked")

// txExec runs statements in a transaction, and refuses them once the database
// has ended it. With ends set, a deadlock or serialization failure ends it, as
// on MySQL and SQL Server.
type txExec struct {
	t    *txState
	ends bool
}

func (e txExec) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := e.t.broken(); err != nil {
		return nil, err
	}

	if e.t.late != nil {
		result, err := e.t.late.ExecContext(ctx, query, args...)

		return result, e.check(ctx, err)
	}

	result, err := e.t.run.ExecContext(ctx, query, args...)

	return result, e.check(ctx, err)
}

func (e txExec) QueryContext(ctx context.Context, query string, args ...any) (exec.Rows, error) {
	if err := e.t.broken(); err != nil {
		return nil, err
	}

	if e.t.late != nil {
		rows, err := e.t.late.QueryContext(ctx, query, args...)

		return rows, e.check(ctx, err)
	}

	if rows, ok, err := e.t.read.InTx(ctx, e.t.taken, query, args); ok {
		return rows, e.check(ctx, err)
	}

	rows, err := e.t.run.QueryContext(ctx, query, args...)

	return rows, e.check(ctx, err)
}

// check records a failure that ended the transaction, and returns err.
func (e txExec) check(ctx context.Context, err error) error {
	if err != nil && e.ends && IsRetryable(err) {
		e.t.lose(ctx, err)
	}

	return err
}

// lose records that the database ended the transaction, and forgets what it
// did: its tracker changes are undone and its observers never run.
func (t *txState) lose(ctx context.Context, cause error) {
	if t.lost != nil {
		return
	}

	t.lost = fmt.Errorf("%w: the database ended it: %w", ErrTxDone, cause)
	t.rollbackTo(ctx, 0)
	t.pending = nil
}

// releaseSavepoint ends sp, keeping its changes in the transaction. If the
// release fails, as when ctx has ended, it returns to sp instead: the caller is
// told the work failed, so the transaction must not commit it. Nor is what a
// failed write is part of kept, with AllOrNothing.
func (s *state) releaseSavepoint(ctx context.Context, sp *savepointState) error {
	root := s.tx

	if failed := root.failed; failed != nil {
		return joinCleanup(failed, s.rollbackSavepoint(ctx, sp))
	}

	sp.close(root)

	_, _, release := dialect.SyntaxOf(s.dialect).SavepointCommands()
	if release != "" {
		if _, err := s.exec.ExecContext(ctx, release+sp.name); err != nil {
			// Nothing is left to return to in a transaction the database ended.
			if root.lost != nil {
				sp.done = true

				return err
			}

			return joinCleanup(err, s.rollbackSavepoint(ctx, sp))
		}
	}

	sp.done = true

	if !root.sees() {
		// What the savepoint kept is now the caller's transaction's, whose end
		// ant does not see: its changes stand, and its observers never run.
		mark := min(sp.mark, len(root.undo))
		steps := slices.Clone(root.undo[mark:])
		root.undo = root.undo[:mark]
		root.pending = root.pending[:min(sp.waiting, len(root.pending))]
		root.tracked = root.tracked[:min(sp.tracked, len(root.tracked))]

		settle(ctx, steps, track.Change.Keep)
	}

	return nil
}

// savepointExec runs the statements of a context from Begin inside a
// transaction, and refuses them once its savepoint has ended, as a *sql.Tx does
// once it has, rather than running them in the outer transaction.
type savepointExec struct {
	exec.Executor
	sp *savepointState
}

func (e savepointExec) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	if e.sp.done {
		return nil, ErrTxDone
	}

	return e.Executor.ExecContext(ctx, query, args...)
}

func (e savepointExec) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (exec.Rows, error) {
	if e.sp.done {
		return nil, ErrTxDone
	}

	return e.Executor.QueryContext(ctx, query, args...)
}

// rollbackTo undoes the tracker changes made since mark, newest first.
func (t *txState) rollbackTo(ctx context.Context, mark int) {
	steps := slices.Clone(t.undo[mark:])
	t.undo = t.undo[:mark]

	slices.Reverse(steps)
	settle(ctx, steps, track.Change.Undo)
}

// abort forgets everything the transaction did, and what it began tracking.
func (t *txState) abort(ctx context.Context) {
	t.rollbackTo(ctx, 0)
	t.forgetTracked(ctx, 0)
	t.pending = nil
	t.done = true
}

// Attempts retries a transaction that fails with an error IsRetryable accepts, such
// as a deadlock, up to n runs in all, waiting a little longer each time. f must be safe
// to run again, so it should not change anything outside the database. The
// rollback of a failed attempt forgets what it loaded or added, as every
// rollback does, so the next attempt reads its rows afresh. An entity tracked
// before the transaction gets back the values it held when the failed attempt
// began, so an edit f makes to it is made once, not once per attempt. For this
// call
// it replaces the policy of WithRetry, which the other options leave in force,
// and f runs once for an n below 2.
func Attempts(n int) TxOption { return func(o *txOptions) { o.attempts = max(n, 1) } }

// Tx runs f in a transaction, passing a context of the same type bound to it.
// The transaction commits if f returns nil, and rolls back if it returns an
// error, panics, or ends its goroutine, as a failed require in a test does. When
// the rollback succeeds, f's error comes back unchanged; the rollback's error is
// joined to it only if the rollback fails too. Inside a transaction, Tx uses a
// savepoint instead, so only the inner part rolls back. There ReadOnly holds until
// the savepoint ends, and returns ErrUnsupported on a database that cannot change
// it once a transaction has begun; Isolation returns ErrNestedIsolation.
//
// The context shares this one's tracker. A rollback, or a panic, forgets every
// entity the transaction began tracking, by a load, an Add, or a relation, so
// the next SaveChanges does not write again what the rollback took back. An
// entity tracked before the transaction stays: the rollback restores the
// tracker's view of what was saved, and takes back the keys, timestamps, and
// versions the saves wrote into it, so its changes, including those made inside
// f, are pending again. Load inside f what f changes.
//
// A transaction is one connection, which runs one statement at a time, so use
// tx from one goroutine at a time, as with a *sql.Tx: goroutines that share it
// take turns. Give each goroutine a transaction of its own to work at once.
//
// f is given the caller's ctx, so code that holds another context, such as the
// root, runs outside the transaction unless given ant.InTx(ctx, tx). Given a
// ctx bound to a transaction already, Tx is a savepoint in that one.
func (c *Context) Tx[DB any](ctx context.Context, f func(tx *DB) error, options ...TxOption) error {
	s := c.state
	if s == nil {
		return ErrNotOpen
	}

	if _, ok := s.self.(*DB); !ok {
		return fmt.Errorf("%w: %T", ErrTxType, new(DB))
	}

	// Given a ctx bound to a transaction on its pool, Tx is a savepoint there,
	// with f given a context of that transaction (#146).
	if joined := s.joined(ctx); joined != s {
		if _, err := bindState[DB](joined); err != nil {
			return err
		}

		s = joined
	}

	if s.tx != nil {
		return s.nestedTx(ctx, f, resolveTx(options))
	}

	o := resolveTx(options)

	if o.attempts == 0 {
		o.attempts = max(s.settings.retry.Attempts, 1)
	}

	for attempt := 1; ; attempt++ {
		// An entity tracked before the transaction keeps what f changes in it,
		// so the values it holds are put back before a retry: kept, f run again
		// added to them twice (#149). Only an attempt that can be retried needs
		// them.
		var held []heldEntity

		if attempt < o.attempts {
			held = hold(s.tracker)
		}

		// The rollback of a failed attempt forgets what it brought into the
		// tracker, so f, run again, loads and adds afresh: kept, the next
		// attempt would read the instances it changed, and insert what it
		// added twice.
		err := runTx(ctx, s, o, f)
		if err == nil || attempt >= o.attempts || !IsRetryable(err) {
			return err
		}

		for _, h := range held {
			h.value.Set(h.was)
		}

		if waited := backoff(ctx, attempt); waited != nil {
			return errors.Join(err, waited)
		}
	}
}

// heldEntity is a tracked entity's value as an attempt found it.
type heldEntity struct {
	value, was reflect.Value
}

// hold copies the value of each entity tracker holds, to put back before a
// retry. A copy is shallow: a slice or map the entity holds is shared, so an
// append to a slice is taken back, and a change to an element in place is not.
func hold(tracker *track.Tracker) []heldEntity {
	if tracker == nil {
		return nil
	}

	entries := tracker.Entries()
	held := make([]heldEntity, 0, len(entries))

	for _, e := range entries {
		value := reflect.NewAt(e.Model.Type, e.Entity).Elem()
		was := reflect.New(e.Model.Type).Elem()
		was.Set(value)
		held = append(held, heldEntity{value, was})
	}

	return held
}

// backoff waits a little longer each attempt, with jitter, so that two conflicting
// transactions separate.
func backoff(ctx context.Context, attempt int) error {
	wait := time.Duration(attempt) * retryDelay

	wait += rand.N(wait)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// retryDelay is the base wait between transaction attempts.
const retryDelay = 5 * time.Millisecond

func runTx[DB any](ctx context.Context, s *state, o txOptions, f func(tx *DB) error) error {
	t, err := s.begin(ctx, o)
	if err != nil {
		return err
	}

	db, err := bindState[DB](s.child(t))
	if err != nil {
		return joinCleanup(err, t.rollback(ctx))
	}

	return orUndo(
		func() error {
			if err := f(db); err != nil {
				t.abort(ctx)

				return joinCleanup(err, t.rollback(ctx))
			}

			if broken := t.broken(); broken != nil {
				t.abort(ctx)

				return joinCleanup(broken, t.rollback(ctx))
			}

			t.done = true

			if err := t.commit(ctx, s); err != nil {
				t.abort(ctx)

				return err
			}

			return nil
		},
		func() {
			t.abort(ctx)
			_ = t.rollback(ctx)
		},
	)
}

// Begin starts a transaction and returns a context bound to it. End it with
// Commit or Rollback. Prefer Context.Tx, which cannot leave one open. Inside a
// transaction, Begin opens a savepoint instead, as a nested Tx does: Commit
// releases it, keeping its work in the outer transaction, and Rollback undoes
// only the work since Begin. The options apply to a new transaction only.
func Begin[DB any](ctx context.Context, db *DB, options ...TxOption) (*DB, error) {
	h, ok := any(db).(Handle)
	if !ok {
		return nil, ErrNoContext
	}

	s := h.context().state

	switch {
	case s == nil:
		return nil, ErrNotOpen
	case s.tx != nil:
		return beginSavepoint[DB](ctx, h.context())
	}

	// Given a ctx bound to a transaction on its pool, Begin opens a savepoint
	// there (#146).
	if joined := s.joined(ctx); joined != s {
		bound, err := bindState[DB](joined)
		if err != nil {
			return nil, err
		}

		return beginSavepoint[DB](ctx, any(bound).(Handle).context())
	}

	t, err := s.begin(ctx, resolveTx(options))
	if err != nil {
		return nil, err
	}

	tx, err := bindState[DB](s.child(t))
	if err != nil {
		return nil, joinCleanup(err, t.rollback(ctx))
	}

	return tx, nil
}

// beginSavepoint opens a savepoint in c's transaction and returns a context
// bound to it.
func beginSavepoint[DB any](ctx context.Context, c *Context) (*DB, error) {
	if _, err := c.current(); err != nil {
		return nil, err
	}

	sp, err := c.state.openSavepoint(ctx)
	if err != nil {
		return nil, err
	}

	sp.ctx = withoutClaims{ctx}

	child := *c.state
	child.begun = sp
	child.exec = savepointExec{c.state.exec, sp}

	tx, err := bindState[DB](&child)
	if err != nil {
		return nil, joinCleanup(err, child.rollbackSavepoint(ctx, sp))
	}

	return tx, nil
}

// withoutClaims is a context.Context that hides the tracker claims of the context it
// wraps, and passes its other values and its cancellation through.
type withoutClaims struct{ context.Context }

func (c withoutClaims) Value(key any) any {
	if _, ok := key.(claimed); ok {
		return nil
	}

	return c.Context.Value(key)
}

// UseTx returns a context bound to a transaction started outside ant, so that
// ant's queries can join it. The caller commits or rolls back tx, which ant does
// not see: the tracker takes what ant saves in it as saved, so after rolling tx
// back, reload or clear what it saved. A savepoint ant makes in it, through Tx,
// is ant's own, and its rollback is taken back in the tracker as usual.
// Observers wait for a commit that ant cannot see, so they do not run.
//
// Code that holds db itself, such as a repository, joins the transaction through the
// context, so bind it once, where the transaction begins:
//
//	bound, err := ant.UseTx(db, tx)
//	if err != nil {
//		return err
//	}
//
//	ctx = ant.InTx(ctx, bound) // queries of db with this ctx now run in tx
func UseTx[DB any](db *DB, tx *sql.Tx) (*DB, error) {
	h, ok := any(db).(Handle)
	if !ok {
		return nil, ErrNoContext
	}

	s := h.context().state
	if s == nil {
		return nil, ErrNotOpen
	}

	return bindState[DB](s.child(&txState{
		ctx:      context.Background(),
		tx:       tx,
		run:      tx,
		external: true,
	}))
}

// Executor runs statements: what ant needs from a connection. A *sql.Tx is one,
// and so is the transaction handle a framework gives other libraries.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// errOwnerEnds refuses Commit and Rollback on a context from UseExecutor.
var errOwnerEnds = fmt.Errorf(
	"%w: a transaction joined with UseExecutor is ended by its owner",
	ErrUnsupported,
)

// UseExecutor is UseTx for a transaction ant can only run statements in, through
// a handle that runs each one in that transaction, such as the one a framework
// gives libraries in its transaction callback. It behaves as UseTx: ant begins
// and commits nothing, a Tx inside is a savepoint, and the caller ends the
// transaction, so Commit and Rollback on the context return ErrUnsupported and
// CurrentTx returns nil. A *sql.Tx joins as UseTx joins it. The pool and a
// *sql.Conn are refused, since they would run each statement outside any
// transaction: use the context itself, or UseConn (#370).
func UseExecutor[DB any](db *DB, e Executor) (*DB, error) {
	switch e := e.(type) {
	case nil:
		return nil, fmt.Errorf("%w: UseExecutor needs a transaction's handle", ErrUnsupported)
	case *sql.Tx:
		return UseTx(db, e)
	case *sql.DB:
		return nil, fmt.Errorf(
			"%w: UseExecutor needs a transaction's handle, not the pool; use the context itself",
			ErrUnsupported,
		)
	case *sql.Conn:
		return nil, fmt.Errorf(
			"%w: UseExecutor needs a transaction's handle, not a connection; use UseConn",
			ErrUnsupported,
		)
	}

	h, ok := any(db).(Handle)
	if !ok {
		return nil, ErrNoContext
	}

	s := h.context().state
	if s == nil {
		return nil, ErrNotOpen
	}

	return bindState[DB](s.child(&txState{ctx: context.Background(), run: e, external: true}))
}

// UseConn returns a context on one connection from database/sql, such as one
// holding a session setting or an advisory lock. Everything it does, including
// transactions, stays on conn, so use it from one goroutine at a time, as a
// transaction. It shares db's tracker. The caller closes conn.
//
// Do not use it while a transaction begun with raw SQL is open on conn: ant
// cannot see that one, and on MySQL and MariaDB the START TRANSACTION of a write
// that needs a transaction commits it. Begin a *sql.Tx and pass it to UseTx.
func UseConn[DB any](db *DB, conn *sql.Conn) (*DB, error) {
	h, ok := any(db).(Handle)
	if !ok {
		return nil, ErrNoContext
	}

	parent := h.context().state
	if parent == nil {
		return nil, ErrNotOpen
	}

	s := *parent
	s.conn = conn
	s.streams = newStreams(s.dialect)

	s.exec = exec.Wrap(s.outside(), s.settings.running(false))
	s.replicas = nil

	return bindState[DB](&s)
}

// CurrentTx returns the transaction a context is bound to, or nil. Pass it to
// UseTx to share one transaction between contexts of different types. A context
// from UseExecutor has no *sql.Tx: pass its handle to UseExecutor again.
func CurrentTx(h Handle) *sql.Tx {
	if h == nil || h.context().state == nil || h.context().state.tx == nil {
		return nil
	}

	return h.context().state.tx.tx
}

func (c *Context) current() (*txState, error) {
	switch {
	case c.state == nil:
		return nil, ErrNotOpen
	case c.state.tx == nil:
		return nil, ErrNotInTx
	case c.state.tx.done, c.state.begun != nil && c.state.begun.done:
		return nil, ErrTxDone
	}

	return c.state.tx, nil
}

// Commit ends a transaction from Begin, keeping its changes. On a context from
// Begin inside a transaction, it releases Begin's savepoint, and the changes
// stand or fall with the outer transaction.
func (c *Context) Commit() error {
	t, err := c.current()
	if err != nil {
		return err
	}

	if sp := c.state.begun; sp != nil {
		return c.state.releaseSavepoint(context.WithoutCancel(sp.ctx), sp)
	}

	if t.tx == nil {
		return errOwnerEnds
	}

	if broken := t.broken(); broken != nil {
		t.abort(context.Background())

		return joinCleanup(broken, t.rollback(t.ctx))
	}

	t.done = true

	if err := t.commit(t.ctx, c.state); err != nil {
		t.abort(context.Background())

		return err
	}

	return nil
}

// Rollback ends a transaction from Begin, discarding its changes, and forgets the
// entities it began tracking, as a rollback of Tx does. On a context from Begin
// inside a transaction, it rolls back to Begin's savepoint, and the outer
// transaction goes on.
func (c *Context) Rollback() error {
	t, err := c.current()
	if err != nil {
		return err
	}

	if sp := c.state.begun; sp != nil {
		return c.state.rollbackSavepoint(sp.ctx, sp)
	}

	if t.tx == nil {
		return errOwnerEnds
	}

	t.abort(context.Background())

	return t.rollback(t.ctx)
}

// Savepoint marks a point to return to with RollbackTo.
func (c *Context) Savepoint(ctx context.Context, name string) error {
	save, _, _ := dialect.SyntaxOf(c.state.dialect).SavepointCommands()

	return c.savepointCommand(ctx, save, name)
}

// RollbackTo undoes the statements since a savepoint. The tracker is not
// rewound, so reload entities whose changes it undid.
func (c *Context) RollbackTo(ctx context.Context, name string) error {
	_, back, _ := dialect.SyntaxOf(c.state.dialect).SavepointCommands()

	return c.savepointCommand(ctx, back, name)
}

// Release forgets a savepoint, keeping its changes.
func (c *Context) Release(ctx context.Context, name string) error {
	_, _, release := dialect.SyntaxOf(c.state.dialect).SavepointCommands()
	if release == "" {
		return nil
	}

	return c.savepointCommand(ctx, release, name)
}

func (c *Context) savepointCommand(ctx context.Context, command, name string) error {
	if _, err := c.current(); err != nil {
		return err
	}

	_, err := c.state.exec.ExecContext(ctx, command+c.state.dialect.Quote(name))

	return err
}
