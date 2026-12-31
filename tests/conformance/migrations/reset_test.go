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

// reset checks every migration body before wiping the database, so a file that
// checkBody refuses leaves the existing tables and rows untouched (#859).
func TestResetReadsEveryFileFirst(t *testing.T) {
	cases := []struct {
		name string
		dir  string
		file string
		sql  string
		want string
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
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			testdb.ForOnly(t, []string{"sqlite"}, func(t *testing.T, target testdb.Target) {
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
				require.NoError(t, target.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM notes").Scan(&rows))
				require.Equal(t, 1, rows)
			})
		})
	}
}
