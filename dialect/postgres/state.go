package postgres

import (
	"errors"
	"regexp"

	"github.com/skudra-go/ant/dialect"
)

func init() { dialect.RegisterErrors(state) }

// intEncodeRange matches the range check pgx's integer codecs run while
// encoding an argument for a narrower integer OID, before the statement is
// sent. The failure is a plain fmt.Errorf with no *pgconn.PgError and no
// SQLSTATE, so KindOf would otherwise call a caller-fixable overflow Internal.
// It is the same data exception the server reports as 22003 once it sees the
// value. Wording is pinned to pgx's stable codec messages; a pgx rewording
// simply stops matching and falls back to Internal rather than a false 400.
var intEncodeRange = regexp.MustCompile(
	`(?:greater than maximum|less than minimum) value for int(?:2|4|8)\b`,
)

// state translates driver-specific errors that carry no SQLSTATE.
func state(err error) string {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if intEncodeRange.MatchString(e.Error()) {
			return "22003" // numeric value out of range
		}
	}

	return ""
}
