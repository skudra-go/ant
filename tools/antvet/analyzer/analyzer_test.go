package analyzer_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/skudra-go/ant/tools/antvet/analyzer"
)

func Test(t *testing.T) {
	analysistest.Run(
		t,
		analysistest.TestData(),
		analyzer.Analyzer,
		"models",
		"example",
		"dotted",
		"rawsql",
		"renamed",
		"conventioned",
	)
}

// TestRawSQLOff runs with -rawsql=false, which leaves raw SQL unchecked.
func TestRawSQLOff(t *testing.T) {
	if err := analyzer.Analyzer.Flags.Set("rawsql", "false"); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := analyzer.Analyzer.Flags.Set("rawsql", "true"); err != nil {
			t.Fatal(err)
		}
	})

	analysistest.Run(
		t,
		analysistest.TestData(),
		analyzer.Analyzer,
		"rawsqloff",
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
