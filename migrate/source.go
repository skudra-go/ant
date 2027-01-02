package migrate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/skudra-go/ant/schema"
)

const snapshotFile = "schema.snapshot.json"

// Source is where migrations come from. The default reads two folders, and any
// other storage works by implementing this, such as a database or object store.
type Source interface {
	// List returns every migration, in any order. Kind, Version, Name, and SQL
	// must be set, and File identifies a repeatable one. For a versioned one,
	// File is optional, and a folder in it says where the migration runs, as FS
	// describes.
	List(ctx context.Context) ([]Migration, error)
	// Snapshot returns the stored schema snapshot, or nil if there is none.
	Snapshot(ctx context.Context) ([]byte, error)
}

// Store is a Source that can also be written, which generating commands need.
type Store interface {
	Source
	// Save stores a new migration.
	Save(ctx context.Context, m Migration) error
	// Remove deletes a migration, when squashing.
	Remove(ctx context.Context, m Migration) error
	// SaveSnapshot replaces the stored snapshot.
	SaveSnapshot(ctx context.Context, data []byte) error
}

// folders is the default Source: versions and code folders in a file system.
type folders struct {
	fsys                 fs.FS
	versions             string
	code                 string
	parse                func(string) (string, string, bool)
	dir                  string // the folder on disk fsys reads, or "" for another file system
	embeddedRoot         string // the path to fsys within Config.FS
	defaultDirFS         fs.FS  // Config.FS before selecting a dialect with no configured Dir
	configurableVersions bool
}

// FS returns a read-only Source over a file system, such as an embed.FS, that
// holds versions and code folders at its root.
//
// Versions may have folders inside it, and migrations run in the order the
// folders list them: the entries of a folder run by number, or by name where
// they have none, and a folder runs whole, the same way, at its place among
// them. So 0001_a.sql, 0002_users/0005_b.sql and 0003_c.sql run in that order.
// A version is still used once across all folders, since it is what the history
// records. A Go migration has no folder, and runs after every file with a lower
// version. Folders whose name starts with a dot or an underscore are left out,
// as go:embed leaves them out.
func FS(fsys fs.FS) Source {
	return folders{
		fsys:     fsys,
		versions: "versions",
		code:     "code",
		parse:    parseFile,
	}
}

// Dir returns a Store over a folder on disk with the same layout as FS.
func Dir(path string) Store {
	return disk{
		folders{
			fsys:     os.DirFS(path),
			versions: "versions",
			code:     "code",
			parse:    parseFile,
			dir:      path,
		},
		path,
	}
}

// noFolderError is a versions folder that is not there. Only the commands that
// write the first migration take it for an empty one, since for any other the
// likely cause is a program run from another folder, or built without its
// migrations, which would otherwise find nothing to apply and succeed (#176).
type noFolderError struct{ at, hint string }

func (e *noFolderError) Error() string {
	return "ant: no migrations folder at " + e.at + e.hint
}

// Unwrap makes errors.Is(err, fs.ErrNotExist) true.
func (e *noFolderError) Unwrap() error { return fs.ErrNotExist }

// noFolder says where the versions folder was looked for.
func (f folders) noFolder() error {
	if f.dir == "" {
		return f.noEmbeddedFolder()
	}

	cwd, err := os.Getwd()
	if err != nil {
		cwd = err.Error()
	}

	return &noFolderError{
		filepath.Join(f.dir, f.versions),
		fmt.Sprintf(
			" (working directory %s); run it from the project's folder, or set Config.Dir",
			cwd,
		),
	}
}

func (f folders) noEmbeddedFolder() error {
	versions := path.Join(f.embeddedRoot, f.versions)
	missing := &noFolderError{at: versions + " in the file system"}

	if f.defaultDirFS != nil {
		parent := path.Join("migrations", f.embeddedRoot)
		nested := path.Join(parent, f.versions)

		if info, err := fs.Stat(f.defaultDirFS, nested); err == nil && info.IsDir() {
			missing.hint = `; with //go:embed migrations, set Config.Dir to "migrations"`

			return missing
		}

		if name := firstVersionedSQL(f.defaultDirFS, parent); name != "" {
			missing.hint = fmt.Sprintf(
				`; found %s. Move versioned SQL files to %s, embed that folder, and set Config.Dir to "migrations"`,
				path.Join(parent, name),
				nested,
			)

			return missing
		}
	}

	if name := firstVersionedSQL(f.fsys, "."); name != "" {
		missing.hint = fmt.Sprintf(
			"; found %s. Move versioned SQL files to %s and embed that folder",
			path.Join(f.embeddedRoot, name),
			versions,
		)

		if f.configurableVersions {
			missing.hint += `, or set Config.VersionsDir to "."`
		}
	}

	return missing
}

