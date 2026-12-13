// want package:"models Thing=things naming"

// Package renamed sets its own naming, after which no table or column is the
// convention's, so raw queries are not checked.
package renamed

import (
	"strings"

	"github.com/skudra-go/ant"
)

type Thing struct {
	ID        int64
	CreatedAt string
}

type DB struct {
	ant.Context
	Things ant.Table[Thing]
}

var _ = ant.WithNaming(ant.Naming{Column: strings.ToUpper})

func query(db *DB) {
	ant.Raw[Thing](db, `SELECT id, createdAt FROM things`)
}
