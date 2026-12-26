package ant

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/skudra-go/ant/internal/exec"
)

// Alert is a warning about how the database is being used.
type Alert struct {
	Kind    string // "budget", "repeated", or "cartesian"
	Message string
	SQL     string
}

// Diagnostics configures warnings about query patterns. They need a scope to count
// in, usually one web request: pass a context from Watch to the calls in it, or
// count everything a context runs with Diagnose. The zero value warns about N+1
// reads past the default RepeatLimit and about cartesian joins, and sets no
// Budget.
type Diagnostics struct {
	// Budget alerts when statements in a scope spend longer than this in total,
	// which a slow-query log cannot see if each one is fast. Zero is no budget.
	Budget time.Duration
	// RepeatLimit alerts when the same read runs more than this many times in a
	// scope, which is what an N+1 pattern looks like. Zero means
	// DefaultRepeatLimit, and a negative value turns the warning off. A chunked
	// walk and a split include each count once. Writes, and the reads ant runs to
	// complete them, do not count: inserting rows one at a time in a loop is not
	// N+1 (#356).
	RepeatLimit int
	// Alert receives warnings. The default logs them with slog.
	Alert func(ctx context.Context, a Alert)
}

// DefaultRepeatLimit is the RepeatLimit of a Diagnostics that sets none.
const DefaultRepeatLimit = 10

// repeatLimit is the limit d warns past, or 0 for none.
func (d Diagnostics) repeatLimit() int {
	switch {
	case d.RepeatLimit < 0:
		return 0
	case d.RepeatLimit == 0:
		return DefaultRepeatLimit
	}

	return d.RepeatLimit
}

// WithDiagnostics turns on warnings. They cost a little per statement, and only
// count in contexts from Watch. Joining two one-to-many relations in one query
// multiplies its rows, and that warns too, with or without a scope.
func WithDiagnostics(d Diagnostics) Option {
	return func(s *settings) {
		state := &diagnostics{config: d}
		s.diagnostics = state
		s.interceptors = append(s.interceptors, state)
	}
}

// Diagnose returns a context on db's connections, and in db's transaction if it
// has one, whose statements all count as one scope for d, as the statements of
// one context from Watch do. It suits a test, where every statement of the test
// is the scope: anttest.Isolate uses it to fail a test on an N+1 read. A Session
// taken from it is a scope of its own, as it is one unit of work, so a test that
// sends many requests checks each by itself. db's own diagnostics, if it has any,
// keep counting as before.
func Diagnose[DB any](db *DB, d Diagnostics) *DB {
	h, ok := any(db).(Handle)
	if !ok {
		return db
	}

	parent := h.context().state
	if parent == nil {
		return db
	}

	s := *parent
	scope := &diagnostics{config: d, scope: newWatch()}
	s.settings.diagnostics = scope
	s.settings.interceptors = append(slices.Clip(s.settings.interceptors), scope)
	s.exec = rewrap(parent.exec, &s.settings, false)
	s.replicas = make([]exec.Executor, 0, len(parent.replicas))

	for _, replica := range parent.replicas {
		s.replicas = append(s.replicas, rewrap(replica, &s.settings, true))
	}

	out, err := bindState[DB](&s)
	if err != nil {
		return db
	}

	return out
}

// freshScopes gives each Diagnose scope in s new counts, for a session. The list is
// copied first, since the context the session came from shares it.
func (s *settings) freshScopes() {
	copied := false

	for i, interceptor := range s.interceptors {
		d, ok := interceptor.(*diagnostics)
		if !ok || d.scope == nil {
			continue
		}

		if !copied {
			s.interceptors, copied = slices.Clone(s.interceptors), true
		}

		fresh := &diagnostics{config: d.config, scope: newWatch()}
		s.interceptors[i] = fresh

		if s.diagnostics == d {
			s.diagnostics = fresh
		}
	}
}

type watchKey struct{}

type ownReadKey struct{}

// ownRead returns ctx for a read that ant repeats itself, such as the next group
// of a walk, or that is part of a write, which the N+1 warning leaves out: the
// caller wrote one call, and Include cannot help (#639).
func (s *state) ownRead(ctx context.Context) context.Context {
	if s.settings.diagnostics == nil {
		return ctx
	}

	return context.WithValue(ctx, ownReadKey{}, true)
}

// callersRead undoes ownRead, for the ctx a hook gets: what it reads is the
// application's.
func callersRead(ctx context.Context) context.Context {
	if !isOwnRead(ctx) {
		return ctx
	}

	return context.WithValue(ctx, ownReadKey{}, false)
}

func isOwnRead(ctx context.Context) bool {
	own, _ := ctx.Value(ownReadKey{}).(bool)

	return own
}

// watch counts one scope's statements.
type watch struct {
	mu      sync.Mutex
	total   time.Duration
	counts  map[string]int
	alerted map[string]bool
}

// Watch returns a context that counts statements for Diagnostics. Use one per
// request, in middleware.
func Watch(ctx context.Context) context.Context {
	return context.WithValue(ctx, watchKey{}, newWatch())
}

func newWatch() *watch {
	return &watch{counts: map[string]int{}, alerted: map[string]bool{}}
}

