package ant

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

// The names a stack gives functions of this package turn into the names an
// application calls them by, whatever the generic instantiation holds, and
// anything an application cannot call has no name.
func TestPublicNameReadsStackFunctionNames(t *testing.T) {
	const ant = "github.com/skudra-go/ant."

	shape := "go.shape.struct { github.com/skudra-go/ant.Base; Name string; " +
		"Tags []string; Score map[string][2]int; F func(int) (string, error) }"

	cases := []struct {
		function string
		want     string
		ours     bool
	}{
		{ant + "Gt[...]", "ant.Gt", true},
		{ant + "Gt[go.shape.int]", "ant.Gt", true},
		{ant + "Fields", "ant.Fields", true},
		{ant + "(*Query[...]).OrderBy", "Query.OrderBy", true},
		{ant + "(*Query[" + shape + "]).OrderBy[go.shape.int]", "Query.OrderBy", true},
		{ant + "(*Table[...]).Find[...]", "Table.Find", true},
		{ant + "Query[" + shape + "].Where", "Query.Where", true},
		{ant + "fieldOf[...]", "", true},
		{ant + "(*builder).addWhere", "", true},
		{ant + "(*query).Where", "", true},
		{ant + "(*Query[...]).Where.func1", "", true},
		{ant + "Gt[...].func2.1", "", true},
		{ant + "(*Query[...]).Each-range1", "", true},
		{ant + "glob..func1", "", true},
		{"github.com/skudra-go/ant/internal/meta.Resolve", "", false},
		{"github.com/skudra-go/antvet.Run", "", false},
		{"github.com/skudra-go/ant_test.TestGt", "", false},
		{"main.main", "", false},
		{"", "", false},
	}

	for _, c := range cases {
		name, ours := publicName(c.function)
		if name != c.want || ours != c.ours {
			t.Errorf("publicName(%q) = %q, %v, want %q, %v", c.function, name, ours, c.want, c.ours)
		}
	}
}

type hintedUser struct {
	ID  int64
	Age int
}

// The function an error names is the outermost exported one the application
// called, found on the stack: a helper it calls is not named, a generic method
// of a generic type is, and so is a function the compiler inlined. Each call
// runs inside a function of another package, as an application's code does, so
// the walk stops there rather than at this test, which is in package ant too.
func TestCalledNameIsTheFunctionTheApplicationCalled(t *testing.T) {
	var (
		age  int
		cond Cond
		q    *Query[hintedUser]
	)

	//antvet:ignore not a probe, on purpose: the test checks the error
	sync.OnceFunc(func() { cond = Gt(&age, 1) })()
	//antvet:ignore not a probe, on purpose: the test checks the error
	sync.OnceFunc(func() { q = newQuery[hintedUser](nil).OrderBy(&age) })()

	if !errors.Is(cond.err, ErrNotProbe) ||
		!strings.Contains(cond.err.Error(), "ant.Gt got a *int;") {
		t.Errorf("Gt: %v", cond.err)
	}

	if !errors.Is(q.core.err, ErrNotProbe) ||
		!strings.Contains(q.core.err.Error(), "Query.OrderBy got a *int;") ||
		!strings.Contains(q.core.err.Error(), "from ant.Fields[hintedUser](),") {
		t.Errorf("OrderBy: %v", q.core.err)
	}
}

// A condition shared by queries of two models names each query's model in its
// own error, and the condition itself is left as it was.
func TestInQueryCopiesWhatItNames(t *testing.T) {
	var age int

	//antvet:ignore not a probe, on purpose: the test checks the error
	cond := Gt(&age, 1)
	joined := errors.Join(cond.err)

	first := inQuery(joined, []string{"User"})
	second := inQuery(joined, []string{"Post"})

	if first == nil || !strings.Contains(first.Error(), "ant.Fields[User]()") {
		t.Errorf("first = %v", first)
	}

	if second == nil || !strings.Contains(second.Error(), "ant.Fields[Post]()") {
		t.Errorf("second = %v", second)
	}

	if strings.Contains(cond.err.Error(), "from ant.Fields[User]()") ||
		strings.Contains(cond.err.Error(), "from ant.Fields[Post]()") {
		t.Errorf("the condition changed: %v", cond.err)
	}

	if again := inQuery(first, []string{"Post"}); again != nil {
		t.Errorf("a named error was named again: %v", again)
	}

	if !errors.Is(first, ErrNotProbe) {
		t.Errorf("first = %v, want ErrNotProbe", first)
	}
}
