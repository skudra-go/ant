// Package upgrade tests that a project made with the last release goes on with
// this ant: nothing in its models changed, so nothing in its database should.
//
// testdata holds what that release wrote for models, for each database, and
// VERSION which release it was. After a release, write it again:
//
//	go run ./tests/upgrade/write vX.Y.Z
package upgrade

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/tests/upgrade/models"
)

// The migrations the last release wrote run, and leave a database that this ant
// finds nothing to change in: check compares its models with that release's
// snapshot, and drift with the database.
//
// If a difference is meant, the release notes give it and what to do. Write
// testdata again only for a new release, never to make this pass.
func TestUpgrade(t *testing.T) {
	version, err := os.ReadFile(filepath.Join("testdata", "VERSION"))
	require.NoError(t, err)

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		dir := t.TempDir()
		require.NoError(t, os.CopyFS(dir, os.DirFS("testdata")))

		run := func(command string) string {
			var out bytes.Buffer

			err := migrate.Run[models.ShopDB](
				t.Context(),
				target.Dialect,
				[]string{command},
				migrate.Config{
					Dir:        dir,
					PerDialect: true,
					DSN:        target.DSN,
					Out:        &out,
					Ignore:     []string{"posts", "users"}, // made by testdb.ResetSchema
				},
			)
			require.NoError(
				t,
				err,
				"%s, after migrations of %s:\n%s",
				command,
				strings.TrimSpace(string(version)),
				&out,
			)

			return out.String()
		}

		run("check")
		run("up")
		require.Contains(t, run("drift"), "No drift")
	})
}
