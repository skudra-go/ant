package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/schema"
)

// State says where a migration stands.
type State string

// Migration states.
const (
	Pending    State = "pending"
	Done       State = "applied"
	Failed     State = "failed"   // it stopped partway, outside a transaction
	Changed    State = "changed"  // applied, but its file differs
	Missing    State = "missing"  // applied, but it has no file
	Outdated   State = "outdated" // repeatable, and its file differs or a versioned migration ran since: it will rerun
	Removed    State = "removed"  // repeatable, applied, and its file is gone
	Skipped    State = "skipped"  // listed in Config.Skip
	Late       State = "late"     // pending, and older than an applied migration
	Superseded State = "squashed" // replaced by a baseline
	Absorbed   State = "absorbed" // a baseline this database already covers
)

// Entry is the status of one migration.
type Entry struct {
	Kind      Kind
	ID        string
	State     State
	AppliedAt time.Time
	Duration  time.Duration
	Error     string

	migration *Migration
	// appliedAs is the name the version was applied under, when it differs
	// from the file's and so do the contents: another migration took the
	// number, as when two branches both wrote it.
	appliedAs string
}

// engine applies migrations to one database.
type engine struct {
	pool       *sql.DB
	d          *schema.Dialect
	config     Config
	source     Source
	history    history
	registered []Migration
	bind       func(tx *sql.Tx) (any, error)
	plain      any
	seeders    []seeder
	clock      clock
	output     sync.Mutex // the lock timer can print alongside the main path
	colors     palette
}

// opened is what every context has, through its embedded ant.Context.
type opened interface {
	DB() *sql.DB
	Migrations() (*schema.Dialect, error)
}

func newEngine[DB any](db *DB, config Config) (*engine, error) {
	h, ok := any(db).(opened)
	if !ok {
		return nil, ant.ErrNoContext
	}

	if h.DB() == nil {
		return nil, ant.ErrNotOpen
	}

	d, err := h.Migrations()
	if err != nil {
		return nil, err
	}

	if err := d.Need(
		"applying migrations",
		schema.PartNames,
		schema.PartTypes,
		schema.PartDDL,
		schema.PartRunner,
	); err != nil {
		return nil, err
	}

	config = config.resolve(d.Name)

	source, err := config.source()
	if err != nil {
		return nil, err
	}

	return &engine{
		pool:       h.DB(),
		d:          d,
		config:     config,
		source:     source,
		history:    history{d, config.HistorySchema, config.HistoryTable},
		registered: registeredMigrations[DB](),
		seeders:    registeredSeeders[DB](),
		plain:      db,
		bind:       func(tx *sql.Tx) (any, error) { return ant.UseTx(db, tx) },
	}, nil
}

// Up applies pending migrations, then repeatable ones that are new or changed. It
// is safe to call from several processes at once: the others wait, then find
// nothing to do.
func Up[DB any](ctx context.Context, db *DB, config ...Config) error {
	e, err := newEngine(db, single(config))
	if err != nil {
		return err
	}

	return e.up(ctx, "")
}

// Status returns every migration and where it stands, without changing anything.
func Status[DB any](ctx context.Context, db *DB, config ...Config) ([]Entry, error) {
	e, err := newEngine(db, single(config))
	if err != nil {
		return nil, err
	}

	return e.status(ctx)
}

func (e *engine) say(format string, args ...any) {
	e.output.Lock()
	defer e.output.Unlock()

	fmt.Fprintf(e.config.Out, format+"\n", args...)
}

// waitingAfter is how long the migration lock is waited for in silence.
const waitingAfter = 2 * time.Second

// locked runs body on one connection, holding the migration lock.
func (e *engine) locked(ctx context.Context, body func(conn *sql.Conn) error) (err error) {
	conn, err := e.pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if e.config.NoLock {
		return body(conn)
	}

	said := make(chan struct{})
	waiting := time.AfterFunc(
		waitingAfter,
		func() {
			defer close(said)

			e.say("Waiting for another migrator to finish...")
		},
	)

	release, err := e.d.Runner.Lock(ctx, e.d, conn, "ant_migrate:"+e.history.name())

	// Stop doesn't wait for a message that is being written, and the caller may use
	// Config.Out as soon as this returns.
	if !waiting.Stop() {
		<-said
	}

	if err != nil {
		return fmt.Errorf("ant: take migration lock: %w", err)
	}

	defer func() {
		// A cancelled context must not leave the lock held.
		err = errors.Join(err, release(context.WithoutCancel(ctx)))
	}()

	return body(conn)
}

