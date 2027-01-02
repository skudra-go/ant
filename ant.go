// Package ant is a Go ORM with plain struct models, compiler-checked queries,
// and change tracking, and no code generation.
//
// The documentation, with guides and a quick start, is at https://antorm.dev.
//
// Declare a context, open it, and query through field probes:
//
//	type AppDB struct {
//		ant.Context
//		Users ant.Table[User]
//	}
//
//	var Users = ant.Fields[User]()
//
//	db, err := ant.Open[AppDB](ctx, postgres.Dialect, dsn)
//	adults, err := db.Users.Where(ant.Gt(&Users.Age, 18)).All(ctx)
//
// Users is a field probe: a User that never holds data and exists to be pointed
// into. ant knows which column &Users.Age belongs to, and the compiler checks the
// pointer like any other Go value, so a misspelled column or a value of the wrong
// type doesn't build.
//
// # For AI coding assistants
//
// ant is newer than most models' training data, and its API is not GORM's. The
// documentation is at https://antorm.dev/llms.txt as Markdown, one file per page,
// and https://antorm.dev/llms-full.txt has every page in one. This module ships a
// skill for coding agents, matching this version, at skills/ant/SKILL.md in the
// directory that go list -m -f '{{.Dir}}' github.com/skudra-go/ant prints.
package ant

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/track"
)

// DeletedAt is the type of a soft delete field. A model with one is marked
// deleted instead of removed, and queries skip such rows unless asked.
type DeletedAt = meta.DeletedAt

// UnixTime is a time stored as whole seconds since 1970. On CreatedAt and
// UpdatedAt, it is maintained like a time.Time. The zero time is stored as 0,
// as schemas of this kind mark no time, so 0, and the Unix epoch with it, reads
// back as the zero time.
type UnixTime = meta.UnixTime

// UnixMilli is a time stored as milliseconds since 1970, which keeps the order
// of times within one second. On CreatedAt and UpdatedAt, it is maintained like
// a time.Time, and the zero time is stored as 0, as with UnixTime.
type UnixMilli = meta.UnixMilli

// Base is an optional embeddable model base. ID is a generated primary key. Any
// model's time.Time fields named CreatedAt and UpdatedAt are maintained for it.
// In JSON its fields are id, createdAt and updatedAt.
type Base struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Context is embedded in a user's database struct. Its methods are promoted,
// so they are called directly on that struct.
type Context struct {
	state *state
}

// state is what a context shares with its tables and queries. A transaction
// has its own state, with the same tracker.
type state struct {
	// pastSQL says that the pool or a replica has an exec.Reader, which Each must
	// keep its query from.
	pastSQL bool

	db        *sql.DB
	conn      *sql.Conn // set by UseConn
	exec      exec.Executor
	replicas  []exec.Executor
	shared    *sharedState
	dialect   dialect.Dialect
	settings  settings
	tracker   *track.Tracker
	saving    *sync.Mutex // serializes SaveChanges on a tracker
	observed  *observers
	self      any
	models    []*meta.Model
	pivots    pivotModels
	tx        *txState        // nil outside a transaction
	owner     bool            // Close closes the pool: the context is from Open or Wrap
	streams   *streams        // the Each loops on a transaction's or UseConn's connection
	begun     *savepointState // the savepoint of a context from Begin inside a transaction
	lastWrite *atomic.Int64   // when this session last wrote, for sticky reads
}

// sharedState is mutable state shared by a context's sessions.
type sharedState struct {
	nextReplica atomic.Uint64
	// selects and inserts keep the SQL of statements by shape (query_plan.go). The
	// SQL depends on the dialect, which a context's sessions share.
	selects plans[selectShape]
	inserts plans[insertShape]
	writes  plans[writeShape]
}

// claimed is the context.Context key for an operation's claim on one tracker.
// Each tracker has its own key, so a hook that moves between two contexts keeps
// both claims.
type claimed struct{ tracker *track.Tracker }

