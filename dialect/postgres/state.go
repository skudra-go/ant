package postgres

import (
	"regexp"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/errs"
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
	// What the server answers has a code of its own.
	if _, ok := serverError(err); ok {
		return ""
	}

	if errs.Find(err, closed) {
		return "08006" // connection failure
	}

	if errs.Find(err, func(e error) bool { return intEncodeRange.MatchString(e.Error()) }) {
		return "22003" // numeric value out of range
	}

	return ""
}

// closed recognizes pgconn.ErrConnClosed, which pgx says of a connection that was
// lost while it was in use: the network's error goes to the first call that meets
// it, and the statement may report only that the connection is closed. It is known
// by its text, which is the whole error, since this package imports no driver.
func closed(err error) bool { return err.Error() == "conn closed" }
