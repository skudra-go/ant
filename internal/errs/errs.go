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

// ErrPlaceholder reports a write of an encrypted value that holds only the
// placeholder its JSON shows.
var ErrPlaceholder = errors.New(
	"ant: secure value holds only the \"[encrypted]\" placeholder; " +
		"load the row and decode onto it, or set the value before writing",
)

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

// maxDepth ends a walk through errors that wrap themselves.
const maxDepth = 32

// Find calls match with err and then with each error it wraps, through both
// forms of Unwrap, until match returns true, and reports whether it did. Unlike
// errors.As it goes on past an error that has the right shape and turns out to
// say nothing, or to be another library's.
func Find(err error, match func(error) bool) bool { return find(err, match, 0) }

func find(err error, match func(error) bool, depth int) bool {
	if err == nil || depth > maxDepth {
		return false
	}

	if match(err) {
		return true
	}

	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return find(errors.Unwrap(err), match, depth+1)
	}

	for _, inner := range joined.Unwrap() {
		if find(inner, match, depth+1) {
			return true
		}
	}

	return false
}
