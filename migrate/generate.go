package migrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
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
	ask func(question string) bool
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

	version, label, ok := t.config.Parse(file)
	if !ok {
		return Migration{}, fmt.Errorf(
			"%w: Config.Name made %q, which Config.Parse cannot read",
			ErrBadMigration,
			file,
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
				t.say("Warning: %s", warning)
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

	if last := c.lastFile(); last != nil {
		target.Latest = last.ID()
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

	if last := c.lastFile(); last != nil {
		target.Latest = last.ID()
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

	body, roles := withoutRoles(t.d, withoutMetaCommands(string(data)))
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

	t.say(
		"New databases run that file. On each database that already has this schema, run: baseline %s",
		m.Version,
	)

	return nil
}

// withoutRoles removes the statements of a dump that name roles: ownership and
// privileges. They hold the roles of the database dumped, so the baseline failed
// on any database owned by another, as in CI or on a managed service (#191).
// pg_dump writes each on a line of its own. Only a line that is a whole
// statement of the script goes, so one inside a function's body stays. It
// returns how many it removed.
func withoutRoles(d *schema.Dialect, text string) (string, int) {
	names := func(statement string) bool {
		upper := strings.ToUpper(statement)

		return strings.HasPrefix(upper, "ALTER ") && strings.Contains(upper, " OWNER TO ") ||
			strings.HasPrefix(upper, "GRANT ") ||
			strings.HasPrefix(upper, "REVOKE ") ||
			strings.HasPrefix(upper, "ALTER DEFAULT PRIVILEGES ")
	}

	roles := map[string]bool{}

	for _, statement := range d.Runner.Split(d, text) {
		// Split keeps the comments before a statement with it.
		lines := strings.Split(statement, "\n")
		last := strings.TrimSpace(lines[len(lines)-1])

		if names(last) {
			roles[last] = true
		}
	}

	var (
		b       strings.Builder
		removed int
	)

	for line := range strings.Lines(text) {
		statement, whole := strings.CutSuffix(strings.TrimSpace(line), ";")
		if whole && roles[statement] {
			removed++

			continue
		}

		b.WriteString(line)
	}

	return b.String(), removed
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

	if last := c.lastFile(); last != nil && old.Latest != last.ID() {
		return fmt.Errorf(
			"%w: %s",
			ErrStaleSnapshot,
			staleSnapshotNote(old.Latest, last.ID()),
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

	last := c.lastFile()
	if last == nil {
		return fmt.Errorf("%w: nothing to squash", ErrBadMigration)
	}

	if err := t.check(ctx); err != nil {
		return err
	}

	var body strings.Builder

	if keep {
		// A directive only counts at the top, so one from inside moves up.
		if slices.ContainsFunc(c.versioned, func(m Migration) bool { return m.noTransaction }) {
			body.WriteString(schema.NoTransaction + "\n\n")
		}

		if slices.ContainsFunc(c.versioned, func(m Migration) bool { return m.deferForeignKeys }) {
			body.WriteString(schema.DeferForeignKeys + "\n\n")
		}

		for _, m := range c.versioned {
			if m.run == nil {
				fmt.Fprintf(&body, "-- From %s\n%s\n\n", m.ID(), strings.TrimSpace(m.SQL))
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
		last.Version,
		last.Version,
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
		last.Version,
	)

	if !keep {
		t.say(
			"Warning: a squash keeps what the models describe. Anything written by hand, such as extensions, types, triggers, or data, is gone from this file. Add it back, or squash with --keep to join the old files instead.",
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
