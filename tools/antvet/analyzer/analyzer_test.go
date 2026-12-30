package analyzer_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/skudra-go/ant/tools/antvet/analyzer"
)

func Test(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), analyzer.Analyzer, "models", "example", "dotted")
}

// TestRenames checks that ant's old names become the new ones, in calls, chains and method
// values, and that the application's own methods of those names stay.
func TestRenames(t *testing.T) {
	analysistest.RunWithSuggestedFixes(
		t,
		analysistest.TestData(),
		analyzer.Analyzer,
		"renames",
	)
}

// TestSuggestedFixes checks the fix a report offers, when exactly one probe of
// the model is visible, and that it offers none when it cannot be sure which.
func TestSuggestedFixes(t *testing.T) {
	analysistest.RunWithSuggestedFixes(
		t,
		analysistest.TestData(),
		analyzer.Analyzer,
		"fixes",
	)
}
