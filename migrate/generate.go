package migrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/skudra-go/ant/schema"
)

// tool runs the commands that need no database.
type tool struct {
	d          *schema.Dialect
	config     Config
	source     Source
	registered []Migration
	models     func() (*schema.Schema, error)
	// ask puts a yes or no question to a person, if one is there.
	ask    func(question string) bool
	colors palette
}

func (t *tool) say(format string, args ...any) { fmt.Fprintf(t.config.Out, format+"\n", args...) }

func (t *tool) catalog(ctx context.Context) (*catalog, error) {
	return load(ctx, t.source, t.registered)
}

// drafts is catalog for the commands that write the first migration, which
// create the versions folder, and for check, which reports a project with no
// migrations as one with pending changes: a folder not there yet is empty.
func (t *tool) drafts(ctx context.Context) (*catalog, error) {
	return load(ctx, creating{t.source}, t.registered)
}

// snapshot returns what the last migration left, or nil if nothing was generated.
func (t *tool) snapshot(ctx context.Context) (*schema.Schema, error) {
	s, err := readSnapshot(ctx, t.source)
	if err != nil {
		return nil, err
	}

	if s != nil && s.Dialect != "" && s.Dialect != t.d.Name {
		return nil, fmt.Errorf(
			"ant: snapshot is for %s and this is %s: set Config.PerDialect to keep them apart",
			s.Dialect,
			t.d.Name,
		)
	}

	return s, nil
}

// plan compares the snapshot with the models.
func (t *tool) plan(ctx context.Context, renames []string) (*schema.Plan, *schema.Schema, error) {
	old, err := t.snapshot(ctx)
	if err != nil {
		return nil, nil, err
	}

	target, err := t.models()
	if err != nil {
		return nil, nil, err
	}

	plan, err := schema.Diff(old, target, renames...)
	if err != nil {
		return nil, nil, err
	}

	schema.Backfill(t.d, plan)

	return plan, target, nil
}

// compose names a new migration.
func (t *tool) compose(c *catalog, name, text string) (Migration, error) {
	return t.composeAt(c, name, text, time.Now())
}

// composeAt is compose for a file written at a given time, which a name may say.
func (t *tool) composeAt(c *catalog, name, text string, now time.Time) (Migration, error) {
	cleaned := slug(name)
	if cleaned == "" {
		return Migration{}, fmt.Errorf(
			"%w: give the migration a name, such as add_bio",
			ErrBadMigration,
		)
	}

	file := t.config.Name(Next{Version: nextVersion(c.versioned), Name: cleaned, Time: now})

	// A plain name goes next to the last migration to run, and so runs after it.
	if !strings.Contains(file, "/") {
		file = path.Join(c.folder(), file)
	}

	version, label, ok := t.config.Parse(path.Base(file))
	if !ok {
		return Migration{}, fmt.Errorf(
			"%w: Config.Name made %q, which Config.Parse cannot read",
			ErrBadMigration,
			path.Base(file),
		)
	}

	return Migration{
		Kind:    Versioned,
		Version: version,
		Name:    label,
		File:    file,
		SQL:     text,
	}, nil
}