// diagnostics is the Interceptor from WithDiagnostics and Diagnose.
type diagnostics struct {
	config Diagnostics
	// scope counts every statement, for Diagnose. Without it, only statements
	// with a context from Watch count.
	scope *watch
}

func (d *diagnostics) alert(ctx context.Context, a Alert) {
	if d.config.Alert != nil {
		d.config.Alert(ctx, a)

		return
	}

	slog.WarnContext(ctx, "ant: "+a.Message, "kind", a.Kind, "sql", a.SQL)
}

// Before implements Interceptor.
func (d *diagnostics) Before(ctx context.Context, _ *Statement) (context.Context, error) {
	return ctx, nil
}

// After implements Interceptor.
func (d *diagnostics) After(ctx context.Context, s *Statement, o Outcome) {
	w := d.scope
	if w == nil {
		var ok bool
		if w, ok = ctx.Value(watchKey{}).(*watch); !ok {
			return
		}
	}

	limit := d.config.repeatLimit()
	read := readsRows(s.SQL) && !isOwnRead(ctx)

	w.mu.Lock()
	w.total += o.Duration

	if read {
		w.counts[s.SQL]++
	}

	over := d.config.Budget > 0 && w.total > d.config.Budget && !w.alerted["budget"]
	repeated := read && limit > 0 && w.counts[s.SQL] > limit && !w.alerted[s.SQL]

	if over {
		w.alerted["budget"] = true
	}

	if repeated {
		w.alerted[s.SQL] = true
	}

	total := w.total
	w.mu.Unlock()

	if over {
		d.alert(
			ctx,
			Alert{
				Kind: "budget",
				Message: fmt.Sprintf(
					"statements spent %s, over the budget of %s",
					total,
					d.config.Budget,
				),
				SQL: s.SQL,
			},
		)
	}

	if repeated {
		d.alert(
			ctx,
			Alert{
				Kind: "repeated",
				Message: fmt.Sprintf(
					"statement ran over %d times, which looks like N+1: consider Include",
					limit,
				),
				SQL: s.SQL,
			},
		)
	}
}

// readsRows reports whether sql reads rows, by its first word after any
// comments (-- and /* */) and hints: SELECT, or WITH, which ant writes only
// before a SELECT. A raw statement is judged the same way, so a data-modifying WITH counts as a
// read, which can only add a warning.
func readsRows(sql string) bool {
	for {
		sql = strings.TrimLeft(sql, " \t\r\n(")

		switch {
		case strings.HasPrefix(sql, "--"):
			end := strings.IndexByte(sql, '\n')
			if end < 0 {
				return false
			}

			sql = sql[end+1:]
		case strings.HasPrefix(sql, "/*"):
			end := strings.Index(sql, "*/")
			if end < 0 {
				return false
			}

			sql = sql[end+2:]
		default:
			word := sql

			if i := strings.IndexFunc(sql, func(r rune) bool {
				return !unicode.IsLetter(r)
			}); i >= 0 {
				word = sql[:i]
			}

			return strings.EqualFold(word, "SELECT") || strings.EqualFold(word, "WITH")
		}
	}
}

// warnCartesian reports a query joining several to-many relations.
func (s *state) warnCartesian(ctx context.Context, joins int) {
	if s.settings.diagnostics != nil {
		s.settings.diagnostics.alert(
			ctx,
			Alert{
				Kind: "cartesian",
				Message: fmt.Sprintf(
					"query joins %d one-to-many relations, which multiplies its rows: consider Include",
					joins,
				),
			},
		)
	}
}

// DryRun runs fn in a transaction and rolls it back, returning every statement it
// ran. Nothing stays, though sequences move on, and whatever fn does outside the
// database still happens. It shows what a piece of code really does to a database,
// including what the unit of work decides to write.
func DryRun[DB any](ctx context.Context, db *DB, fn func(tx *DB) error) ([]Statement, error) {
	h, ok := any(db).(Handle)
	if !ok {
		return nil, ErrNoContext
	}

	parent := h.context().state
	if parent == nil {
		return nil, ErrNotOpen
	}

	t, err := parent.begin(ctx, txOptions{attempts: 1})
	if err != nil {
		return nil, err
	}

	recorded := &recording{}
	s := *parent
	s.settings.interceptors = append(
		append([]Interceptor(nil), s.settings.interceptors...),
		recorded,
	)

	settled := false

	defer func() {
		if !settled {
			_ = t.rollback(ctx)
		}
	}()

	tx, err := bindState[DB](s.child(t))
	if err != nil {
		settled = true
		rollbackErr := t.rollback(ctx)

		return recorded.statements, joinCleanup(err, rollbackErr)
	}

	if err := fn(tx); err != nil {
		t.abort(ctx)

		settled = true
		rollbackErr := t.rollback(ctx)

		return recorded.statements, joinCleanup(err, rollbackErr)
	}

	t.abort(ctx)

	settled = true
	err = t.rollback(ctx)

	return recorded.statements, err
}

// recording is the Interceptor behind DryRun.
type recording struct {
	mu         sync.Mutex
	statements []Statement
}

// Before implements Interceptor.
func (r *recording) Before(ctx context.Context, s *Statement) (context.Context, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.statements = append(r.statements, Statement{SQL: s.SQL, Args: s.Args})

	return ctx, nil
}

// After implements Interceptor.
func (r *recording) After(context.Context, *Statement, Outcome) {}
