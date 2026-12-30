package analyzer

import (
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
)

// renames lists what ant renamed and go fix can't rewrite, by its old name: a function,
// or a method as Type.Method. The old name takes the same arguments as the new one.
// An alias, a constant or a function without type parameters needs no line here, as
// //go:fix inline does it (decision 339).
var renames = map[string]string{
	"Query.Unfiltered": "AllRows",
	"Table.Unfiltered": "AllRows",
}

// checkRenames reports uses of ant's old names, with the new one as a fix. As
// staticcheck does, it leaves alone a function that is deprecated itself.
func checkRenames(pass *analysis.Pass, in *inspector.Inspector) {
	nodes := []ast.Node{(*ast.FuncDecl)(nil), (*ast.Ident)(nil)}

	in.Nodes(nodes, func(n ast.Node, push bool) bool {
		if !push {
			return true
		}

		if d, ok := n.(*ast.FuncDecl); ok {
			return !deprecated(d.Doc)
		}

		checkRename(pass, n.(*ast.Ident))

		return true
	})
}

// deprecated reports whether doc has a paragraph that says so, in the form that Go's
// tools read.
func deprecated(doc *ast.CommentGroup) bool {
	for paragraph := range strings.SplitSeq(doc.Text(), "\n\n") {
		if strings.HasPrefix(paragraph, "Deprecated: ") {
			return true
		}
	}

	return false
}

func checkRename(pass *analysis.Pass, id *ast.Ident) {
	f, ok := pass.TypesInfo.Uses[id].(*types.Func)
	if !ok || f.Pkg() == nil || f.Pkg().Path() != antPath {
		return
	}

	old := f.Name()

	if recv := f.Signature().Recv(); recv != nil {
		t := recv.Type()

		if p, ok := t.(*types.Pointer); ok {
			t = p.Elem()
		}

		named, ok := t.(*types.Named)
		if !ok {
			return
		}

		old = named.Obj().Name() + "." + old
	}

	now, ok := renames[old]
	if !ok {
		return
	}

	pass.Report(analysis.Diagnostic{
		Pos:     id.Pos(),
		End:     id.End(),
		Message: old + " is the old name of " + now,
		SuggestedFixes: []analysis.SuggestedFix{
			{
				Message: "use " + now,
				TextEdits: []analysis.TextEdit{
					{Pos: id.Pos(), End: id.End(), NewText: []byte(now)},
				},
			},
		},
	})
}
