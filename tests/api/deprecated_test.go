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

// noRewrite lists the deprecated names that no tool can rewrite, and why.
var noRewrite = map[string]string{
	"Ordered": "a constraint, which inlines as its union of types and not as a name",
	"Number":  "a constraint, which inlines as its union of types and not as a name",
}

// A name that ant deprecates is rewritten for the user: by go fix, if it is marked
// //go:fix inline, or by antvet, if it is in the table of renames there.
func TestDeprecatedNamesAreRewritten(t *testing.T) {
	root := filepath.Join("..", "..")

	table, err := os.ReadFile(filepath.Join(root, "tools", "antvet", "analyzer", "renames.go"))
	require.NoError(t, err)

	found := 0

	check := func(name string, doc *ast.CommentGroup) {
		if doc == nil || !strings.Contains(doc.Text(), "Deprecated:") {
			return
		}

		found++

		for _, line := range doc.List {
			if line.Text == "//go:fix inline" {
				return
			}
		}

		if noRewrite[name] == "" && !strings.Contains(string(table), `"`+name+`":`) {
			t.Errorf(
				"%s is deprecated, and nothing rewrites it: mark it //go:fix inline, or, if it is generic, add it to tools/antvet/analyzer/renames.go (decision 339)",
				name,
			)
		}
	}

	for _, pkg := range packages {
		files, err := filepath.Glob(filepath.Join(root, pkg, "*.go"))
		require.NoError(t, err)

		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}

			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
			require.NoError(t, err)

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
		}
	}

	require.NotZero(t, found, "no deprecated name was found, though ant has some")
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
