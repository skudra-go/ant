// Package gotest holds antvet as go test loads it from a go.vet file. With Go
// 1.28 and GOEXPERIMENT=vetfiles, this line in the go.vet file at a module's root
// makes go test refuse a package that antvet reports on, before any of its tests
// runs:
//
//	enable ./... github.com/skudra-go/ant/tools/antvet/gotest.Analyzer
//
// The package is empty before Go 1.28, whose go/analysis it needs.
package gotest
