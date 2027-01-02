package analyzer

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTablesCoverAPI fails when an exported function or method of the root
// package takes a field or relation pointer and is in none of the tables. It
// walks docs/api.txt rather than the code, so an API added without an entry is
// caught here instead of at run time, where only the call that misses a probe
// fails.
//
// A method of a receiver antvet does not follow is left out too: the ModelBuilder
// ones are judged by the key and relation rules where a model's Configure is
// read, and an Expr or Window names no model a call could disagree with. A few
// functions take one without any table judging it, and are listed below so a new
// one still has to be seen.
func TestTablesCoverAPI(t *testing.T) {
	file := filepath.Join("..", "..", "..", "docs", "api.txt")

	handle, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()

	scanner := bufio.NewScanner(handle)

	for scanner.Scan() {
		line := scanner.Text()

		if !strings.HasPrefix(line, "ant: func ") {
			continue
		}

		sig := parseSignature(strings.TrimPrefix(line, "ant: "))

		// unjudged classifies package-level functions only; a method that
		// happens to share a name must still pass through the table check.
		unjudgedHere := sig.receiver == "" && unjudged[sig.name]

		if sig.name == "" || !takesPointer(sig) || inTable(sig) || unjudgedHere {
			continue
		}

		if sig.receiver != "" && !judged(sig.receiver) {
			continue
		}

		funcLabel := sig.name

		if sig.receiver != "" {
			funcLabel = sig.receiver + " " + sig.name
		}

		t.Errorf(
			"func %s takes a field or relation pointer but is in no table; "+
				"add it to fieldFuncs/fieldMethods in tools/antvet/analyzer/analyzer.go, "+
				"or to unjudged in api_test.go with the reason",
			funcLabel,
		)
	}

	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
}

// inTable reports whether the call the signature describes is in a table, by
// the name it goes under there. aggregates is no table of its own: a function
// of it still takes its field pointer from its entry in fieldFuncs.
func inTable(sig signature) bool {
	if sig.name == "" {
		return false
	}

	if sig.receiver != "" {
		_, ok := fieldMethods[sig.name]

		return ok
	}

	_, ok := fieldFuncs[sig.name]

	return ok
}

// judged reports whether antvet judges a method of the receiver at all. Those
// of a ModelBuilder are left to the key and relation rules, which judge them
// where a model's Configure is read, and an Expr or Window names no model a call
// could disagree with. Every function of the package is judged through the
// tables, so it has no receiver here.
func judged(receiver string) bool {
	switch {
	case strings.HasPrefix(receiver, "*Query["), strings.HasPrefix(receiver, "*Table["):
		return true
	case strings.HasPrefix(receiver, "*Join2["),
		strings.HasPrefix(receiver, "*Join3["),
		strings.HasPrefix(receiver, "*Join4["):
		return true
	}

	return false
}

// signature is one entry of docs/api.txt, split into its name and parameter
// types, the receiver left out.
type signature struct {
	name     string
	receiver string
	// typeParams are the type parameters the function itself declares in
	// the bracket after its name, in declaration order.
	typeParams []string
	// kinds are the parameter types; variadic ones keep their "..." so they
	// can be told from a slice parameter.
	kinds []string
}

// parseSignature reads "recv) Name[T any](params) Result" into a signature.
func parseSignature(line string) signature {
	// A function of the package has no receiver, so the parenthesis that
	// follows its name opens its parameters; a method's name follows its
	// receiver's, which comes first.
	line = strings.TrimPrefix(line, "func ")
	rest, recv := line, ""

	if strings.HasPrefix(line, "(") {
		received := closingParen(line, 0)
		if received < 0 {
			return signature{}
		}

		recv = strings.TrimSpace(line[1:received])
		rest = strings.TrimSpace(line[received+1:])
	}

	open := strings.IndexByte(rest, '(')
	if open <= 0 {
		return signature{}
	}

	nameRaw := rest[:open]
	name := nameRaw

	var typeParams []string

	if cut := strings.IndexByte(nameRaw, '['); cut >= 0 {
		name = nameRaw[:cut]

		if closeAt := matchingBracket(nameRaw, cut, '[', ']'); closeAt > cut {
			typeParams = typeParameterNames(nameRaw[cut+1 : closeAt])
		}
	}

	closeAt := closingParen(rest, open)
	if closeAt < 0 {
		return signature{}
	}

	recv = strings.TrimSpace(recv)

	return signature{
		name:       name,
		receiver:   typeOf(recv),
		typeParams: typeParams,
		kinds:      parameterTypes(rest[open+1 : closeAt]),
	}
}

