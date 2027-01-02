package migrations

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/schema"
)

type resetDB struct{ ant.Context }

// reset checks every migration that up will run before wiping the database, so
// a file that apply refuses leaves the existing tables and rows untouched (#859).
func TestResetReadsEveryFileFirst(t *testing.T) {
	cases := []struct {
		name      string
		dir       string
		file      string
		sql       string
		want      string
		nonSQLite bool
	}{
		{
			name: "versioned BEGIN",
			dir:  "versions",
			file: "0002_tags.up.sql",
			sql:  "BEGIN;\nCREATE TABLE tags (id int);\nCOMMIT;",
			want: "0002_tags has a BEGIN of its own",
		},
		{
			name: "late no-transaction directive",
			dir:  "versions",
			file: "0002_tags.up.sql",
			sql:  "CREATE TABLE tags (id int);\n-- ant:no-transaction\n",
			want: "-- ant:no-transaction at line 2 comes after the first statement",
		},
		{
			name: "repeatable BEGIN",
			dir:  "code",
			file: "views.sql",
			sql:  "BEGIN;\nCREATE VIEW v AS SELECT 1;\nCOMMIT;",
			want: "views.sql has a BEGIN of its own",
		},
		{
			name: "no statements",
			dir:  "versions",
			file: "0002_todo.up.sql",
			sql:  "-- todo\n",
			want: "0002_todo has no statements",
		},
		{
			name:      "defer-foreign-keys unsupported",
			dir:       "versions",
			file:      "0002_defer.up.sql",
			sql:       "-- ant:defer-foreign-keys\nCREATE TABLE tags (id int);\n",
			want:      "cannot defer foreign key checks",
			nonSQLite: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
				if tc.nonSQLite && target.Dialect.Name() == "sqlite" {
					t.Skip("sqlite supports -- ant:defer-foreign-keys")
				}

				dir := t.TempDir()
				require.NoError(t, os.Mkdir(filepath.Join(dir, "versions"), 0o755))

				write := func(sub, name, sql string) {
					fullDir := filepath.Join(dir, sub)
					require.NoError(t, os.MkdirAll(fullDir, 0o755))

					require.NoError(
						t,
						os.WriteFile(filepath.Join(fullDir, name), []byte(sql), 0o600),
					)
				}

				run := func(args ...string) error {
					return migrate.Run[resetDB](t.Context(), target.Dialect, args, migrate.Config{
						Dir: dir,
						DSN: target.DSN,
						Out: io.Discard,
					})
				}

				write("versions", "0001_notes.up.sql", "CREATE TABLE notes (id int);")
				require.NoError(t, run("up"))

				_, err := target.DB.ExecContext(t.Context(), "INSERT INTO notes VALUES (1)")
				require.NoError(t, err)

				write(tc.dir, tc.file, tc.sql)

				d, err := schema.Of(target.Dialect)
				require.NoError(t, err)
				name, err := d.Runner.Database(t.Context(), d, target.DB)
				require.NoError(t, err)

				require.ErrorContains(t, run("reset", "--confirm", name), tc.want)

				var rows int
				require.NoError(
					t,
					target.DB.QueryRowContext(
						t.Context(),
						"SELECT count(*) FROM notes",
					).Scan(&rows),
				)

				require.Equal(t, 1, rows)
			})
		})
	}
}

// reset ignores files that up never runs (Config.Skip and migrations replaced
// by a -- ant:replaces baseline), even if those files would fail apply's checks.
func TestResetSkipsUnrunMigrations(t *testing.T) {
	cases := []struct {
		name  string
		setup func(write func(sub, name, sql string)) migrate.Config
	}{
		{
			name: "skipped version",
			setup: func(write func(sub, name, sql string)) migrate.Config {
				write(
					"versions",
					"0002_bad.up.sql",
					"BEGIN;\nCREATE TABLE bad (id int);\nCOMMIT;",
				)

				return migrate.Config{Skip: []string{"0002"}}
			},
		},
		{
			name: "superseded by replaces baseline",
			setup: func(write func(sub, name, sql string)) migrate.Config {
				write(
					"versions",
					"0002_old.up.sql",
					"BEGIN;\nCREATE TABLE old_t (id int);\nCOMMIT;",
				)

				write(
					"versions",
					"0003_base.up.sql",
					"-- ant:replaces 0002\nCREATE TABLE base (id int);\n",
				)

				return migrate.Config{}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
				dir := t.TempDir()
				require.NoError(t, os.Mkdir(filepath.Join(dir, "versions"), 0o755))

				write := func(sub, name, sql string) {
					fullDir := filepath.Join(dir, sub)
					require.NoError(t, os.MkdirAll(fullDir, 0o755))

					require.NoError(
						t,
						os.WriteFile(filepath.Join(fullDir, name), []byte(sql), 0o600),
					)
				}

				write("versions", "0001_notes.up.sql", "CREATE TABLE notes (id int);")
				cfg := tc.setup(write)
				cfg.Dir = dir
				cfg.DSN = target.DSN
				cfg.Out = io.Discard

				run := func(args ...string) error {
					return migrate.Run[resetDB](t.Context(), target.Dialect, args, cfg)
				}

				require.NoError(t, run("up"))

				d, err := schema.Of(target.Dialect)
				require.NoError(t, err)
				name, err := d.Runner.Database(t.Context(), d, target.DB)
				require.NoError(t, err)

				require.NoError(t, run("reset", "--confirm", name))
			})
		})
	}
}
