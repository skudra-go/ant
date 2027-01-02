package benchmarks

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Go's linker leaves out the exported methods a program never uses. It stops doing so,
// for every type in the program, once anything looks a method up by a name that is not a
// constant, or by its number. One such line in ant took a program with 21 models from
// 19 MB to 28 (decision 283). The methods of ant.Table can't show that, as they have type
// parameters and exist only where they are called (decision 355), so the test looks for
// those of ant.Context.
func TestUnusedMethodsAreNotLinked(t *testing.T) {
	symbols := linkedSymbols(t)

	linked := func(method string) bool {
		for line := range strings.Lines(symbols) {
			if strings.HasSuffix(strings.TrimSpace(line), "ant.(*Context)."+method) {
				return true
			}
		}

		return false
	}

	require.True(t, linked("SaveChanges"), "the program calls Context.SaveChanges, so it is linked")

	for _, unused := range []string{"HasChanges", "ClearTracked", "DebugTracked", "EnsureDeleted"} {
		require.False(
			t,
			linked(unused),
			"the program doesn't call Context.%s, and it is linked: something in ant looks up "+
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

// A package that names the context compiles every method of Table and ModelBuilder that
// has no type parameter of its own, for each model in it, whether it calls them or not,
// and so does the next package that names it. One whose signature or body has a Query[T]
// brings every method of Query with it, and a field of a generic type such as
// atomic.Pointer[T] brings that type's methods, even from deep inside ant. The linker
// drops the copies, so the program's size hides them, and only the time a build takes
// shows them (decisions 354, 355 and 366). Functions are counted, as seconds and bytes
// depend on the machine and on Go's version.
func TestCodeOfAPackageThatHoldsTheContext(t *testing.T) {
	const (
		mostForAModel = 8
		mostInAll     = 80
	)

	functions := compiledFunctions(t, "./testdata/holds")

	forAModel := slices.DeleteFunc(slices.Clone(functions), func(name string) bool {
		return !strings.Contains(name, "Counted")
	})

	require.NotEmpty(t, forAModel, "the package has functions made for its model")

	require.LessOrEqual(
		t,
		len(forAModel),
		mostForAModel,
		"these functions are compiled for each model, in every package that names the context. A "+
			"method of Table or ModelBuilder needs a type parameter of its own, and a helper that "+
			"has none must not reach Query[T]:\n%s",
		strings.Join(forAModel, "\n"),
	)

	require.LessOrEqual(
		t,
		len(functions),
		mostInAll,
		"these functions are compiled in every package that names the context, and the package "+
			"itself has next to none:\n%s",
		strings.Join(functions, "\n"),
	)
}

// Reading whole rows through a Table needs no Query[T]: the work is on untyped, and only
// the entities it returns have a type. One method of Table that makes a Query[T] on the
// way brings every method of Query into the package, for each model.
func TestReadingATableCompilesNoQuery(t *testing.T) {
	queries := slices.DeleteFunc(compiledFunctions(t, "./testdata/reads"), func(name string) bool {
		return !strings.Contains(name, "ant.(*Query[")
	})

	require.Empty(t, queries, "a method of Table that reads rows makes a Query[T]")
}

// compiledFunctions returns the names of the functions the compiler wrote for a package,
// before the linker drops any.
func compiledFunctions(t *testing.T, pkg string) []string {
	t.Helper()

	archive, err := exec.CommandContext(
		t.Context(),
		"go",
		"list",
		"-export",
		"-f",
		"{{.Export}}",
		pkg,
	).Output()
	require.NoError(t, err)

	symbols, err := exec.CommandContext(
		t.Context(),
		"go",
		"tool",
		"nm",
		strings.TrimSpace(string(archive)),
	).Output()
	require.NoError(t, err)

	var functions []string

	for line := range strings.Lines(string(symbols)) {
		if _, name, ok := strings.Cut(line, " T "); ok {
			functions = append(functions, strings.TrimSpace(name))
		}
	}

	return functions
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