// diff writes a migration for what changed in the models, and moves the snapshot.
func (t *tool) diff(ctx context.Context, name string, renames []string, empty, dry bool) error {
	store, err := t.config.store()
	if err != nil {
		return err
	}

	c, err := t.drafts(ctx)
	if err != nil {
		return err
	}

	if err := t.inStep(ctx, c); err != nil {
		return err
	}

	if empty {
		return t.writeEmpty(ctx, store, c, name, dry)
	}

	plan, target, err := t.plan(ctx, renames)
	if err != nil {
		return err
	}

	if plan.Empty() {
		t.say("No changes: the models match the snapshot.")

		return nil
	}

	if plan, target, err = t.resolveHints(ctx, plan, target, renames); err != nil {
		return err
	}

	if done, err := t.nothingToRun(ctx, store, c, plan, target, dry); done || err != nil {
		return err
	}

	files, err := t.files(c, name, plan)
	if err != nil {
		return err
	}

	if dry {
		for i, f := range files {
			if len(files) > 1 {
				fmt.Fprintf(t.config.Out, "-- File %d of %d: %s\n", i+1, len(files), f.File)
			}

			fmt.Fprint(t.config.Out, f.SQL)

			if i < len(files)-1 {
				fmt.Fprintln(t.config.Out)
			}
		}

		return nil
	}

	target.Latest = files[len(files)-1].ID()

	data, err := target.Encode()
	if err != nil {
		return err
	}

	for _, f := range files {
		if err := store.Save(ctx, f.Migration); err != nil {
			return err
		}
	}

	if err := store.SaveSnapshot(ctx, data); err != nil {
		return err
	}

	for _, f := range files {
		t.say("Wrote %s", t.location(f.Migration))

		for _, change := range f.plan.Changes {
			t.say("  %s", change)
		}
	}

	for _, f := range files {
		for _, change := range f.plan.Changes {
			if warning := t.d.Warning(change); warning != "" {
				t.say("%s %s", t.colors.paint(yellow, "Warning:"), warning)
			}
		}

		for _, hint := range f.plan.Hints {
			t.say("Possible rename: %s. The file says how to keep the data.", hint)
		}
	}

	if len(files) > 1 {
		t.say(
			"Some of these cannot run in one transaction with the rest, so they have files of their own.",
		)

		t.say("Review them, then apply them with: up")

		return nil
	}

	t.say("Review it, then apply it with: up")

	return nil
}

// planned is a migration to write, and the changes it makes.
type planned struct {
	Migration

	plan *schema.Plan
}

// files writes a plan as the migrations it needs: one, unless some of its
// changes refuse the transaction the others need.
func (t *tool) files(c *catalog, name string, plan *schema.Plan) ([]planned, error) {
	parts, err := plan.Split(t.d)
	if err != nil {
		return nil, err
	}

	out, err := t.render(c, name, parts)
	if err != nil {
		return nil, err
	}

	for i := 1; i < len(out); i++ {
		// Config.Name gave the files no order of their own, as one that names
		// them by the day does, so they stay together.
		if compareVersions(out[i].Version, out[i-1].Version) <= 0 {
			return t.render(c, name, []*schema.Plan{plan})
		}
	}

	return out, nil
}

// render writes each part of a plan as a migration, one after the other.
func (t *tool) render(c *catalog, name string, parts []*schema.Plan) ([]planned, error) {
	now := time.Now()

	var out []planned

	for i, part := range parts {
		text, err := t.config.Render(part, t.d)
		if err != nil {
			return nil, err
		}

		// A name by time needs a time of its own for each file.
		m, err := t.composeAt(
			c,
			partName(name, parts, i),
			text,
			now.Add(time.Duration(i)*time.Second),
		)
		if err != nil {
			return nil, err
		}

		out = append(out, planned{Migration: m, plan: part})

		next := *c
		next.versioned = append(slices.Clone(c.versioned), m)
		c = &next
	}

	return out, nil
}

// partName names file i of the parts of a plan: the main one has the name
// given, and the others say what they are for.
func partName(name string, parts []*schema.Plan, i int) string {
	switch {
	case len(parts) == 1:
		return name
	case parts[i].Online():
		return name + "_indexes"
	case i == 0 && addsValue(parts[i]):
		return name + "_values"
	}

	return name
}

func addsValue(p *schema.Plan) bool {
	return slices.ContainsFunc(p.Changes, func(c schema.Change) bool {
		_, ok := c.(schema.AddEnumValue)

		return ok
	})
}

