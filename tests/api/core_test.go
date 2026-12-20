package api

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// coreFile lists the core API, one declaration per line, in the form docs/api.txt
// uses. Decision 230 freezes it: lines may be added to the API, never removed or
// changed, until the next major version.
//
// The -update flag of this package rewrites docs/api.txt only. Nothing here
// reads it, so no command can rewrite coreFile by accident.
var coreFile = filepath.Join("testdata", "core.txt")

// TestCoreAPIUnchanged fails when a line of the core API is gone from the source
// or from docs/api.txt. A renamed function, a changed parameter or result, or a
// removed type all change the line, so the old line goes missing. A new
// declaration adds a line that is not in core.txt and never fails.
func TestCoreAPIUnchanged(t *testing.T) {
	root := filepath.Join("..", "..")
	core := readCore(t)

	require.NotEmpty(t, core, "tests/api/testdata/core.txt has no declarations")

	current := declarations(t, root, ".")

	recorded, err := os.ReadFile(filepath.Join(root, "docs", "api.txt"))
	require.NoError(t, err)

	inDocs := strings.Split(string(recorded), "\n")

	var missing []string

	for _, line := range core {
		if !slices.Contains(current, line) {
			missing = append(missing, line+"    (not in the source)")

			continue
		}

		if !slices.Contains(inDocs, line) {
			missing = append(missing, line+"    (not in docs/api.txt)")
		}
	}

	require.Empty(
		t,
		missing,
		"these lines of the core API (tests/api/testdata/core.txt) are gone or changed.\n"+
			"Decision 230: the core API changes only by addition until v2.\n"+
			"Restore them, or keep the old name working with a // Deprecated: comment pointing to its successor.\n\n%s",
		strings.Join(missing, "\n"),
	)
}

// name matches an identifier of the root package, and passes over one of another
// package, such as dialect.Dialect, and over the name a method is declared by.
var name = regexp.MustCompile(`(^|[^.\w])([A-Z]\w*)`)

// TestCoreAPIIsComplete fails when a core line uses a type of the root package
// that core.txt does not hold: a program can't call a frozen method with a type
// that may still be renamed (#561). It checks a struct's fields too, so a frozen
// Page is one whose Items and Total stay.
func TestCoreAPIIsComplete(t *testing.T) {
	core := readCore(t)
	types, fieldsOf := map[string]bool{}, map[string][]string{}

	for _, line := range declarations(t, filepath.Join("..", ".."), ".") {
		if typ, ok := strings.CutPrefix(line, "ant: type "); ok {
			types[typ] = true
		}

		if field, ok := strings.CutPrefix(line, "ant: field "); ok {
			owner, _, _ := strings.Cut(field, ".")
			fieldsOf[owner] = append(fieldsOf[owner], line)
		}
	}

	require.NotEmpty(t, types)

	var missing []string

	need := func(want, by string) {
		if entry := want + "    (needed by " + by + ")"; !slices.Contains(core, want) {
			missing = append(missing, entry)
		}
	}

	for _, line := range core {
		signature := strings.TrimPrefix(line, "ant: ")

		for _, found := range name.FindAllStringSubmatch(signature, -1) {
			if types[found[2]] {
				need("ant: type "+found[2], line)
			}
		}

		if typ, ok := strings.CutPrefix(line, "ant: type "); ok {
			for _, field := range fieldsOf[typ] {
				need(field, line)
			}
		}
	}

	require.Empty(
		t,
		missing,
		"tests/api/testdata/core.txt freezes lines that use these, and not these themselves:\n\n%s",
		strings.Join(missing, "\n"),
	)
}

// TestCoreListIsSorted keeps core.txt clean: sorted like docs/api.txt, with no
// duplicate and every line in the form of a declaration of the root package.
func TestCoreListIsSorted(t *testing.T) {
	core := readCore(t)

	require.True(t, slices.IsSorted(core), "tests/api/testdata/core.txt is not sorted")

	seen := map[string]bool{}

	for _, line := range core {
		require.Falsef(t, seen[line], "duplicate line in core.txt: %s", line)

		require.Truef(
			t,
			strings.HasPrefix(line, "ant: "),
			"core.txt line is not of the root package: %s",
			line,
		)

		seen[line] = true
	}
}

// readCore returns the declarations of core.txt, without blank and # lines.
func readCore(t *testing.T) []string {
	t.Helper()

	data, err := os.ReadFile(coreFile)
	require.NoError(t, err)

	var out []string

	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		out = append(out, line)
	}

	return out
}
