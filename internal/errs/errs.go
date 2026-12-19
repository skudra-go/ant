// Package errs holds sentinel errors shared by ant's packages, and helpers
// the dialects share to read their drivers' errors.
package errs

import (
	"errors"
	"strings"
)

// ErrNotImplemented reports a feature that exists in the API but has no
// implementation yet.
var ErrNotImplemented = errors.New("ant: not implemented")

// ErrUnsupported reports something the connected database cannot do.
var ErrUnsupported = errors.New("ant: not supported by this database")

// ErrNoForeignKey reports a relation whose foreign key cannot be determined.
var ErrNoForeignKey = errors.New("ant: relation has no foreign key")

// ErrBadSchema reports models that cannot become a valid schema.
var ErrBadSchema = errors.New("ant: invalid schema")

// Quoted returns the text between the first open after marker in s and the
// next close, or "". Drivers that give a constraint's name only in their
// message put it in quotes after a fixed phrase, as SQL Server's "constraint
// 'name'" and MySQL's "for key 'name'" do.
func Quoted(s, marker, close string) string {
	_, after, ok := strings.Cut(s, marker)
	if !ok {
		return ""
	}

	name, _, ok := strings.Cut(after, close)
	if !ok {
		return ""
	}

	return name
}
