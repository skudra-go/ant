package migrations

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/migrate"
)

// FoldersDB has a Go migration among files in folders.
type FoldersDB struct {
	ant.Context
}

// EmptyDB has no models, for migrations written by hand.
type EmptyDB struct {
	ant.Context
}

func init() {
	migrate.Register[FoldersDB]("0004_in_go", func(ctx context.Context, tx *FoldersDB) error {
		return nil
	})
}

var statusLine = regexp.MustCompile(`(?m)^(\d+_\w+) +(\w+)`)

// order returns the versioned migrations as status lists them, which is the
// order they run in.
func order(out string) []string {
	var ids []string

	for _, m := range statusLine.FindAllStringSubmatch(out, -1) {
		ids = append(ids, m[1])
	}

	return ids
}

// Versions may have folders inside it. A folder runs whole, at its place among
// the entries next to it, and the entries inside it run the same way.
func TestFoldersRunInPlace(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/0001_users.up.sql", "CREATE TABLE users (id int);")
		p.write("versions/0002_shop/0010_items.up.sql", "INSERT INTO orders (id) VALUES (1);")
		p.write("versions/0002_shop/0009_orders.up.sql", "CREATE TABLE orders (id int);")
		p.write("versions/0002_shop/later/0007_more.up.sql", "INSERT INTO orders (id) VALUES (2);")
		p.write("versions/0003_last.up.sql", "INSERT INTO orders (id) VALUES (3);")

		must[V1DB](p, "up")

		require.Equal(
			t,
			[]string{"0001_users", "0009_orders", "0010_items", "0007_more", "0003_last"},
			order(must[V1DB](p, "status")),
		)

		require.Contains(t, must[V1DB](p, "up"), "Nothing to apply")
	})
}

// Folders are ordered by the number they start with, as files are, and by name
// where they have none. With no folders, the order is that of the versions.
func TestFolderOrder(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		for name, test := range map[string]struct {
			files []string
			want  []string
		}{
			"no folders, whatever the padding": {
				[]string{"10_c.sql", "2_a.sql", "V9__b.sql"},
				[]string{"2_a", "9_b", "10_c"},
			},
			"numbered folders": {
				[]string{"10/1_c.sql", "9/3_b.sql", "2/20_a.sql"},
				[]string{"20_a", "3_b", "1_c"},
			},
			"by month": {
				[]string{"2026-12/3_b.sql", "2027-01/1_c.sql", "2026-02/9_a.sql"},
				[]string{"9_a", "3_b", "1_c"},
			},
			"named folders come after files": {
				[]string{"users/1_b.sql", "orders/2_a.sql", "3_first.sql"},
				[]string{"3_first", "2_a", "1_b"},
			},
			"a folder and a file with one number": {
				[]string{"2_x.sql", "2_x/1_y.sql"},
				[]string{"1_y", "2_x"},
			},
		} {
			files := fstest.MapFS{}
			for _, file := range test.files {
				files["versions/"+file] = &fstest.MapFile{Data: []byte("SELECT 1;")}
			}

			p.config = migrate.Config{FS: files, DSN: p.target.DSN}
			require.Equal(t, test.want, order(must[V1DB](p, "status")), name)
		}
	})
}

// A Go migration has no folder, so it runs once every file with a lower version
// has.
func TestGoMigrationAmongFolders(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/a/0001_one.up.sql", "SELECT 1;")
		p.write("versions/a/0005_five.up.sql", "SELECT 1;")
		p.write("versions/b/0003_three.up.sql", "SELECT 1;")
		p.write("versions/b/0006_six.up.sql", "SELECT 1;")

		require.Equal(
			t,
			[]string{"0001_one", "0005_five", "0003_three", "0004_in_go", "0006_six"},
			order(must[FoldersDB](p, "status")),
		)
	})
}

// --to, baseline and script --from count along the order migrations run in, not
// by their versions.
func TestThroughAVersionInFolders(t *testing.T) {
	files := func(p *project) {
		p.write("versions/a/0002_two.up.sql", "CREATE TABLE two (id int);")
		p.write("versions/a/0003_three.up.sql", "CREATE TABLE three (id int);")
		p.write("versions/b/0001_one.up.sql", "CREATE TABLE one (id int);")
	}

	each(t, func(t *testing.T, p *project) {
		files(p)
		must[V1DB](p, "up", "--to", "0003")
		require.NotEmpty(t, p.columns("three"))
		require.Empty(t, p.columns("one"))

		script := must[V1DB](p, "script", "--plain", "--from", "0003")
		require.NotContains(t, script, "CREATE TABLE two")
		require.Contains(t, script, "CREATE TABLE three")
		require.Contains(t, script, "CREATE TABLE one")

		preview := must[V1DB](p, "up", "--dry-run")
		require.NotContains(t, preview, "CREATE TABLE three")
		require.Contains(t, preview, "CREATE TABLE one")

		must[V1DB](p, "up")
		require.NotEmpty(t, p.columns("one"))
	})

	each(t, func(t *testing.T, p *project) {
		files(p)
		must[V1DB](p, "baseline", "0003")
		must[V1DB](p, "up")
		require.Empty(t, p.columns("two"))
		require.Empty(t, p.columns("three"))
		require.NotEmpty(t, p.columns("one"))
	})
}