func (e *engine) catalog(ctx context.Context) (*catalog, error) {
	return load(ctx, e.source, e.registered)
}

// entries works out each migration's state.
func (e *engine) entries(c *catalog, rows []record) []Entry {
	applied := map[Kind]map[string]record{Versioned: {}, Repeatable: {}}
	reached := reach{index: -1}

	// lastVersioned is when the latest versioned migration was applied. A code
	// file applied before it may define what that migration dropped or changed.
	var lastVersioned time.Time

	for _, r := range rows {
		if applied[r.Kind] == nil {
			continue
		}

		applied[r.Kind][r.Key] = r

		if r.Kind == Versioned && r.Success && r.AppliedAt.After(lastVersioned) {
			lastVersioned = r.AppliedAt
		}
	}

	unlisted := maps.Clone(applied[Versioned])

	for i, m := range c.versioned {
		if unlisted[m.Version].Success {
			reached.any, reached.index = true, i
		}

		delete(unlisted, m.Version)
	}

	for key, r := range unlisted {
		if !r.Success {
			continue
		}

		reached.any = true

		if reached.gone == "" || compareVersions(key, reached.gone) > 0 {
			reached.gone = key
		}
	}

	var out []Entry

	for i := range c.versioned {
		m := &c.versioned[i]
		entry := Entry{Kind: Versioned, ID: m.ID(), migration: m}
		r, ok := applied[Versioned][m.Version]
		delete(applied[Versioned], m.Version)

		entry.State = e.versionedState(c, i, r, ok, reached)

		if ok {
			entry.AppliedAt, entry.Duration, entry.Error = r.AppliedAt, r.Duration, r.Error
		}

		// A Go migration has no contents to compare, so only its name says
		// whether it is the one that ran. By its version alone, one renumbered
		// after a merge was taken as applied where another had run.
		if ok && r.Success && m.run != nil && r.Name != m.Name {
			entry.State = Changed
		}

		if entry.State == Changed && r.Name != m.Name {
			entry.appliedAs = r.Key + "_" + r.Name
		}

		out = append(out, entry)
	}

	// A migration with no file has no place among the folders, so its version
	// gives it one.
	for _, key := range slices.SortedFunc(maps.Keys(applied[Versioned]), compareVersions) {
		r := applied[Versioned][key]
		state := Missing

		if c.supersededBy(key) != nil {
			state = Superseded
		}

		entry := Entry{
			Kind:      Versioned,
			ID:        key + "_" + r.Name,
			State:     state,
			AppliedAt: r.AppliedAt,
			Duration:  r.Duration,
		}

		out = insertByVersion(out, entry, func(e Entry) string { return versionOf(e.ID) })
	}

	for i := range c.repeatable {
		m := &c.repeatable[i]
		entry := Entry{
			Kind:      Repeatable,
			ID:        m.ID(),
			State:     Pending,
			migration: m,
		}

		r, ok := applied[Repeatable][m.key()]
		delete(applied[Repeatable], m.key())

		if ok {
			entry.AppliedAt, entry.Duration, entry.Error = r.AppliedAt, r.Duration, r.Error
			entry.State = Done

			if r.Checksum != m.Checksum() || !r.Success || r.AppliedAt.Before(lastVersioned) {
				entry.State = Outdated
			}
		}

		out = append(out, entry)
	}

	gone := make([]Entry, 0, len(applied[Repeatable]))

	for key, r := range applied[Repeatable] {
		gone = append(gone, Entry{
			Kind:      Repeatable,
			ID:        key,
			State:     Removed,
			AppliedAt: r.AppliedAt,
		})
	}

	slices.SortFunc(gone, func(a, b Entry) int { return strings.Compare(a.ID, b.ID) })

	return append(out, gone...)
}

func versionOf(id string) string {
	version, _, _ := splitID(id)

	return version
}

// reach is how far a database has come.
type reach struct {
	any   bool   // it has a versioned migration
	index int    // the last one of the catalog it has, or -1
	gone  string // the highest version it has that the catalog has not, or ""
}