// holds reports whether ctx belongs to the operation that holds s's tracker now.
func (s *state) holds(ctx context.Context) bool { return holding(ctx, s.tracker) }

// holding reports whether ctx belongs to the operation that holds t now.
func holding(ctx context.Context, t *track.Tracker) bool {
	c, _ := ctx.Value(claimed{t}).(*track.Claim)

	return t.Owns(c)
}

// claim reserves s's tracker for one operation, if on, and returns the
// context.Context to run it with. Another operation on the same tracker gets
// ErrConcurrentUse rather than sharing entities with this one. A call made
// through the returned context, such as a hook's query or an include's, belongs
// to this operation and shares the claim until the operation ends.
func (s *state) claim(ctx context.Context, on bool) (context.Context, func(), error) {
	if !on || s.holds(ctx) {
		return ctx, func() {}, nil
	}

	c := s.tracker.TryClaim()
	if c == nil {
		return ctx, nil, ErrConcurrentUse
	}

	release := func() { s.tracker.Release(c) }

	// In a transaction whose end ant sees, the entries this operation begins
	// tracking are noted, for its rollback to forget.
	if t := s.txOf(ctx); t != nil && t.sees() {
		from := s.tracker.Mark()

		release = func() {
			t.track(s.tracker, from, s.tracker.Mark())
			s.tracker.Release(c)
		}
	}

	return context.WithValue(ctx, claimed{s.tracker}, c), release, nil
}

// touchesTracker reports whether a write on s may change tracked entities: with
// tracking on it tracks what it writes, and with it off, Add and Attach may still
// have put the entity it writes in the tracker.
func (s *state) touchesTracker() bool {
	return s.settings.tracking || !s.tracker.Empty()
}

func (c *Context) context() *Context { return c }

// Handle is any value that embeds Context, such as a *AppDB.
type Handle interface {
	context() *Context
}

// ContextOf returns the Context a handle embeds, or nil for a nil handle. It is for
// a library that works with any application's context, which can't name the
// embedded field:
//
//	func Locked[T any, DB interface { *T; ant.Handle }](ctx context.Context, db DB, f func(tx *T) error) error {
//		return ant.ContextOf(db).Tx(ctx, f)
//	}
//
// An application has it as &db.Context, and calls its methods on db itself.
func ContextOf(h Handle) *Context {
	if h == nil {
		return nil
	}

	return h.context()
}

// anyTable is a Table of a model that is known only when the program runs. This is
// the one method of Table with no type parameter of its own, so every package that names
// the context compiles it for each model, and it does nothing that needs more code
// (decision 366).
type anyTable interface {
	// parts returns a nil pointer to the model's type, and where the table keeps the
	// state of its context.
	parts() (entity any, at **state)
}

// Open connects to a database and returns a populated context. DB must be a
// struct that embeds Context. Its tables are its own fields or those of structs it
// embeds or holds, which can't be pointers. The application imports the database
// driver. The context does not track changes, so it is safe to share; a Session is a unit
// of work that does, and WithTracking(true) makes this one track.
func Open[DB any](
	ctx context.Context,
	d dialect.Dialect,
	dsn string,
	options ...Option,
) (*DB, error) {
	if err := checkContext[DB](); err != nil {
		return nil, err
	}

	if checker, ok := d.(dialect.DSNChecker); ok {
		if err := checker.CheckDSN(dsn); err != nil {
			return nil, err
		}
	}

	pool, err := sql.Open(d.DriverName(), dsn)
	if err != nil {
		return nil, unknownDriver(d.DriverName(), err)
	}

	if err := pool.PingContext(ctx); err != nil {
		return nil, joinCleanup(err, pool.Close())
	}

	if locker, ok := d.(dialect.BeginLocker); ok && locker.BeginLocks(dsn) {
		options = append(slices.Clip(options), func(s *settings) { s.beginLocks = true })
	}

	db, err := wrap[DB](pool, d, options)
	if err != nil {
		return nil, joinCleanup(err, pool.Close())
	}

	return db, nil
}