func firstVersionedSQL(fsys fs.FS, dir string) string {
	entries, _ := fs.ReadDir(fsys, dir)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") ||
			strings.HasSuffix(name, ".down.sql") {
			continue
		}

		return name
	}

	return ""
}

// creating is a Source whose missing versions folder is an empty one, for the
// commands that write the first migration into it.
type creating struct{ Source }

func (c creating) List(ctx context.Context) ([]Migration, error) {
	list, err := c.Source.List(ctx)

	if _, ok := errors.AsType[*noFolderError](err); ok {
		return nil, nil
	}

	return list, err
}

// List returns the migrations in both folders. A SQL file that cannot be read as
// a migration is an error, since skipping it would silently skip a schema change.
// Down files of other tools are ignored, so an existing folder can stay as it is.
// A versions folder that is not there is an error; a code folder is optional.
func (f folders) List(context.Context) ([]Migration, error) {
	var out []Migration

	err := fs.WalkDir(f.fsys, f.versions, func(name string, entry fs.DirEntry, err error) error {
		switch {
		case name == f.versions && errors.Is(err, fs.ErrNotExist):
			return f.noFolder()
		case err != nil:
			return err
		case name == f.versions && !entry.IsDir():
			return fmt.Errorf("%w: %s is a file, not a folder", ErrBadMigration, name)
		case name != f.versions && entry.IsDir() && f.leavesOut(name):
			return fs.SkipDir
		case entry.IsDir() || !strings.HasSuffix(name, ".sql") || strings.HasSuffix(name, ".down.sql"):
			return nil
		}

		version, label, ok := f.parse(entry.Name())
		if !ok {
			return fmt.Errorf(
				"%w: cannot read a version from %s: name it like 0001_create_users.up.sql",
				ErrBadMigration,
				name,
			)
		}

		text, err := fs.ReadFile(f.fsys, name)
		if err != nil {
			return err
		}

		out = append(out, Migration{
			Kind:    Versioned,
			Version: version,
			Name:    label,
			File:    strings.TrimPrefix(name, f.versions+"/"),
			SQL:     string(text),
		})

		return nil
	})
	if err != nil {
		return nil, err
	}

	err = fs.WalkDir(f.fsys, f.code, func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() || !strings.HasSuffix(name, ".sql"):
			return nil
		}

		text, err := fs.ReadFile(f.fsys, name)
		if err != nil {
			return err
		}

		relative := strings.TrimPrefix(strings.TrimPrefix(name, f.code), "/")
		out = append(out, Migration{
			Kind: Repeatable,
			Name: strings.TrimSuffix(relative, ".sql"),
			File: relative,
			SQL:  string(text),
		})

		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	return out, nil
}

// leavesOut reports whether a folder inside the versions folder holds no
// versioned migrations: one that go:embed would leave out, so that a binary
// runs what the disk does, or the code folder, where Config.VersionsDir is the
// folder both are in.
func (f folders) leavesOut(folder string) bool {
	return strings.HasPrefix(path.Base(folder), ".") ||
		strings.HasPrefix(path.Base(folder), "_") ||
		folder == path.Clean(f.code)
}

