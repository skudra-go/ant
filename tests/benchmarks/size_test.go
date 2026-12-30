package benchmarks

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Go's linker leaves out the methods a program never uses, which is most of what
// ant.Table and ant.Query have, for each model. It stops doing so, for every type
// in the program, once anything looks a method up by a name that is not a
// constant, or by its number. One such line in ant took a program with 21 models
// from 19 MB to 28 (decision 283).
func TestBinarySizeBudgets(t *testing.T) {
	symbols := linkedSymbols(t)

	linked := func(kind, method string) bool {
		for line := range strings.Lines(symbols) {
			if strings.Contains(line, "ant.(*"+kind+"[") &&
				strings.HasSuffix(strings.TrimSpace(line), "])."+method) {
				return true
			}
		}

		return false
	}

	require.True(t, linked("Query", "All"), "the program calls Query.All, so it is linked")

	for _, unused := range []string{"UpdateMany", "InsertMany", "Upsert", "InsertFrom", "Reload"} {
		require.False(
			t,
			linked("Table", unused),
			"the program doesn't call Table.%s, and it is linked: something in ant looks up "+
				"a method by a name that is not a constant. Find it with "+
				"go build -ldflags=-dumpdep ./tests/benchmarks/testdata/linked 2>&1 | grep ReflectMethod",
			unused,
		)
	}
}

// The compiler makes the code of a generic function again for each model it is used
// with. ant's API is generic, and the work behind it is not: it knows an entity by
// its address and its model (decision 344). So no function made for a model is
// large. One that is belongs on untyped, or takes a *untyped.
func TestCodeForEachModelIsSmall(t *testing.T) {
	const most = 2048

	checked := 0

	for line := range strings.Lines(linkedSymbols(t)) {
		if !strings.Contains(line, "[go.shape.struct { ID int64;") {
			continue
		}

		var (
			address, kind string
			size          int
		)

		_, err := fmt.Sscan(line, &address, &size, &kind)
		require.NoError(t, err, line)
		require.LessOrEqual(t, size, most, "too much code for each model: %s", line)

		checked++
	}

	require.Greater(t, checked, 20, "the program has functions made for its models")
}

// linkedSymbols builds testdata/linked and returns what is in it, a line each, as
// go tool nm -size prints it.
func linkedSymbols(t *testing.T) string {
	t.Helper()

	program := filepath.Join(t.TempDir(), "linked")

	if runtime.GOOS == "windows" {
		program += ".exe"
	}

	out, err := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-o",
		program,
		"./testdata/linked",
	).CombinedOutput()
	require.NoError(t, err, "%s", out)

	symbols, err := exec.CommandContext(t.Context(), "go", "tool", "nm", "-size", program).Output()
	require.NoError(t, err)

	return string(symbols)
}
