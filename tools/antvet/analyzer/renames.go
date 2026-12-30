package analyzer

import (
	"go/ast"
	"go/types"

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

// checkRenames reports uses of ant's old names, with the new one as a fix.
func checkRenames(pass *analysis.Pass, in *inspector.Inspector) {
	in.Preorder([]ast.Node{(*ast.Ident)(nil)}, func(n ast.Node) {
		id := n.(*ast.Ident)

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
	})
}