// past reports whether the database has a migration that runs after the one at i.
// One with no file any more is compared by its version.
func (r reach) past(c *catalog, i int) bool {
	return i < r.index || r.gone != "" && compareVersions(c.versioned[i].Version, r.gone) < 0
}

// versionedState works out the state of the versioned migration at i.
func (e *engine) versionedState(c *catalog, i int, r record, ok bool, reached reach) State {
	m := &c.versioned[i]

	switch {
	case ok && !r.Success:
		return Failed
	case ok && m.run == nil && r.Checksum != m.Checksum():
		return Changed
	case ok:
		return Done
	case slices.Contains(e.config.Skip, m.Version):
		return Skipped
	case c.supersededBy(m.Version) != nil:
		return Superseded
	case m.replaces != "" && reached.any:
		return Absorbed
	case reached.past(c, i):
		return Late
	}

	return Pending
}

func (e *engine) status(ctx context.Context) ([]Entry, error) {
	return e.statusFrom(ctx, e.source)
}

// statusFrom is status over the migrations source lists.
func (e *engine) statusFrom(ctx context.Context, source Source) ([]Entry, error) {
	c, err := load(ctx, source, e.registered)
	if err != nil {
		return nil, err
	}

	rows, err := e.history.read(ctx, e.pool)
	if err != nil {
		return nil, err
	}

	return e.entries(c, rows), nil
}

// validate refuses to go on from a state that needs a person to look at it.
func (e *engine) validate(
	ctx context.Context,
	q schema.Querier,
	entries []Entry,
	rows []record,
) error {
	foreign, err := e.foreign(ctx, q, entries)
	if err != nil {
		return err
	}

	if foreign {
		return notOurs(entries)
	}

	var problems []error

	for _, entry := range entries {
		switch entry.State {
		case Failed:
			problems = append(
				problems,
				fmt.Errorf(
					"%w: %s: %s. Check the database, then run repair",
					ErrFailed,
					entry.ID,
					entry.Error,
				),
			)
		case Changed:
			if entry.appliedAs != "" {
				problems = append(problems, renumbered(entry))

				continue
			}

			problems = append(
				problems,
				fmt.Errorf(
					"%w: %s. Applied migrations must not change: put the file back, write a new migration, or run repair if the edit changes nothing",
					ErrChecksum,
					entry.ID,
				),
			)
		case Missing:
			problems = append(
				problems,
				fmt.Errorf(
					"%w: %s. Put the file back, or register its Go migration, or run repair to forget it",
					ErrMissing,
					entry.ID,
				),
			)
		case Late:
			if !e.config.OutOfOrder {
				problems = append(
					problems,
					fmt.Errorf(
						"%w: %s. Renumber it, or move it, to run after the newest applied migration, or set Config.OutOfOrder",
						ErrOutOfOrder,
						entry.ID,
					),
				)
			}
		case Absorbed:
			m := entry.migration

			if version := m.lacks(rows); version != "" {
				problems = append(
					problems,
					fmt.Errorf(
						"%w: %s replaces everything through %s, which this database has not reached. Apply the older migrations from a release before the squash",
						ErrBehindSquash,
						m.ID(),
						version,
					),
				)
			}
		}
	}

	return errors.Join(problems...)
}

// lacks returns a version that a database must have for baseline m to stand for
// what it ran, and has not, or "". The highest version says so, except where
// folders run another one last: a database that stopped before that one has the
// highest already.
func (m Migration) lacks(rows []record) string {
	has := func(reached func(version string) bool) bool {
		return slices.ContainsFunc(rows, func(r record) bool {
			return r.Kind == Versioned && r.Success && reached(r.Key)
		})
	}

	if !has(func(version string) bool { return compareVersions(version, m.replaces) >= 0 }) {
		return m.replaces
	}

	if m.replacesLast != "" &&
		!has(func(version string) bool { return compareVersions(version, m.replacesLast) == 0 }) {
		return m.replacesLast
	}

	return ""
}

// renumbered is the error for a version applied as another migration than its
// file. Read as an edit, it led to repair, which recorded the file as applied
// without running it (#178).
func renumbered(entry Entry) error {
	return fmt.Errorf(
		"%w: %s was applied as %s, a different migration. If it was renumbered after a "+
			"merge, give the file the next free number; if it is the same migration, name it %s again",
		ErrChecksum,
		entry.ID,
		entry.appliedAs,
		entry.appliedAs,
	)
}

