// Package plugin registers antvet as a golangci-lint module plugin, so its
// reports come with golangci-lint's, in the editor and in CI. Build a
// golangci-lint that holds it with golangci-lint custom and a .custom-gcl.yml:
//
//	version: v2.15.0
//	plugins:
//	  - module: github.com/skudra-go/ant/tools/antvet
//	    import: github.com/skudra-go/ant/tools/antvet/plugin
//	    version: latest
//
// then enable it in .golangci.yml, under the name antvet:
//
//	version: "2"
//	linters:
//	  enable:
//	    - antvet
//	  settings:
//	    custom:
//	      antvet:
//	        type: module
//
// antvet has no settings. A settings block given anyway must be empty, so a
// misspelled or invented option fails the run rather than doing nothing.
package plugin

import (
	"fmt"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/skudra-go/ant/tools/antvet/analyzer"
)

// Name is the name antvet registers under, and so the key of its block under
// linters.settings.custom in .golangci.yml.
const Name = "antvet"

func init() {
	register.Plugin(
		Name,
		New,
	)
}

// Settings are the plugin's settings in .golangci.yml. There are none yet.
type Settings struct{}

// Plugin is antvet as golangci-lint loads it.
type Plugin struct{}

// New returns the plugin for the settings golangci-lint read from its
// configuration. It fails on any setting, since antvet has none.
func New(settings any) (register.LinterPlugin, error) {
	if _, err := register.DecodeSettings[Settings](settings); err != nil {
		return nil, fmt.Errorf("antvet has no settings: %w", err)
	}

	return &Plugin{}, nil
}

// BuildAnalyzers returns antvet's analyzer.
func (*Plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{analyzer.Analyzer}, nil
}

// GetLoadMode says antvet needs types: it compares models and keys by type.
func (*Plugin) GetLoadMode() string {
	return register.LoadModeTypesInfo
}
