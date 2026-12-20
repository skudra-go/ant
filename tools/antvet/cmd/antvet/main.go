// Command antvet checks ant code for mistakes the compiler cannot see: field
// pointers that are not probes or are of the wrong model, Find keys of the
// wrong type, changes saved through another context, and columns of a raw
// PostgreSQL SELECT that no model maps. Run it through go vet:
//
//	go install github.com/skudra-go/ant/tools/antvet/cmd/antvet@latest
//	go vet -vettool=$(which antvet) ./...
//
// Add -rawsql=false to leave raw SQL unchecked, as for a database whose tables
// have columns the models leave out.
package main

import (
	"golang.org/x/tools/go/analysis/unitchecker"

	"github.com/skudra-go/ant/tools/antvet/analyzer"
)

func main() { unitchecker.Main(analyzer.Analyzer) }
