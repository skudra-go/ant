package plugin_test

import (
	"strings"
	"testing"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/skudra-go/ant/tools/antvet/analyzer"
	"github.com/skudra-go/ant/tools/antvet/plugin"
)

// load builds the plugin as golangci-lint does: by the name in .golangci.yml,
// with the settings found there.
func load(t *testing.T, settings any) (register.LinterPlugin, error) {
	t.Helper()

	newPlugin, err := register.GetPlugin("antvet")
	if err != nil {
		t.Fatal(err)
	}

	return newPlugin(settings)
}

// TestPlugin runs the analyzers the registered plugin builds on a module that
// has one report of each kind and probes and keys from another package, which
// reach the analyzer only as facts. golangci-lint custom runs the same module in
// CI.
func TestPlugin(t *testing.T) {
	p, err := load(
		t,
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	if mode := p.GetLoadMode(); mode != register.LoadModeTypesInfo {
		t.Fatalf("load mode is %q, want %q", mode, register.LoadModeTypesInfo)
	}

	analyzers, err := p.BuildAnalyzers()
	if err != nil {
		t.Fatal(err)
	}

	if len(analyzers) != 1 || analyzers[0] != analyzer.Analyzer {
		t.Fatalf("plugin builds %v, want antvet's analyzer alone", analyzers)
	}

	analysistest.Run(
		t,
		analysistest.TestData(),
		analyzers[0],
		"./...",
	)
}

// TestSettings checks that an empty settings block loads and that any setting
// fails, so a misspelled option is not silently ignored.
func TestSettings(t *testing.T) {
	for _, settings := range []any{
		nil,
		map[string]any{},
	} {
		if _, err := load(t, settings); err != nil {
			t.Errorf("settings %v: %v", settings, err)
		}
	}

	_, err := load(
		t,
		map[string]any{"strict": true},
	)
	if err == nil || !strings.Contains(err.Error(), `unknown field "strict"`) {
		t.Fatalf("an unknown setting gave %v, want an error naming it", err)
	}
}

func TestName(t *testing.T) {
	if plugin.Name != analyzer.Analyzer.Name {
		t.Fatalf("plugin registers as %q, the analyzer is %q", plugin.Name, analyzer.Analyzer.Name)
	}
}