// nothingToRun moves the snapshot alone, and reports true, for a plan whose
// changes the database has no statement for, as SQLite has none for a comment
// or a constraint's name: a file with no statement is one up refuses. A change
// with a warning still gets its file, for a person to write what it needs.
func (t *tool) nothingToRun(
	ctx context.Context,
	store Store,
	c *catalog,
	plan *schema.Plan,
	target *schema.Schema,
	dry bool,
) (bool, error) {
	if len(plan.Hints) > 0 || len(plan.Warnings()) > 0 {
		return false, nil
	}

	statements, err := schema.Statements(t.d, plan)
	if err != nil || len(statements) > 0 {
		return false, err
	}

	t.say(
		"No migration: %s has nothing to run for these changes, so only the snapshot records them:",
		t.d.Name,
	)

	for _, change := range plan.Changes {
		t.say("  %s", change)
	}

	if dry {
		return true, nil
	}

	if newest := c.newest(); newest != nil {
		target.Latest = newest.ID()
	}

	data, err := target.Encode()
	if err != nil {
		return true, err
	}

	return true, store.SaveSnapshot(ctx, data)
}

// resolveHints asks about each possible rename, when someone is there to answer.
// A rename can use up the columns of other hints, so each answer means a new plan.
func (t *tool) resolveHints(
	ctx context.Context,
	plan *schema.Plan,
	target *schema.Schema,
	renames []string,
) (*schema.Plan, *schema.Schema, error) {
	declined := map[string]bool{}

	for {
		var hint *schema.Hint

		for i := range plan.Hints {
			if !declined[plan.Hints[i].Flag()] {
				hint = &plan.Hints[i]

				break
			}
		}

		if hint == nil || t.ask == nil {
			return plan, target, nil
		}

		if !t.ask(fmt.Sprintf("%s. Is this a rename?", *hint)) {
			declined[hint.Flag()] = true

			continue
		}

		renames = append(renames, hint.Flag())

		var err error
		if plan, target, err = t.plan(ctx, renames); err != nil {
			return nil, nil, err
		}
	}
}

func (t *tool) location(m Migration) string {
	return path.Join(t.config.Dir, t.config.VersionsDir, m.File)
}

// writeEmpty adds a file to fill by hand. Models and snapshot stay as they are.
func (t *tool) writeEmpty(
	ctx context.Context,
	store Store,
	c *catalog,
	name string,
	dry bool,
) error {
	text := "-- Written by hand. Plain SQL, run in one transaction.\n-- Add -- ant:no-transaction above for statements that cannot run in one.\n\n"

	m, err := t.compose(c, name, text)
	if err != nil {
		return err
	}

	if dry {
		fmt.Fprint(t.config.Out, text)

		return nil
	}

	if err := store.Save(ctx, m); err != nil {
		return err
	}

	old, err := t.snapshot(ctx)
	if err != nil {
		return err
	}

	if old == nil {
		old = &schema.Schema{Format: schema.Format, Dialect: t.d.Name}
	}

	old.Latest = m.ID()

	data, err := old.Encode()
	if err != nil {
		return err
	}

	if err := store.SaveSnapshot(ctx, data); err != nil {
		return err
	}

	t.say("Wrote %s", t.location(m))

	return nil
}

// acceptModels records the models as the snapshot without writing a migration,
// for changes made by hand and for resolving a merge.
func (t *tool) acceptModels(ctx context.Context) error {
	store, err := t.config.store()
	if err != nil {
		return err
	}

	c, err := t.catalog(ctx)
	if err != nil {
		return err
	}

	target, err := t.models()
	if err != nil {
		return err
	}

	if newest := c.newest(); newest != nil {
		target.Latest = newest.ID()
	}

	data, err := target.Encode()
	if err != nil {
		return err
	}

	if err := store.SaveSnapshot(ctx, data); err != nil {
		return err
	}

	t.say("The snapshot now matches the models, and no migration was written.")

	return nil
}