// unknownDriver returns err, from sql.Open, with the ways on if it says that no driver
// has the name a dialect opens.
func unknownDriver(name string, err error) error {
	registered := sql.Drivers()

	if slices.Contains(registered, name) {
		return err
	}

	others := "none is"

	if len(registered) > 0 {
		others = "registered are " + strings.Join(registered, ", ")
	}

	return fmt.Errorf(
		"%w: ant.Open uses the driver named %q, and %s. Import that driver, or open "+
			"a pool with another one and give it to ant.Wrap, and to the migrate commands with "+
			"migrate.Config.Connect",
		err,
		name,
		others,
	)
}

// Wrap returns a context on an existing pool. The pool stays yours, but Close
// closes it, as with Open.
func Wrap[DB any](d dialect.Dialect, pool *sql.DB, options ...Option) (*DB, error) {
	if err := checkContext[DB](); err != nil {
		return nil, err
	}

	return wrap[DB](pool, d, options)
}

func wrap[DB any](
	pool *sql.DB,
	d dialect.Dialect,
	options []Option,
) (*DB, error) {
	s := &state{
		db:        pool,
		dialect:   d,
		settings:  defaultSettings(d),
		shared:    new(sharedState),
		tracker:   track.New(),
		saving:    new(sync.Mutex),
		observed:  new(observers),
		lastWrite: new(atomic.Int64),
	}

	for _, option := range options {
		option(&s.settings)
	}

	syntax := dialect.SyntaxOf(d)
	s.settings.lateErrors, s.settings.swapsGUIDs = syntax.LateErrors, syntax.SwapsGUIDs

	if err := s.settings.checkTxSettings(); err != nil {
		return nil, err
	}

	s.settings.events.attach(s.tracker)

	s.exec = exec.Wrap(s.outside(), s.settings.running(false))
	s.pastSQL = exec.ReaderOf(pool) != nil

	for _, replica := range s.settings.replicas {
		s.pastSQL = s.pastSQL || exec.ReaderOf(replica) != nil

		s.replicas = append(
			s.replicas,
			exec.Wrap(s.settings.onPool(replica), s.settings.running(true)),
		)
	}

	models, pivots, err := checkModels(new(DB), d)
	if err != nil {
		return nil, err
	}

	s.models, s.pivots = models, pivots

	db, err := bindState[DB](s)
	if err != nil {
		return nil, err
	}

	s.owner = true

	return db, nil
}

// bindState makes a new DB around s. It owns no pool: wrap says so of the one
// context that does, and the rest start as copies of its state.
func bindState[DB any](s *state) (*DB, error) {
	db := new(DB)
	s.self, s.owner = db, false

	any(db).(Handle).context().state = s

	if err := bindTables(db, s); err != nil {
		return nil, err
	}

	return db, nil
}

// Session returns a new context on the same connections with its own tracker,
// which suits one unit of work, such as one web request. A session tracks, even
// on a context with tracking off such as the one Open returns, so SaveChanges
// saves what it loaded and changed; WithTracking(false) turns that off.
//
// A session takes its other settings from db, and options change them for the
// session. Interceptors, a logger and replicas it is given add to db's, for every
// statement the session runs, in a transaction or not. On a context from Diagnose,
// which anttest.Isolate returns, each session is a scope of its own.
func Session[DB any](db *DB, options ...Option) *DB {
	h := any(db).(Handle)

	parent := h.context().state
	if parent == nil {
		return new(DB)
	}

	s := *parent
	s.tracker, s.saving = track.New(), new(sync.Mutex)
	s.lastWrite = new(atomic.Int64)

	// A session is a unit of work, whatever db does (#148).
	s.settings.tracking = true

	// The options append to these lists, which the copy shares with db and with
	// its other sessions: clipped, an append makes a list of the session's own.
	s.settings.interceptors = slices.Clip(s.settings.interceptors)
	s.settings.replicas = slices.Clip(s.settings.replicas)
	s.settings.freshScopes()

	for _, option := range options {
		option(&s.settings)
	}

	s.reopen(parent)

	for _, pool := range s.settings.replicas[len(parent.settings.replicas):] {
		s.pastSQL = s.pastSQL || exec.ReaderOf(pool) != nil

		s.replicas = append(
			s.replicas,
			exec.Wrap(s.settings.onPool(pool), s.settings.running(true)),
		)
	}

	s.settings.events.attach(s.tracker)

	session, err := bindState[DB](&s)
	if err != nil {
		return new(DB) // the same tables bound without error in Open
	}

	return session
}