// up applies what is pending, through version to if it is set.
func (e *engine) up(ctx context.Context, to string) error {
	return e.locked(ctx, func(conn *sql.Conn) error {
		// The migrations first, so that a folder that is not there records
		// nothing.
		c, err := e.catalog(ctx)
		if err != nil {
			return err
		}

		if err := e.history.ensure(ctx, conn); err != nil {
			return err
		}

		rows, err := e.history.read(ctx, conn)
		if err != nil {
			return err
		}

		e.clock.after(rows)

		entries := e.entries(c, rows)
		if err := e.validate(ctx, conn, entries, rows); err != nil {
			return err
		}

		if err := e.unrecorded(ctx, conn, entries, rows); err != nil {
			return err
		}

		count := 0
		versioned := false

		for _, entry := range entries {
			if entry.migration == nil {
				continue
			}

			m := *entry.migration

			switch {
			case !c.within(m, to):
				continue
			case entry.State == Absorbed:
				if err := e.absorb(ctx, conn, m); err != nil {
					return err
				}
			case runs(entry), rerunsAfter(entry, versioned):
				if err := e.apply(ctx, conn, m); err != nil {
					return err
				}

				count++
				versioned = versioned || m.Kind == Versioned
			}
		}

		if count == 0 {
			e.say("Nothing to apply: the database is up to date.")
		}

		return nil
	})
}

// within reports whether up, through version to if it is set, reaches m. Through
// a version, up applies no code file.
func (c *catalog) within(m Migration, to string) bool {
	return to == "" || m.Kind == Versioned && c.index(m.Version) <= c.index(to)
}

// runs reports whether up applies entry as it stands: a pending migration, or a
// code file that is outdated.
func runs(entry Entry) bool {
	return slices.Contains([]State{Pending, Outdated, Late}, entry.State)
}

// rerunsAfter reports whether up reruns a code file that is up to date, because
// versioned migrations ran before it in the same up. Such a migration may have
// dropped a view the file defines, to change a column the view reads, and the
// file is the only place the view is defined.
func rerunsAfter(entry Entry, versioned bool) bool {
	return versioned && entry.Kind == Repeatable && entry.State == Done
}

// absorb records a baseline without running it, since the database already has
// everything it describes.
func (e *engine) absorb(ctx context.Context, conn *sql.Conn, m Migration) error {
	e.say("Recorded %s: it replaces migrations this database already has.", m.ID())

	return e.history.write(ctx, conn, record{
		Kind:      m.Kind,
		Key:       m.key(),
		Name:      m.Name,
		Checksum:  m.Checksum(),
		AppliedAt: e.clock.next(),
		Success:   true,
	})
}

// check returns the migration's statements and refuses a file that apply cannot
// run, so reset can check every migration that up will run before wiping the
// database.
func (e *engine) check(m Migration) ([]string, error) {
	var statements []string

	if m.run == nil {
		statements = e.d.Runner.Split(e.d, m.body())
		if len(statements) == 0 {
			return nil, fmt.Errorf(
				"%w: %s has no statements. Write them, or put SELECT 1; in it if there is nothing to run. "+
					"To delete the file, put back the snapshot it replaced too, from git",
				ErrBadMigration,
				m.ID(),
			)
		}
	}

	if err := m.checkBody(e.d); err != nil {
		return nil, err
	}

	if m.deferForeignKeys && e.d.Name != "sqlite" {
		return nil, fmt.Errorf("ant: %s: %w", m.ID(), schema.NoDeferral(e.d))
	}

	return statements, nil
}