// adopt starts migrations on an existing project: a dump of the schema becomes
// the first migration, so new databases get everything, including what models do
// not describe, and the models become the snapshot.
func (t *tool) adopt(ctx context.Context, file, name string) error {
	store, err := t.config.store()
	if err != nil {
		return err
	}

	c, err := t.drafts(ctx)
	if err != nil {
		return err
	}

	if len(c.versioned) > 0 {
		return fmt.Errorf(
			"%w: this project already has migrations. Use baseline to record them as applied",
			ErrBadMigration,
		)
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}

	dump, err := readDump(file, data)
	if err != nil {
		return err
	}

	body, roles := withoutRoles(t.d, withoutMetaCommands(dump))
	body, drops := withoutDrops(t.d, body)
	text := fmt.Sprintf(
		"-- The schema as it was when this project adopted ant, from %s.\n\n%s",
		schema.Comment(filepath.Base(file)),
		body,
	)

	m, err := t.compose(c, name, text)
	if err != nil {
		return err
	}

	target, err := t.models()
	if err != nil {
		return err
	}

	target.Latest = m.ID()

	snapshot, err := target.Encode()
	if err != nil {
		return err
	}

	if err := store.Save(ctx, m); err != nil {
		return err
	}

	if err := store.SaveSnapshot(ctx, snapshot); err != nil {
		return err
	}

	t.say("Wrote %s, and the snapshot from your models.", t.location(m))

	if roles > 0 {
		t.say(
			"Left out %d statements that give tables to roles or grant to them (OWNER TO, GRANT, REVOKE): "+
				"a database owned by another role could not run them. Grants the application needs "+
				"belong in a migration of their own. A dump made with pg_dump --no-owner --no-privileges "+
				"has none.",
			roles,
		)
	}

	if drops > 0 {
		t.say(
			"Left out %d statements that drop tables, views or databases (DROP TABLE, DROP VIEW, DROP DATABASE): "+
				"running them on a database that already has the schema would empty its tables. "+
				"mysqldump and mariadb-dump write them unless given --skip-add-drop-table; pg_dump needs no flag.",
			drops,
		)
	}

	t.say(
		"New databases run that file. On each database that already has this schema, run: baseline %s",
		m.Version,
	)

	return nil
}

// readDump checks that a schema dump is UTF-8 and strips any leading UTF-8 BOM.
// Redirection in Windows PowerShell 5.1 writes UTF-16, which databases reject
// when the baseline runs (#642).
func readDump(file string, data []byte) (string, error) {
	if bytes.HasPrefix(data, []byte{0xff, 0xfe}) ||
		bytes.HasPrefix(data, []byte{0xfe, 0xff}) {
		return "", fmt.Errorf(
			"%w: %s is UTF-16, not UTF-8. Re-save it as UTF-8, or dump with -f %s "+
				"instead of redirecting with > in PowerShell",
			ErrBadMigration,
			file,
			filepath.Base(file),
		)
	}

	return strings.TrimPrefix(string(data), utf8BOM), nil
}

// withoutRoles removes the statements of a dump that name roles: ownership and
// privileges. They hold the roles of the database dumped, so the baseline failed
// on any database owned by another, as in CI or on a managed service (#191).
// pg_dump writes each on a line of its own. Only a line that is a whole
// statement of the script goes, so one inside a function's body stays. It
// returns how many it removed.
func withoutRoles(d *schema.Dialect, text string) (string, int) {
	return withoutStatements(d, text, func(statement string) bool {
		upper := strings.ToUpper(statement)

		return strings.HasPrefix(upper, "ALTER ") && strings.Contains(upper, " OWNER TO ") ||
			strings.HasPrefix(upper, "GRANT ") ||
			strings.HasPrefix(upper, "REVOKE ") ||
			strings.HasPrefix(upper, "ALTER DEFAULT PRIVILEGES ")
	})
}

