// Package store is the models package of an application.
package store

import "github.com/skudra-go/ant"

// Counted is a model whose name and field nothing else has, so that the functions
// compiled for it can be told by them.
type Counted struct {
	ID           int64
	CountedField string
}

// Configure brings in the ModelBuilder of Counted, as it does in an application.
func (Counted) Configure(b *ant.ModelBuilder[Counted]) { b.Table("counted") }

// DB is the application's context.
type DB struct {
	ant.Context
	Counted ant.Table[Counted]
}
