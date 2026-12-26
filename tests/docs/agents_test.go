package docs

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRootHasNoExternalDependencies(t *testing.T) {
	cmd := exec.CommandContext(
		t.Context(),
		"go",
		"list",
		"-deps",
		"-f",
		"{{if not .Standard}}{{.ImportPath}}{{end}}",
		".",
	)
	cmd.Dir = root

	out, err := cmd.Output()
	require.NoError(t, err)

	const module = "github.com/skudra-go/ant"

	for _, path := range strings.Fields(string(out)) {
		require.True(
			t,
			path == module || strings.HasPrefix(path, module+"/"),
			"external dependency in root: %s",
			path,
		)
	}
}

// AGENTS.md says what every file of the root and every package is for, and that is
// where an agent looks for the place of new code. A file it leaves out gets a
// second home sooner or later.
func TestAgentsNamesEveryFileAndPackage(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	require.NoError(t, err)

	named := map[string]bool{}

	for _, code := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(string(text), -1) {
		named[code[1]] = true
	}

	files, err := filepath.Glob(filepath.Join(root, "*.go"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	for _, file := range files {
		name := filepath.Base(file)
		if !strings.HasSuffix(name, "_test.go") {
			require.True(t, named[name], "add %s to the root package files of AGENTS.md", name)
		}
	}

	for _, dir := range packages(t) {
		// The dialects are one row, as they hold the same parts.
		if rest, ok := strings.CutPrefix(dir, "dialect/"); ok && !strings.Contains(rest, "/") {
			dir = "dialect/<name>"
		}

		require.True(t, named[dir], "add %s to the packages of AGENTS.md", dir)
	}
}

// packages returns the folders of the main module that hold Go code, other than
// the root and the tests.
func packages(t *testing.T) []string {
	t.Helper()

	var dirs []string

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}

		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return err
		}

		name := entry.Name()
		if rel == "tests" || name == "testdata" || strings.HasPrefix(name, ".") {
			return filepath.SkipDir
		}

		if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
			return filepath.SkipDir
		}

		code, err := filepath.Glob(filepath.Join(path, "*.go"))
		if err != nil {
			return err
		}

		if len(code) > 0 {
			dirs = append(dirs, filepath.ToSlash(rel))
		}

		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, dirs)

	return dirs
}