// A migration put into a folder that already ran is out of order, though its
// version is the highest: a new database would run it earlier than this one.
func TestOutOfOrderInFolders(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/orders/0001_orders.up.sql", "CREATE TABLE orders (id int);")
		p.write("versions/users/0002_users.up.sql", "CREATE TABLE users (id int);")
		must[V1DB](p, "up")

		p.write("versions/orders/0003_more.up.sql", "INSERT INTO orders (id) VALUES (1);")
		_, err := run[V1DB](p, "up")
		require.ErrorIs(t, err, migrate.ErrOutOfOrder)
		require.ErrorContains(t, err, "0003_more")

		p.config.OutOfOrder = true
		must[V1DB](p, "up")
		require.Contains(t, must[V1DB](p, "up"), "Nothing to apply")
	})
}

// diff writes next to the last migration, so what it writes runs last. The file
// can be moved to another folder, and Config.Name can name one.
func TestDiffInFolders(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		must[V1DB](p, "diff", "start")
		p.write("versions/2026/0001_start.up.sql", p.read("versions/0001_start.up.sql"))
		require.NoError(t, os.Remove(filepath.Join(p.dir, "versions/0001_start.up.sql")))
		must[V1DB](p, "check")
		must[V1DB](p, "up")

		out := must[V2DB](p, "diff", "bio")
		require.Contains(t, out, "versions/2026/0002_bio.up.sql")
		require.True(t, p.exists("versions/2026/0002_bio.up.sql"))
		must[V2DB](p, "check")
		must[V2DB](p, "up")
		require.Contains(t, p.columns("accounts"), "bio")

		p.config.Name = func(n migrate.Next) string { return "2027/" + migrate.DefaultName(n) }

		must[V3DB](p, "diff", "more", "--rename", "accounts.name=display_name")
		require.True(t, p.exists("versions/2027/0003_more.up.sql"))
		must[V3DB](p, "check")
		must[V3DB](p, "up")
		require.Contains(t, must[V3DB](p, "drift"), "No drift")

		p.config.Name = nil

		t.Run("squash replaces the files of every folder", func(t *testing.T) {
			must[V3DB](p, "squash")
			require.False(t, p.exists("versions/2026/0001_start.up.sql"))
			require.False(t, p.exists("versions/2026/0002_bio.up.sql"))

			require.Contains(
				t,
				p.read("versions/2027/0004_baseline.up.sql"),
				"-- ant:replaces 0003\n",
			)

			require.Contains(t, must[V3DB](p, "up"), "already has")
			must[V3DB](p, "check")
		})
	})
}

// Folders can run another migration last than the one with the highest version.
// A database that stopped before it has the highest version, and is still behind
// the squash.
func TestDatabaseBehindASquashOfFolders(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/a/0002_two.up.sql", "CREATE TABLE two (id int);")
		p.write("versions/b/0001_one.up.sql", "CREATE TABLE one (id int);")
		must[EmptyDB](p, "up", "--to", "0002")
		must[EmptyDB](p, "squash", "all", "--keep")

		require.Contains(
			t,
			p.read("versions/b/0003_all.up.sql"),
			"-- ant:replaces 0002 last 0001\n",
		)

		_, err := run[EmptyDB](p, "up")
		require.ErrorIs(t, err, migrate.ErrBehindSquash)
		require.ErrorContains(t, err, "0001")
	})

	each(t, func(t *testing.T, p *project) {
		p.write("versions/a/0002_two.up.sql", "CREATE TABLE two (id int);")
		p.write("versions/b/0001_one.up.sql", "CREATE TABLE one (id int);")
		must[EmptyDB](p, "up")
		must[EmptyDB](p, "squash", "all", "--keep")
		require.Contains(t, must[EmptyDB](p, "up"), "already has")
		require.Contains(t, must[EmptyDB](p, "up"), "Nothing to apply")
	})
}

// The history knows a migration by its version, so two folders cannot both have
// one. The error says which folders they are in.
func TestDuplicateVersionsInFolders(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/orders/0001_init.up.sql", "SELECT 1;")
		p.write("versions/users/0001_init.up.sql", "SELECT 2;")

		for _, command := range []string{"up", "status", "check"} {
			_, err := run[V1DB](p, command)
			require.ErrorIs(t, err, migrate.ErrDuplicateVersion, command)
			require.ErrorContains(t, err, "orders/0001_init.up.sql and users/0001_init.up.sql")
		}
	})
}

// With only migrations written by hand there is no snapshot, and squash still
// works.
func TestSquashWithNoSnapshot(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("versions/0001_one.up.sql", "CREATE TABLE one (id int);")
		must[EmptyDB](p, "squash", "all", "--keep")
		must[EmptyDB](p, "check")
		require.Equal(t, []string{"0002_all"}, order(must[EmptyDB](p, "status")))
	})
}

// Folders that start with a dot or an underscore are left out, as go:embed
// leaves them out: a binary would otherwise run less than the command that was
// tested. The code folder is never read as versions, even inside them.
func TestFoldersLeftOut(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.write("0001_one.up.sql", "CREATE TABLE one (id int);")
		p.write("_old/notes.sql", "not a migration")
		p.write(".cache/0001_copy.sql", "not a migration")
		p.write("code/view.sql", p.view("v", "SELECT 1 AS n"))
		p.config.VersionsDir = "."

		must[V1DB](p, "up")
		require.Equal(t, []string{"0001_one"}, order(must[V1DB](p, "status")))
		require.NotEmpty(t, p.columns("v"))
	})
}
