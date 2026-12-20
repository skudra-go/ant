// want package:"models Thing=things naming"

// Package conventioned adds a convention, which may rename any table, so raw
// queries are not checked.
package conventioned

import "github.com/skudra-go/ant"

type Thing struct {
	ID int64
}

type DB struct {
	ant.Context
	Things ant.Table[Thing]
}

var _ = ant.WithConvention(func(*ant.ModelConvention) {})

func query(db *DB) {
	ant.Raw[Thing](db, `SELECT id, missing FROM things`)
}
