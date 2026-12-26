//go:build go1.28

package gotest

import (
	"go/analysis"
	"go/types"

	xanalysis "golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"

	"github.com/skudra-go/ant/tools/antvet/analyzer"
)

// Analyzer is analyzer.Analyzer with the types of go/analysis, the only ones go
// test takes. The checks and their reports are the same.
var Analyzer = &analysis.Analyzer{
	Name:      analyzer.Analyzer.Name,
	Doc:       analyzer.Analyzer.Doc,
	Run:       run,
	FactTypes: factTypes(),
}

func factTypes() []analysis.Fact {
	facts := make([]analysis.Fact, len(analyzer.Analyzer.FactTypes))

	for i, fact := range analyzer.Analyzer.FactTypes {
		facts[i] = fact
	}

	return facts
}

func run(pass *analysis.Pass) (any, error) {
	return analyzer.Analyzer.Run(&xanalysis.Pass{
		Analyzer:     analyzer.Analyzer,
		Fset:         pass.Fset,
		Files:        pass.Files,
		OtherFiles:   pass.OtherFiles,
		IgnoredFiles: pass.IgnoredFiles,
		Pkg:          pass.Pkg,
		TypesInfo:    pass.TypesInfo,
		TypesSizes:   pass.TypesSizes,
		TypeErrors:   pass.TypeErrors,
		ResultOf: map[*xanalysis.Analyzer]any{
			inspect.Analyzer: inspector.New(pass.Files),
		},
		ReadFile: pass.ReadFile,
		Report:   func(d xanalysis.Diagnostic) { pass.Report(diagnostic(d)) },
		ImportObjectFact: func(object types.Object, fact xanalysis.Fact) bool {
			return pass.ImportObjectFact(object, fact)
		},
		ImportPackageFact: func(pkg *types.Package, fact xanalysis.Fact) bool {
			return pass.ImportPackageFact(pkg, fact)
		},
		ExportObjectFact: func(object types.Object, fact xanalysis.Fact) {
			pass.ExportObjectFact(object, fact)
		},
		ExportPackageFact: func(fact xanalysis.Fact) { pass.ExportPackageFact(fact) },
		AllObjectFacts:    func() []xanalysis.ObjectFact { return objectFacts(pass) },
		AllPackageFacts:   func() []xanalysis.PackageFact { return packageFacts(pass) },
	})
}

func objectFacts(pass *analysis.Pass) []xanalysis.ObjectFact {
	var facts []xanalysis.ObjectFact

	for _, f := range pass.AllObjectFacts() {
		facts = append(facts, xanalysis.ObjectFact{Object: f.Object, Fact: f.Fact})
	}

	return facts
}

func packageFacts(pass *analysis.Pass) []xanalysis.PackageFact {
	var facts []xanalysis.PackageFact

	for _, f := range pass.AllPackageFacts() {
		facts = append(facts, xanalysis.PackageFact{Package: f.Package, Fact: f.Fact})
	}

	return facts
}

func diagnostic(d xanalysis.Diagnostic) analysis.Diagnostic {
	out := analysis.Diagnostic{
		Pos:      d.Pos,
		End:      d.End,
		Category: d.Category,
		Message:  d.Message,
		URL:      d.URL,
	}

	for _, fix := range d.SuggestedFixes {
		edits := make([]analysis.TextEdit, len(fix.TextEdits))

		for i, e := range fix.TextEdits {
			edits[i] = analysis.TextEdit{Pos: e.Pos, End: e.End, NewText: e.NewText}
		}

		out.SuggestedFixes = append(
			out.SuggestedFixes,
			analysis.SuggestedFix{Message: fix.Message, TextEdits: edits},
		)
	}

	for _, r := range d.Related {
		out.Related = append(
			out.Related,
			analysis.RelatedInformation{Pos: r.Pos, End: r.End, Message: r.Message},
		)
	}

	return out
}