// apply runs one migration and records it. In a transaction, the two happen
// together, so a crash cannot leave a migration half done or done but unrecorded.
// A file whose statements the database commits as it runs them, as MySQL does
// DDL, runs as a file with no transaction would, since one would not hold.
func (e *engine) apply(ctx context.Context, conn *sql.Conn, m Migration) (err error) {
	statements, err := e.check(m)
	if err != nil {
		return err
	}

	plain := m.noTransaction || slices.ContainsFunc(statements, func(s string) bool {
		return e.d.Runner.ImplicitCommit(e.d, s)
	})

	check := func(context.Context, schema.Querier) error { return nil }

	if m.deferForeignKeys {
		deferred, restore, err := e.d.Runner.DeferForeignKeys(ctx, e.d, conn)
		if err != nil {
			return fmt.Errorf("ant: %s: %w", m.ID(), err)
		}

		check = deferred

		defer func() {
			// The connection goes back to the pool, so the checks come back on
			// whatever happened, and even once the context has ended.
			if restored := restore(context.WithoutCancel(ctx)); restored != nil {
				err = errors.Join(
					err,
					fmt.Errorf("ant: turn foreign key checks back on: %w", restored),
				)
			}
		}()
	}

	started := time.Now()

	r := record{
		Kind:      m.Kind,
		Key:       m.key(),
		Name:      m.Name,
		Checksum:  m.Checksum(),
		AppliedAt: e.clock.next(),
		Success:   true,
	}

	release, err := e.limitLocks(ctx, conn, plain)
	if err != nil {
		return err
	}

	if plain {
		err = e.applyPlain(ctx, conn, m, &r, started, check)
	} else {
		err = e.applyInTx(ctx, conn, m, &r, started, check)
	}

	if restored := release(); err == nil {
		err = restored
	}

	if err != nil {
		return e.lockAdvice(err, !plain)
	}

	e.say("Applied %s (%s)", m.ID(), r.Duration.Round(time.Millisecond))

	if e.config.OnApply != nil {
		e.config.OnApply(Applied{Migration: m, Duration: r.Duration})
	}

	return nil
}

// foreignKeysBroken is the error of a file that ran with its foreign key checks
// deferred and left rows that break one.
func foreignKeysBroken(m Migration, err error) error {
	return fmt.Errorf(
		"ant: migration %s left rows that break a foreign key, checked after it ran "+
			"because it says -- ant:defer-foreign-keys: %w",
		m.ID(),
		err,
	)
}

func (e *engine) applyInTx(
	ctx context.Context,
	conn *sql.Conn,
	m Migration,
	r *record,
	started time.Time,
	check func(context.Context, schema.Querier) error,
) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if set, _ := e.lockTimeout(true); set != "" {
		if _, err := tx.ExecContext(ctx, set); err != nil {
			return fmt.Errorf("ant: set the lock timeout: %w", err)
		}
	}

	if err := e.ran(ctx, tx, m); err != nil {
		return e.explain(m, err, "failed and was rolled back")
	}

	if err := check(ctx, tx); err != nil {
		return fmt.Errorf("%w. It was rolled back", foreignKeysBroken(m, err))
	}

	if err := e.resetSession(ctx, tx); err != nil {
		return err
	}

	r.Duration = time.Since(started)

	if err := e.history.write(ctx, tx, *r); err != nil {
		return fmt.Errorf("ant: record %s: %w", m.ID(), err)
	}

	return tx.Commit()
}

// unfinished is what history says of a migration with no transaction around it
// while it runs, and after a process that died while running it.
const unfinished = "it did not finish: the process running up stopped partway, or is still running it"

// applyPlain runs a migration with no transaction around it. A failure may leave
// part of it applied, so it is recorded, and up refuses to continue until someone
// has looked. It is recorded as failed before it starts, too, so a process that
// is killed partway leaves it failed rather than pending, which up would run
// again from the first statement.
func (e *engine) applyPlain(
	ctx context.Context,
	conn *sql.Conn,
	m Migration,
	r *record,
	started time.Time,
	check func(context.Context, schema.Querier) error,
) error {
	running := *r
	running.Success, running.Error = false, unfinished

	if err := e.history.writeAlone(ctx, conn, running); err != nil {
		return fmt.Errorf("ant: record %s: %w", m.ID(), err)
	}

	var failure error

	if m.run != nil {
		failure = m.run(ctx, e.plain, nil)
	} else {
		failure = e.statements(ctx, conn, m)
	}

	if failure == nil {
		if err := check(ctx, conn); err != nil {
			failure = foreignKeysBroken(m, err)
		}
	} else if m.run == nil {
		failure = e.explain(m, failure, "failed partway, outside a transaction")
	} else {
		failure = fmt.Errorf(
			"ant: migration %s failed partway, outside a transaction: %w",
			m.ID(),
			failure,
		)
	}

	r.Duration = time.Since(started)
	// The context may be why it failed, and these must still run.
	calm := context.WithoutCancel(ctx)
	if err := e.resetSession(calm, conn); err != nil {
		return errors.Join(failure, err)
	}

	if failure != nil {
		r.Success, r.Error = false, failure.Error()

		return errors.Join(failure, e.history.writeAlone(calm, conn, *r))
	}

	// The file has run, so the context ending now must not leave it unfinished.
	return e.history.writeAlone(calm, conn, *r)
}