// withoutDrops removes the statements that drop tables, views or databases. A
// baseline runs on databases that already have the schema, so a DROP would empty
// their tables: mysqldump and mariadb-dump write one before each table unless
// told not to. A DROP the script repeats stays: those dumps make a placeholder
// for each view first, and drop that one to make the view. It returns how many
// it removed.
func withoutDrops(d *schema.Dialect, text string) (string, int) {
	seen := map[string]bool{}

	return withoutStatements(d, text, func(statement string) bool {
		upper := strings.ToUpper(statement)

		if !strings.HasPrefix(upper, "DROP TABLE ") &&
			!strings.HasPrefix(upper, "DROP VIEW ") &&
			!strings.HasPrefix(upper, "DROP DATABASE ") {
			return false
		}

		repeated := seen[statement]
		seen[statement] = true

		return !repeated
	})
}

// withoutStatements removes the lines of a script that are whole statements
// match accepts. Only a line that is a whole statement of the script goes, so one
// inside a function's body stays. It returns how many it removed.
func withoutStatements(d *schema.Dialect, text string, match func(string) bool) (string, int) {
	var (
		cuts [][2]int
		pos  int
	)

	for _, statement := range d.Runner.Split(d, text) {
		// Split returns each statement as it is in the script, so it is found
		// from where the last one ended; only whitespace lies between them.
		i := strings.Index(text[pos:], statement)
		if i < 0 {
			continue
		}

		at := pos + i
		pos = at + len(statement)

		// Split keeps the comments before a statement with it. They are not
		// part of what the statement says, and stay in the script.
		lines := strings.Split(statement, "\n")
		first := 0
		offset := 0

		for first < len(lines)-1 && isCommentOrBlank(lines[first]) {
			offset += len(lines[first]) + 1
			first++
		}

		said := unwrapped(strings.Join(lines[first:], "\n"))
		if !match(strings.Join(strings.Fields(said), " ")) {
			continue
		}

		from := at + offset
		for from > 0 && (text[from-1] == ' ' || text[from-1] == '\t') {
			from--
		}

		to := skipBlanks(text, pos, false)
		if to < len(text) && text[to] == ';' {
			to++
		}

		to = skipBlanks(text, to, true)
		if to < len(text) && text[to] == '\n' {
			to++
		}

		cuts = append(cuts, [2]int{from, to})
	}

	var b strings.Builder

	prev := 0

	for _, cut := range cuts {
		b.WriteString(text[prev:cut[0]])

		prev = cut[1]
	}

	b.WriteString(text[prev:])

	return b.String(), len(cuts)
}

// unwrapped returns what a statement says past the comments before it, and
// out of MySQL's version comment, whose text the server runs, such as
// /*!50001 DROP VIEW v*/. Split leaves out the ones no server runs but
// /*!999999, with which mariadb-dump starts its first statement.
func unwrapped(statement string) string {
	for {
		statement = strings.TrimSpace(statement)

		if line, after, more := strings.Cut(statement, "\n"); more && isCommentOrBlank(line) {
			statement = after

			continue
		}

		inside, commented := strings.CutPrefix(statement, "/*")
		if !commented {
			return statement
		}

		comment, rest, closed := strings.Cut(inside, "*/")
		if !closed {
			return statement
		}

		version, runs := strings.CutPrefix(strings.TrimPrefix(comment, "M"), "!")
		if runs && !strings.HasPrefix(version, "999999") {
			return strings.TrimSpace(strings.TrimLeft(version, "0123456789") + rest)
		}

		statement = rest
	}
}

// isCommentOrBlank reports whether a line of a script says nothing: it is blank,
// or only a comment.
func isCommentOrBlank(line string) bool {
	line = strings.TrimSpace(line)

	return line == "" || strings.HasPrefix(line, "--") || strings.HasPrefix(line, "#")
}

