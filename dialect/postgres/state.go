package postgres

import (
	"errors"
	"regexp"

	"github.com/skudra-go/ant/dialect"
)

func init() { dialect.RegisterErrors(state) }

// intRange matches the error pgx gives for an integer too big or too small
// for the parameter's type, as when a Go int goes into a smallint column. pgx
// refuses it before the statement is sent, so the error has no SQLSTATE and
// no type of its own to match: this text is pgx's own, not the server's.
var intRange = regexp.MustCompile(
	`(?:greater than maximum|less than minimum) value for int(?:2|4|8)\b`,
)

// state gives the SQLSTATE PostgreSQL would have given an error pgx raises in
// its place: 22003, numeric value out of range, for an integer that does not
// fit its column, which KindOf then calls the request's fault, as MySQL's own
// 22003 is (#473).
func state(err error) string {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if intRange.MatchString(e.Error()) {
			return "22003"
		}
	}

	return ""
}