// matchingBracket returns the index of the bracket that closes the one at
// open, counting nested brackets of the same pair.
func matchingBracket(line string, open int, openCh, closeCh byte) int {
	depth := 0

	for i := open; i < len(line); i++ {
		switch line[i] {
		case openCh:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// typeParameterNames reads the declared names from a type-parameter list such
// as "J any" or "R, A, C any": the first identifier of each comma-separated
// declaration. The same extraction reads type arguments ("A, B") in a
// receiver expression.
func typeParameterNames(list string) []string {
	var names []string

	for _, part := range splitTopLevel(list, ',') {
		part = strings.TrimSpace(part)
		name := leadingIdent(part)

		// [Q Query[T]] stands for a query, so a *Q is one and no field pointer.
		if name == "" || strings.HasPrefix(strings.TrimSpace(part[len(name):]), "Query[") {
			continue
		}

		names = append(names, name)
	}

	return names
}

// splitTopLevel splits s on sep outside parentheses, brackets and braces.
func splitTopLevel(s string, sep byte) []string {
	var parts []string

	start, depth := 0, 0

	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case sep:
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}

	return append(parts, s[start:])
}

// leadingIdent returns the leading Go identifier of s, or "" when it does not
// start with one.
func leadingIdent(s string) string {
	i := 0

	for i < len(s) && isIdentByte(s[i]) {
		i++
	}

	return s[:i]
}

func isIdentByte(b byte) bool {
	return b == '_' ||
		(b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9')
}

// receiverTypeParams returns the type parameter names spelled in the receiver
// type, such as A and B in "*Join2[A, B]".
func receiverTypeParams(receiver string) map[string]bool {
	names := map[string]bool{}

	for i := 0; i < len(receiver); i++ {
		if receiver[i] != '[' {
			continue
		}

		closeAt := matchingBracket(receiver, i, '[', ']')
		if closeAt < 0 {
			break
		}

		for _, name := range typeParameterNames(receiver[i+1 : closeAt]) {
			names[name] = true
		}

		i = closeAt
	}

	return names
}

// closingParen returns the index of the parenthesis that closes the one at
// open, counting nested ones.
func closingParen(line string, open int) int {
	depth := 0

	for i := open; i < len(line); i++ {
		switch line[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}

	return -1
}

// parameterTypes splits a parameter list on its top-level commas, the ones
// outside parentheses, brackets and braces, and returns each parameter's type:
// the names before it dropped.
func parameterTypes(params string) []string {
	var (
		types []string
		start int
		depth int
	)

	for i := 0; i < len(params); i++ {
		switch params[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				types = append(types, typeOf(params[start:i]))
				start = i + 1
			}
		}
	}

	return append(types, typeOf(params[start:]))
}

// typeOf returns the type of a single parameter, whose name before it dropped.
func typeOf(param string) string {
	param = strings.TrimSpace(param)
	if space := strings.IndexByte(param, ' '); space >= 0 {
		param = strings.TrimSpace(param[space+1:])
	}

	return param
}

// takesPointer reports whether any parameter is a field or relation pointer
// whose target is one of the function's own type parameters. Matching is
// structural rather than by a fixed list of spellings: JoinMany[J],
// JoinMany[C] and JoinMany[D] must be recognized exactly like the *[]R and
// *[]T spellings the first version of this guard was written for. Type
// parameters the receiver declares (T in (*Table[T]).Insert) are excluded, so
// its entities ...*T parameter is not mistaken for a field pointer. The same
// exclusion keeps (*Query[T]).Recursive's *[]T and RecursiveOne's **T out of
// this text net by the literal rule; those two stay in fieldMethods and their
// behavior is pinned by the // want lines in testdata/src/example/scope.go.
func takesPointer(sig signature) bool {
	own := map[string]bool{}

	for _, name := range sig.typeParams {
		own[name] = true
	}

	receiver := receiverTypeParams(sig.receiver)

	for _, kind := range sig.kinds {
		if pointerTargetsOwnType(kind, own, receiver) {
			return true
		}
	}

	return false
}

// pointerTargetsOwnType recognizes the four pointer shapes ant's API spells
// with a function-declared type parameter X: *X and ...*X are field pointers,
// while **X and *[]X are relation pointers.
func pointerTargetsOwnType(kind string, own, receiver map[string]bool) bool {
	k := strings.TrimSpace(kind)
	if strings.HasPrefix(k, "...") {
		k = strings.TrimSpace(k[3:])
	}

	var target string

	switch {
	case strings.HasPrefix(k, "**"):
		target = k[2:]
	case strings.HasPrefix(k, "*[]"):
		target = k[3:]
	case strings.HasPrefix(k, "*"):
		target = k[1:]
	default:
		return false
	}

	target = strings.TrimSpace(target)

	// A compound target such as Field[V] is not a bare type parameter of
	// this signature.
	if leadingIdent(target) != target {
		return false
	}

	return own[target] && !receiver[target]
}

// unjudged lists package-level functions that take a pointer the structural
// matcher sees but no field/relation table judges. Each entry is a deliberate
// classification so a newly added pointer-taking API still has to be seen. The
// guard applies this map to receiver-less signatures only; a method sharing a
// name is judged through fieldMethods instead.
var unjudged = map[string]bool{
	"GenerateKey": true, // only read at run time, from a copy of the field too

	// Unit-of-work and session functions take an entity model (*T) or a DB
	// handle (*DB), never a field pointer; the matcher counts *T/*DB because
	// T/DB are the function's own type parameters.
	"Add":          true, // entity *T
	"Attach":       true, // entity *T
	"Clone":        true, // entity *T copied
	"Detach":       true, // entity *T
	"Entry":        true, // entity *T
	"MarkModified": true, // entity *T
	"Remove":       true, // entity *T
	"TrackGraph":   true, // root entity *T
	"Validate":     true, // entity *E
	"Begin":        true, // DB handle *DB
	"DryRun":       true, // DB handle *DB
	"Diagnose":     true, // DB handle *DB
	"Session":      true, // DB handle *DB
	"UseConn":      true, // DB handle *DB and a concrete *sql.Conn
	"UseExecutor":  true, // DB handle *DB and an Executor interface
	"UseTx":        true, // DB handle *DB and a concrete *sql.Tx
}