// Snapshot reads the snapshot file.
func (f folders) Snapshot(context.Context) ([]byte, error) {
	data, err := fs.ReadFile(f.fsys, path.Join(f.versions, snapshotFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	return data, err
}

// disk adds writing to folders.
type disk struct {
	folders
	root string
}

func (d disk) file(parts ...string) string {
	return filepath.Join(append([]string{d.root}, parts...)...)
}

func (d disk) write(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	// Written to the side and moved into place, so a crash leaves no half file.
	temp := name + ".tmp"
	if err := os.WriteFile(temp, data, 0o644); err != nil {
		return err
	}

	return os.Rename(temp, name)
}

// Save writes a new migration, refusing to overwrite one.
func (d disk) Save(_ context.Context, m Migration) error {
	name := d.file(d.versions, m.File)
	if _, err := os.Stat(name); err == nil {
		return fmt.Errorf("%w: %s already exists", ErrDuplicateVersion, name)
	}

	return d.write(name, []byte(m.SQL))
}

// Remove deletes a migration file.
func (d disk) Remove(_ context.Context, m Migration) error {
	return os.Remove(d.file(d.versions, m.File))
}

// SaveSnapshot writes the snapshot file.
func (d disk) SaveSnapshot(_ context.Context, data []byte) error {
	return d.write(d.file(d.versions, snapshotFile), data)
}

// source returns the configured Source.
func (c Config) source() (Source, error) {
	switch {
	case c.Source != nil:
		return c.Source, nil
	case c.FS != nil:
		fsys := c.FS
		dir := c.Dir

		if c.PerDialect {
			dir = path.Dir(dir)
		}

		var defaultDirFS fs.FS

		if dir == "" || dir == "." {
			defaultDirFS = c.FS
		}

		if c.Dir != "" && c.Dir != "." {
			sub, err := fs.Sub(fsys, c.Dir)
			if err != nil {
				return nil, err
			}

			fsys = sub
		}

		return folders{
			fsys:                 fsys,
			versions:             c.VersionsDir,
			code:                 c.CodeDir,
			parse:                c.Parse,
			embeddedRoot:         c.Dir,
			defaultDirFS:         defaultDirFS,
			configurableVersions: true,
		}, nil
	case c.Embedded != nil:
		if _, err := os.Stat(c.Dir); errors.Is(err, fs.ErrNotExist) {
			return folders{
				fsys:                 c.Embedded,
				versions:             c.VersionsDir,
				code:                 c.CodeDir,
				parse:                c.Parse,
				configurableVersions: true,
			}, nil
		}
	}

	return disk{
		folders{
			fsys:     os.DirFS(c.Dir),
			versions: c.VersionsDir,
			code:     c.CodeDir,
			parse:    c.Parse,
			dir:      c.Dir,
		},
		c.Dir,
	}, nil
}

// store returns the configured Source, for commands that write.
func (c Config) store() (Store, error) {
	source, err := c.source()
	if err != nil {
		return nil, err
	}

	store, ok := source.(Store)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrReadOnly, c.describe(source))
	}

	return store, nil
}

// describe says which migrations source reads: a folder is found from the
// working directory, so a command run from another folder reads, or writes,
// other migrations, and with Embedded set, a folder that is not there means the
// embedded copy (#177). It follows the order source picks them in, so a Source
// from FS set as Config.Source is named as Config.Source.
func (c Config) describe(source Source) string {
	if s, ok := source.(disk); ok {
		if abs, err := filepath.Abs(s.root); err == nil {
			return abs
		}

		return s.root
	}

	switch {
	case c.Source != nil:
		return "Config.Source"
	case c.FS != nil:
		return "the files in Config.FS"
	}

	at, err := filepath.Abs(c.Dir)
	if err != nil {
		at = c.Dir
	}

	return "the embedded files, since there is no folder " + at
}

// catalog is every known migration, in the order they run.
type catalog struct {
	versioned  []Migration
	repeatable []Migration
}

// load reads a source and merges in the Go migrations registered for dbType,
// checking that the whole makes sense.
func load(ctx context.Context, source Source, registered []Migration) (*catalog, error) {
	list, err := source.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("ant: read migrations: %w", err)
	}

	out := new(catalog)
	files := map[string]bool{}

	for _, m := range slices.Concat(list, registered) {
		if err := m.readDirectives(); err != nil {
			return nil, err
		}

		switch m.Kind {
		case Repeatable:
			if m.File == "" || files[m.File] {
				return nil, fmt.Errorf(
					"%w: a repeatable migration needs a File of its own, and got %q",
					ErrBadMigration,
					m.File,
				)
			}

			files[m.File] = true
			out.repeatable = append(out.repeatable, m)
		case Versioned, "":
			if m.Version == "" {
				return nil, fmt.Errorf("%w: migration %q has no version", ErrBadMigration, m.Name)
			}

			m.Kind = Versioned
			out.versioned = append(out.versioned, m)
		default:
			return nil, fmt.Errorf("%w: %s has unknown kind %q", ErrBadMigration, m.ID(), m.Kind)
		}
	}

	if err := unique(out.versioned); err != nil {
		return nil, err
	}

	out.versioned = inOrder(out.versioned)

	slices.SortStableFunc(
		out.repeatable,
		func(a, b Migration) int { return strings.Compare(a.File, b.File) },
	)

	return out, nil
}