// reopen makes the executors of s, a copy of parent with settings of its own. Those
// of parent have its interceptors, error detail and transaction settings, so with
// them the options would reach only the statements of transactions s opens (#210).
func (s *state) reopen(parent *state) {
	kept := s.settings.keepsTx(&parent.settings)

	if s.tx != nil || kept {
		s.exec = rewrap(parent.exec, &s.settings, false)
	} else {
		s.exec = exec.Wrap(s.outside(), s.settings.running(false))
	}

	s.replicas = make([]exec.Executor, len(parent.replicas), len(s.settings.replicas))

	for i, replica := range parent.replicas {
		if kept {
			s.replicas[i] = rewrap(replica, &s.settings, true)

			continue
		}

		s.replicas[i] = exec.Wrap(
			s.settings.onPool(s.settings.replicas[i]),
			s.settings.running(true),
		)
	}
}

// outside returns the executor of statements that are in no transaction of s.
func (s *state) outside() exec.Executor {
	if s.conn != nil {
		return s.streams.guard(s.settings.onConn(s.conn))
	}

	// A ctx bound to a transaction on the pool runs the statements there (#146).
	return routed{s.db, s.settings.onPool(s.db)}
}

// rewrap returns e wrapped with the interceptors and error detail of settings
// in place of those it had. A savepoint's guard stays outside them, so the
// statements still stop once the savepoint ends.
func rewrap(e exec.Executor, settings *settings, replica bool) exec.Executor {
	switch e := e.(type) {
	case savepointExec:
		return savepointExec{rewrap(e.Executor, settings, replica), e.sp}
	case *exec.Plain:
		return exec.Wrap(e.Executor, settings.running(replica))
	case *exec.Observed:
		return exec.Wrap(e.Executor, settings.running(replica))
	}

	return e
}

func bindTables(db any, s *state) error {
	return eachTable(db, func(table anyTable) error {
		entity, at := table.parts()
		*at = s

		return configureEntity(entity).Err()
	})
}

// Close closes the connection pool, and those of its replicas, when the context
// came from Open or Wrap. On a context made from another, by Session, Begin, Tx,
// UseTx, UseConn or Diagnose, it does nothing and returns nil: the pool is the
// first context's, and every other request is using it. So a deferred Close of a
// session is harmless, and it does not end a transaction, which Commit and
// Rollback do. Replicas given to a session by its own options are for the caller
// to close.
func (c *Context) Close() error {
	if c.state == nil || !c.state.owner {
		return nil
	}

	err := c.state.db.Close()

	for _, replica := range c.state.settings.replicas {
		err = joinCleanup(err, replica.Close())
	}

	return err
}

// DB returns the underlying pool, for settings such as SetMaxOpenConns.
func (c *Context) DB() *sql.DB {
	if c.state == nil {
		return nil
	}

	return c.state.db
}

// Dialect returns the dialect the context was opened with.
func (c *Context) Dialect() dialect.Dialect {
	if c.state == nil {
		return nil
	}

	return c.state.dialect
}