// skipBlanks returns the index after the spaces and tabs from i, and after the
// carriage returns too when cr is set.
func skipBlanks(text string, i int, cr bool) int {
	for i < len(text) && (text[i] == ' ' || text[i] == '\t' || cr && text[i] == '\r') {
		i++
	}

	return i
}

// withoutMetaCommands removes psql commands, such as the \\restrict lines recent
// versions of pg_dump write, which only psql understands.
func withoutMetaCommands(text string) string {
	var b strings.Builder

	for line := range strings.Lines(text) {
		if !strings.HasPrefix(line, "\\") {
			b.WriteString(line)
		}
	}

	return b.String()
}

// staleSnapshotNote says why the snapshot is behind the newest migration
// file: a file added by hand, or a merge. Each cause names its fix.
func staleSnapshotNote(old, newest string) string {
	return fmt.Sprintf(
		"it was written for %s, and the newest file is %s. If a file was added by hand, "+
			"start it with diff --empty <name>; if a merge added it, renumber if needed, then run snapshot",
		old,
		newest,
	)
}

// inStep fails if the snapshot was not written for the newest migration file,
// so a diff from it would be measured from the wrong place. A snapshot written
// for a file that is gone is one whose change no file holds any more: diff
// found no changes, as the snapshot had them, and running snapshot then made
// check pass with the change in no migration at all (#179).
func (t *tool) inStep(ctx context.Context, c *catalog) error {
	old, err := t.snapshot(ctx)
	if err != nil || old == nil || old.Latest == "" {
		return err
	}

	if !slices.ContainsFunc(c.versioned, func(m Migration) bool { return m.ID() == old.Latest }) {
		return fmt.Errorf(
			"%w: it was written for %s, which has no file. If you deleted that file to write "+
				"it again, put back the snapshot it replaced, from git, then run diff",
			ErrStaleSnapshot,
			old.Latest,
		)
	}

	if newest := c.newest(); newest != nil && old.Latest != newest.ID() {
		return fmt.Errorf(
			"%w: %s",
			ErrStaleSnapshot,
			staleSnapshotNote(old.Latest, newest.ID()),
		)
	}

	return nil
}

// check fails if the migration files and models are not in step. It needs no
// database, so it suits CI.
func (t *tool) check(ctx context.Context) error {
	c, err := t.drafts(ctx)
	if err != nil {
		return err
	}

	if err := t.inStep(ctx, c); err != nil {
		return err
	}

	plan, _, err := t.plan(ctx, nil)
	if err != nil {
		return err
	}

	if !plan.Empty() {
		lines := make([]string, len(plan.Changes))

		for i, change := range plan.Changes {
			lines[i] = "  " + change.String()
		}

		return fmt.Errorf(
			"%w. Run diff to write them:\n%s",
			ErrPendingChanges,
			strings.Join(lines, "\n"),
		)
	}

	t.say("OK: models, snapshot, and migrations agree.")

	return nil
}

// inspect prints what the models describe, all of it or one table.
func (t *tool) inspect(only string) error {
	target, err := t.models()
	if err != nil {
		return err
	}

	found := false

	for _, table := range target.Tables {
		if only != "" && table.Name != only && table.Ref().String() != only {
			continue
		}

		found = true

		t.say("%s", table.Ref())

		for _, c := range table.Columns {
			line := "  " + c.Name + " " + c.Type

			if !c.Nullable {
				line += " NOT NULL"
			}

			if c.Identity {
				line += " GENERATED"
			}

			if c.Default != "" {
				line += " DEFAULT " + c.Default
			}

			t.say("%s", line)
		}

		if k := table.PrimaryKey; k != nil {
			t.say("  primary key (%s)", strings.Join(k.Columns, ", "))
		}

		for _, k := range table.Uniques {
			t.say("  unique (%s)", strings.Join(k.Columns, ", "))
		}

		for _, k := range table.ForeignKeys {
			t.say(
				"  foreign key (%s) to %s (%s)",
				strings.Join(k.Columns, ", "),
				k.RefTable,
				strings.Join(k.RefColumns, ", "),
			)
		}

		for _, i := range table.Indexes {
			t.say("  index %s", i.Name)
		}

		for _, c := range table.Checks {
			t.say("  check %s: %s", c.Name, c.Expr)
		}
	}

	if only != "" && !found {
		return fmt.Errorf("no table %s in the models", only)
	}

	return nil
}

