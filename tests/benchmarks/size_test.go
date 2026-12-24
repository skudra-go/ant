package benchmarks

import (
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

	symbols, err := exec.CommandContext(t.Context(), "go", "tool", "nm", program).Output()
	require.NoError(t, err)

	linked := func(kind, method string) bool {
		for line := range strings.Lines(string(symbols)) {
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
