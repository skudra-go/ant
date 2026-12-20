// Package rawsqloff has a raw query that antvet would report, and is checked
// with -rawsql=false, which turns the check off.
package rawsqloff

import "github.com/skudra-go/ant"

type Thing struct {
	ID int64
}

type DB struct {
	ant.Context
	Things ant.Table[Thing]
}

func query(db *DB) {
	ant.Raw[Thing](db, `SELECT id, missing FROM things`)
}