// dump writes the whole schema as SQL.
func (t *tool) dump(ctx context.Context, fromSnapshot bool) (string, error) {
	var (
		target *schema.Schema
		err    error
	)

	if fromSnapshot {
		if target, err = t.snapshot(ctx); err == nil && target == nil {
			return "", errors.New("ant: no snapshot yet: run diff first")
		}
	} else {
		target, err = t.models()
	}

	if err != nil {
		return "", err
	}

	plan, err := schema.Diff(nil, target)
	if err != nil {
		return "", err
	}

	return t.config.Render(plan, t.d)
}

// squash replaces every versioned migration with one baseline. Databases that
// already have them absorb it, and fresh ones run it, so nothing needs
// coordinating between environments.
func (t *tool) squash(ctx context.Context, name string, keep bool) error {
	store, err := t.config.store()
	if err != nil {
		return err
	}

	c, err := t.catalog(ctx)
	if err != nil {
		return err
	}

	if c.newest() == nil {
		return fmt.Errorf("%w: nothing to squash", ErrBadMigration)
	}

	if err := t.check(ctx); err != nil {
		return err
	}

	// Folders can run another migration last than the one with the highest
	// version, and a database has everything once it has both.
	last := c.versioned[len(c.versioned)-1].Version
	through := slices.MaxFunc(c.versioned, byVersion).Version
	replaces := through

	if last != through {
		replaces += " last " + last
	}

	var dropped []string

	for _, m := range c.versioned {
		if m.run != nil {
			dropped = append(dropped, m.ID())
		}
	}

	var body strings.Builder

	if keep {
		// A directive only counts at the top, so one from inside moves up.
		if slices.ContainsFunc(
			c.versioned,
			func(m Migration) bool { return m.run == nil && m.noTransaction },
		) {
			body.WriteString(schema.NoTransaction + "\n\n")
		}

		if slices.ContainsFunc(
			c.versioned,
			func(m Migration) bool { return m.run == nil && m.deferForeignKeys },
		) {
			body.WriteString(schema.DeferForeignKeys + "\n\n")
		}

		bodies := joinedBodies(t.d, c.versioned)

		for i, m := range c.versioned {
			if m.run == nil {
				fmt.Fprintf(&body, "-- From %s\n%s\n\n", m.ID(), bodies[i])
			} else {
				fmt.Fprintf(
					&body,
					"-- Skipped Go migration %s: new databases will not run it\n\n",
					m.ID(),
				)
			}
		}
	} else {
		text, err := t.dump(ctx, true)
		if err != nil {
			return err
		}

		body.WriteString(text)
	}

	text := fmt.Sprintf(
		"-- %s %s\n-- Replaces every migration through %s. Databases that have them record this file\n-- without running it, and new databases run it.\n\n%s",
		replacesDirective,
		replaces,
		through,
		body.String(),
	)

	m, err := t.compose(c, name, text)
	if err != nil {
		return err
	}

	if err := store.Save(ctx, m); err != nil {
		return err
	}

	for _, old := range c.versioned {
		if old.run == nil {
			if err := store.Remove(ctx, old); err != nil {
				return err
			}
		}
	}

	snapshot, err := t.snapshot(ctx)
	if err != nil {
		return err
	}

	// With only migrations written by hand, nothing has written a snapshot yet.
	if snapshot == nil {
		if snapshot, err = t.models(); err != nil {
			return err
		}
	}

	snapshot.Latest = m.ID()

	data, err := snapshot.Encode()
	if err != nil {
		return err
	}

	if err := store.SaveSnapshot(ctx, data); err != nil {
		return err
	}

	t.say(
		"Wrote %s, replacing %d migrations through %s.",
		t.location(m),
		countFiles(c),
		through,
	)

	if !keep {
		t.say(
			"%s a squash keeps what the models describe. Anything written by hand, such as extensions, types, triggers, or data, is gone from this file. Add it back, or squash with --keep to join the old files instead.",
			t.colors.paint(yellow, "Warning:"),
		)
	}

	if len(dropped) > 0 {
		t.say(
			"Warning: Go migrations cannot be squashed into SQL, so new databases will no longer run: %s. Move any needed changes into the baseline, or into a new Go migration.",
			strings.Join(dropped, ", "),
		)
	}

	return nil
}

