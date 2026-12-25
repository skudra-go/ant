//go:build go1.28

package gotest

import (
	"go/analysis"
	"go/types"
	"testing"

	xanalysis "golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
)

// The reports, the facts that cross packages and the suggested fixes are those of
// analyzer.Analyzer: the same test data passes through both conversions.
func Test(t *testing.T) {
	testdata := analysistest.TestData() + "/../../analyzer/testdata"

	analysistest.Run(t, testdata, reversed, "models", "example", "dotted")
	analysistest.RunWithSuggestedFixes(t, testdata, reversed, "fixes")
}

// reversed is Analyzer for analysistest, which takes those of golang.org/x/tools.
var reversed = &xanalysis.Analyzer{
	Name:      Analyzer.Name,
	Doc:       Analyzer.Doc,
	FactTypes: reversedFacts(),
	Run: func(x *xanalysis.Pass) (any, error) {
		return Analyzer.Run(&analysis.Pass{
			Analyzer:   Analyzer,
			Fset:       x.Fset,
			Files:      x.Files,
			Pkg:        x.Pkg,
			TypesInfo:  x.TypesInfo,
			TypesSizes: x.TypesSizes,
			ReadFile:   x.ReadFile,
			Report: func(d analysis.Diagnostic) {
				out := xanalysis.Diagnostic{Pos: d.Pos, End: d.End, Message: d.Message}

				for _, fix := range d.SuggestedFixes {
					converted := xanalysis.SuggestedFix{Message: fix.Message}

					for _, e := range fix.TextEdits {
						converted.TextEdits = append(
							converted.TextEdits,
							xanalysis.TextEdit{Pos: e.Pos, End: e.End, NewText: e.NewText},
						)
					}

					out.SuggestedFixes = append(out.SuggestedFixes, converted)
				}

				x.Report(out)
			},
			ImportObjectFact: func(object types.Object, fact analysis.Fact) bool {
				return x.ImportObjectFact(object, fact)
			},
			ImportPackageFact: func(pkg *types.Package, fact analysis.Fact) bool {
				return x.ImportPackageFact(pkg, fact)
			},
			ExportObjectFact: func(object types.Object, fact analysis.Fact) {
				x.ExportObjectFact(object, fact)
			},
			ExportPackageFact: func(fact analysis.Fact) { x.ExportPackageFact(fact) },
		})
	},
}

func reversedFacts() []xanalysis.Fact {
	facts := make([]xanalysis.Fact, len(Analyzer.FactTypes))

	for i, fact := range Analyzer.FactTypes {
		facts[i] = fact
	}

	return facts
}