// statements runs a file's statements one at a time on x, a connection or a
// transaction, and names the one that fails.
func (e *engine) statements(ctx context.Context, x execer, m Migration) error {
	body := m.body()
	split := e.d.Runner.Split(e.d, body)

	lines, ok := splitWithLines(split, body)
	if !ok {
		for _, statement := range split {
			if _, err := x.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("%w\n\nThe statement was:\n%s", err, statement)
			}
		}

		return nil
	}

	for _, s := range lines {
		if _, err := x.ExecContext(ctx, s.text); err != nil {
			return &statementError{
				line:    s.line,
				skipped: s.skipped,
				text:    s.text,
				err:     err,
			}
		}
	}

	return nil
}

func (e *engine) resetSession(ctx context.Context, x execer) error {
	statement := e.d.Runner.SessionReset(e.d)
	if statement == "" {
		return nil
	}

	_, err := x.ExecContext(ctx, statement)

	return err
}

// ran runs a migration inside tx, a file one statement at a time. PostgreSQL runs
// a whole file as one string, but a failure then says nothing about which
// statement it was unless the driver sends a position, which DDL and constraint
// errors do not (#303). SQL Server cannot run a file with GO in it as one string
// at all, as GO is no SQL (#565). It is one round trip per statement instead of
// one per file, which a large data migration notices.
//
// A file that ends its own transaction never gets here: checkBody has refused it
// before the transaction began.
func (e *engine) ran(ctx context.Context, tx *sql.Tx, m Migration) error {
	if m.run == nil {
		return e.statements(ctx, tx, m)
	}

	db, err := e.bind(tx)
	if err != nil {
		return err
	}

	return m.run(ctx, db, tx)
}

// statementError is a statement that failed, with where it starts in the file.
// line is the statement's first line that carries code; skipped counts the
// leading comment and blank lines before it, which a position, counted from the
// statement's text, still includes.
type statementError struct {
	line    int
	skipped int
	text    string
	err     error
}

func (e *statementError) Error() string { return e.err.Error() }
func (e *statementError) Unwrap() error { return e.err }

// lineOf returns the line in the file that offset points at, where offset is a
// position within this statement in characters from 1, as a driver sends it, or
// the statement's first code line when it is past the text. The offset counts
// from the statement's text, comment lines included, so the lines skipped before
// its code come off.
func (e *statementError) lineOf(offset int) int {
	runes := []rune(e.text)
	if offset < 1 || offset > len(runes) {
		return e.line
	}

	return e.line - e.skipped + strings.Count(string(runes[:offset-1]), "\n")
}

// splitWithLines matches each statement Split returns back to the line it starts
// on, by finding it in the script in order. Split keeps the comments before a
// statement with it, so the line is the first that carries code, not the first
// comment. A statement Split rebuilt, so that it is not a substring of the
// script, leaves ok false, and the statements run with no lines to name.
func splitWithLines(statements []string, script string) ([]splitLine, bool) {
	out := make([]splitLine, 0, len(statements))

	offset := 0

	for _, statement := range statements {
		begin, ok := findStatement(script, statement, offset)
		if !ok {
			return nil, false
		}

		code := lineOfCode(script[begin : begin+len(statement)])
		out = append(out, splitLine{
			line:    strings.Count(script[:begin], "\n") + code,
			skipped: code - 1,
			text:    statement,
		})

		// Look past this statement for the next, so two alike are told apart.
		offset = begin + len(statement)
	}

	return out, true
}

// findStatement returns where the statement starts in script at or after from.
//
// A statement starts where the one before it ended: at the top of the file, or
// after the semicolon, or the line of its client's own, that closed the previous
// statement. A match anywhere else,
// as inside a comment that quotes the statement, is another occurrence, and the
// search moves past it rather than taking it, so a comment above cannot claim the
// statement's line.
func findStatement(script, statement string, from int) (int, bool) {
	for from <= len(script) {
		at := strings.Index(script[from:], statement)
		if at < 0 {
			return 0, false
		}

		begin := from + at
		if beginsStatement(script, begin) {
			return begin, true
		}

		from = begin + 1
	}

	return 0, false
}