func countFiles(c *catalog) int {
	return len(
		slices.DeleteFunc(
			slices.Clone(c.versioned),
			func(m Migration) bool { return m.run != nil },
		),
	)
}

// delimiterLine is the line of MySQL's client that sets what ends a statement.
var delimiterLine = regexp.MustCompile(`(?im)^[ \t]*DELIMITER[ \t]+(\S+)[ \t\r]*$`)

// goLine is a GO line of SQL Server's tools.
var goLine = regexp.MustCompile(`(?im)^[ \t]*GO([ \t]+\d+)?[ \t]*(--.*)?\r?$`)

// goEnd is a goLine at the end of a file.
var goEnd = regexp.MustCompile(`(?i)(^|\n)[ \t]*GO([ \t]+\d+)?[ \t]*(--[^\n]*)?$`)

// joinedBodies returns the body of each migration, or "" for one in Go, ended so that the
// one joined after it runs as it does by itself.
//
// On SQL Server they end in GO if one of them needs it: a procedure or view runs to
// there and has to start after one (#896), and a GO 3 repeats what came since the last.
// Others don't get it, and the last never does, since GO is no SQL, and the output of
// script --plain can go to a tool that sends it to the server as it is.
func joinedBodies(d *schema.Dialect, migrations []Migration) []string {
	out := make([]string, len(migrations))
	last, batches := -1, false

	for i, m := range migrations {
		if m.run != nil {
			continue
		}

		last = i
		out[i] = strings.TrimSpace(m.body())
		batches = batches || goLine.MatchString(out[i]) || !closes(d, out[i], "\n;")
	}

	batches = batches && len(d.Runner.Split(d, "SELECT 1\nGO\nSELECT 2")) == 2

	for i, m := range migrations {
		switch {
		case m.run != nil:
		case !batches:
			out[i] = closedBody(d, out[i])
		case i != last && !goEnd.MatchString(out[i]):
			out[i] += "\nGO"
		}
	}

	return out
}

// closes reports whether body ends at end, so that what is joined after it is read by
// itself. The splitter says what an ending does in this database: with the right one, two
// statements after it are two more.
func closes(d *schema.Dialect, body, end string) bool {
	after := d.Runner.Split(d, body+end+"\nSELECT 1;\nSELECT 2")

	return len(after) == len(d.Runner.Split(d, body))+2 && after[len(after)-1] == "SELECT 2"
}

// closedBody returns a trimmed body with what it lacks to end it. A last statement with
// no closing semicolon gets one, on its own line so that a trailing comment cannot
// swallow it (#858), and a DELIMITER that MySQL's client was left with is set back (#897).
func closedBody(d *schema.Dialect, body string) string {
	ends := []string{"", "\n;"}

	if set := delimiterLine.FindAllStringSubmatch(body, -1); set != nil {
		ends = append(ends, "\nDELIMITER ;", "\n"+set[len(set)-1][1]+"\nDELIMITER ;")
	}

	for _, end := range ends {
		if closes(d, body, end) {
			return body + end
		}
	}

	return body
}
