package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A name that ant deprecates is rewritten for the user: by go fix, if it is marked
// //go:fix inline, or by antvet, if it is in the table of renames there.
func TestDeprecatedNamesAreRewritten(t *testing.T) {
	root := filepath.Join("..", "..")

	table, err := os.ReadFile(filepath.Join(root, "tools", "antvet", "analyzer", "renames.go"))
	require.NoError(t, err)

	for _, pkg := range packages {
		files, err := filepath.Glob(filepath.Join(root, pkg, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files, pkg)

		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}

			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
			require.NoError(t, err)

			for _, name := range withoutRewrite(file, string(table)) {
				t.Errorf(
					"%s is deprecated, and nothing rewrites it: mark it //go:fix inline, or, if it is generic, add it to tools/antvet/analyzer/renames.go (decision 339)",
					name,
				)
			}
		}
	}
}

// ant has no deprecated name at times, so this holds that the test above would find one.
func TestWithoutRewriteFindsDeprecatedNames(t *testing.T) {
	const source = `package ant

// Old is New.
//
// Deprecated: Use New.
func Old() {}

// Inlined is New.
//
// Deprecated: Use New.
//
//go:fix inline
func Inlined() {}

// Unfiltered is AllRows.
//
// Deprecated: Use AllRows.
func (q *Query[T]) Unfiltered() {}

// First is New.
//
// Deprecated: Use New.
func (q *Query[T]) First() {}

// Number is a number.
//
// Deprecated: Nothing uses it.
type Number interface{ ~int }

const (
	// Limit is Max.
	//
	// Deprecated: Use Max.
	Limit = 1

	Max = 1
)

// New is in use.
func New() {}
`

	file, err := parser.ParseFile(token.NewFileSet(), "", source, parser.ParseComments)
	require.NoError(t, err)

	require.Equal(
		t,
		[]string{"Old", "Query.First", "Number", "Limit"},
		withoutRewrite(file, `"Query.Unfiltered": "AllRows",`),
	)
}

// withoutRewrite returns the deprecated names of file that no tool rewrites. table is the
// source of antvet's table of renames.
func withoutRewrite(file *ast.File, table string) []string {
	var found []string

	check := func(name string, doc *ast.CommentGroup) {
		if doc == nil || !strings.Contains(doc.Text(), "Deprecated:") {
			return
		}

		for _, line := range doc.List {
			if line.Text == "//go:fix inline" {
				return
			}
		}

		if !strings.Contains(table, `"`+name+`":`) {
			found = append(found, name)
		}
	}

	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			check(funcName(d), d.Doc)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				name, doc := specName(spec)
				check(name, d.Doc)
				check(name, doc)
			}
		}
	}

	return found
}

// funcName returns the name of a function, or Type.Method.
func funcName(d *ast.FuncDecl) string {
	if d.Recv == nil {
		return d.Name.Name
	}

	recv := d.Recv.List[0].Type

	for {
		switch x := recv.(type) {
		case *ast.StarExpr:
			recv = x.X
		case *ast.IndexExpr:
			recv = x.X
		case *ast.IndexListExpr:
			recv = x.X
		case *ast.Ident:
			return x.Name + "." + d.Name.Name
		default:
			return d.Name.Name
		}
	}
}

func specName(spec ast.Spec) (string, *ast.CommentGroup) {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return s.Name.Name, s.Doc
	case *ast.ValueSpec:
		return s.Names[0].Name, s.Doc
	}

	return "", nil
}
