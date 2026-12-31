// Package store is the models package of an application.
package store

import "github.com/skudra-go/ant"

// Counted is a model whose name and field nothing else has, so that the functions
// compiled for it can be told by them.
type Counted struct {
	ID           int64
	CountedField string
}

// DB is the application's context.
type DB struct {
	ant.Context
	Counted ant.Table[Counted]
}