// unique refuses two versioned migrations with one version, whatever folders
// they are in: the history knows a migration by its version alone.
func unique(list []Migration) error {
	sorted := slices.Clone(list)
	slices.SortStableFunc(sorted, byVersion)

	for i := 1; i < len(sorted); i++ {
		a, b := sorted[i-1], sorted[i]
		if byVersion(a, b) == 0 {
			return fmt.Errorf(
				"%w: %s and %s. Renumber the one not yet applied anywhere",
				ErrDuplicateVersion,
				a.at(),
				b.at(),
			)
		}
	}

	return nil
}

func byVersion(a, b Migration) int { return compareVersions(a.Version, b.Version) }

// inOrder returns versioned migrations in the order they run: the files as their
// folders list them, and each one that has no file, such as a Go migration, after
// every one with a lower version. With no folders that is the order of the
// versions.
func inOrder(list []Migration) []Migration {
	var out, loose []Migration

	for _, m := range list {
		if m.File == "" {
			loose = append(loose, m)
		} else {
			out = append(out, m)
		}
	}

	slices.SortStableFunc(out, byFile)
	slices.SortStableFunc(loose, byVersion)

	for _, m := range loose {
		out = insertByVersion(out, m, func(m Migration) string { return m.Version })
	}

	return out
}

// insertByVersion puts item after everything in list with a version up to its
// own.
func insertByVersion[T any](list []T, item T, version func(T) string) []T {
	at := 0

	for i := range list {
		if compareVersions(version(list[i]), version(item)) <= 0 {
			at = i + 1
		}
	}

	return slices.Insert(list, at, item)
}

// byFile orders migrations as a walk of their folders does, comparing the first
// entries in which their paths differ. A file is compared by its version, and a
// folder by the number its name starts with, so that 9 comes before 10 for both,
// or else by its name.
func byFile(a, b Migration) int {
	x, y := strings.Split(a.File, "/"), strings.Split(b.File, "/")
	i := 0

	for i < len(x)-1 && i < len(y)-1 && x[i] == y[i] {
		i++
	}

	key := func(m Migration, parts []string) string {
		if i == len(parts)-1 {
			return m.Version
		}

		name := parts[i]
		if number := name[:len(name)-len(strings.TrimLeft(name, "0123456789"))]; number != "" {
			return number
		}

		return name
	}

	return cmp.Or(compareVersions(key(a, x), key(b, y)), strings.Compare(x[i], y[i]))
}

// newest returns the versioned SQL migration with the highest version, which is
// the last one written, or nil. In folders it need not be the last to run.
func (c *catalog) newest() *Migration {
	var out *Migration

	for i := range c.versioned {
		if m := &c.versioned[i]; m.run == nil && (out == nil || byVersion(*m, *out) > 0) {
			out = m
		}
	}

	return out
}

// folder returns the folder a new migration goes in to run after every other
// one: that of the last file to run.
func (c *catalog) folder() string {
	for _, m := range slices.Backward(c.versioned) {
		if m.run == nil {
			return path.Dir(m.File)
		}
	}

	return "."
}

// index returns where in the order the migration with a version is, or -1.
func (c *catalog) index(version string) int {
	return slices.IndexFunc(
		c.versioned,
		func(m Migration) bool { return compareVersions(m.Version, version) == 0 },
	)
}

// through returns the versioned migrations up to the one with version, in the
// order they run, or all of them if version is empty.
func (c *catalog) through(version string) []Migration {
	if version == "" {
		return c.versioned
	}

	return c.versioned[:c.index(version)+1]
}

// supersededBy returns the baseline that replaces version, or nil.
func (c *catalog) supersededBy(version string) *Migration {
	for i := range c.versioned {
		m := &c.versioned[i]
		if m.replaces != "" && compareVersions(version, m.replaces) <= 0 &&
			compareVersions(version, m.Version) < 0 {
			return m
		}
	}

	return nil
}

func readSnapshot(ctx context.Context, source Source) (*schema.Schema, error) {
	data, err := source.Snapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("ant: read snapshot: %w", err)
	}

	if data == nil {
		return nil, nil
	}

	return schema.Decode(data)
}