// clientLine is a line that ends a statement and is not SQL: GO, which SQL
// Server's tools read, with a count or a comment after it if any, and
// DELIMITER, which MySQL's does.
var clientLine = regexp.MustCompile(`(?i)^\s*(GO(\s+\d+)?\s*(--.*|/\*.*)?|DELIMITER\s+\S+)\s*$`)

// beginsStatement reports whether i is where a statement starts: at the top of
// the script, or after the semicolon or the client's line that ended the one
// before, with only whitespace between.
func beginsStatement(script string, i int) bool {
	if i == 0 {
		return true
	}

	for j := i - 1; j >= 0; j-- {
		switch script[j] {
		case ' ', '\t', '\r', '\n':
			continue
		case ';':
			return true
		default:
			// The last line above that holds anything, if i is not on it.
			end := j + strings.IndexByte(script[j:i]+"\n", '\n')

			return end < i && clientLine.MatchString(
				strings.TrimRight(script[strings.LastIndexByte(script[:j], '\n')+1:end], "\r"),
			)
		}
	}

	return true
}

// lineOfCode returns the line within text that first carries code, counting
// from 1, skipping the blank lines and the comments before it: a line comment to
// its line's end, and a block comment to where it closes, over the lines it
// runs and the block comments nested in it, as PostgreSQL reads them. Text that
// is all comment gives its last line.
func lineOfCode(text string) int {
	i := 0

	for i < len(text) {
		switch {
		case text[i] == ' ' || text[i] == '\t' || text[i] == '\r' || text[i] == '\n':
			i++
		case strings.HasPrefix(text[i:], "--"):
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				return 1 + strings.Count(text, "\n")
			}

			i += end + 1
		case strings.HasPrefix(text[i:], "/*"):
			i = afterBlockComment(text, i)
		default:
			return 1 + strings.Count(text[:i], "\n")
		}
	}

	return 1 + strings.Count(text, "\n")
}

// afterBlockComment returns where the block comment that opens at i ends, past
// its closing mark, or the end of text when it is never closed.
func afterBlockComment(text string, i int) int {
	depth := 0

	for i < len(text) {
		switch {
		case strings.HasPrefix(text[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(text[i:], "*/"):
			depth--
			i += 2

			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}

	return len(text)
}

type splitLine struct {
	line    int
	skipped int
	text    string
}

// explain adds the failing migration, its line, and the database's own detail to
// err. A driver that sends a position gives the line within the text it ran; a
// statement ran() ran alone is positioned within that statement, so the file
// before it is added. A driver that sends no position, as for most DDL and
// constraint errors, leaves it to the statement that failed, which ran() knows.
func (e *engine) explain(m Migration, err error, what string) error {
	failure := e.d.Runner.Explain(e.d, err)
	where, more := "", ""

	failed, isStatement := errors.AsType[*statementError](err)
	body := m.body()

	switch {
	case failure.Offset > 0 && isStatement:
		if line := failed.lineOf(failure.Offset); line > 0 {
			where, more = lineText(body, line)
		}
	case failure.Offset > 0:
		if runes := []rune(body); failure.Offset <= len(runes) {
			line := strings.Count(string(runes[:failure.Offset-1]), "\n") + 1
			where, more = lineText(body, line)
		}
	case isStatement:
		where, more = lineText(body, failed.line)
	}

	if failure.Detail != "" {
		more += "\n  " + failure.Detail
	}

	if failure.Hint != "" {
		more += "\n  Hint: " + failure.Hint
	}

	return fmt.Errorf(
		"ant: migration %s %s%s: %w%s",
		m.ID(),
		what,
		where,
		err,
		more,
	)
}

// lineText returns the ", at line N" part and the numbered source line, for a
// line of the file, or nothing when it is out of range.
func lineText(script string, line int) (string, string) {
	lines := strings.Split(script, "\n")
	if line < 1 || line > len(lines) {
		return "", ""
	}

	return fmt.Sprintf(", at line %d", line), fmt.Sprintf(
		"\n\n  %d | %s",
		line,
		strings.TrimSpace(lines[line-1]),
	)
}
