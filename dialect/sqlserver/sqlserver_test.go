package sqlserver

import (
	"fmt"
	"strings"
	"testing"
)

// numberedError is a driver error with SQL Server's number and message.
type numberedError struct {
	number int32
	msg    string
}

func (e numberedError) Error() string           { return e.msg }
func (e numberedError) SQLErrorNumber() int32   { return e.number }
func (e numberedError) SQLErrorMessage() string { return e.msg }

// A violation's name follows the message's fixed phrase, before the duplicate
// value it quotes, so a value with quotes in it does not move it (#302).
func TestViolation(t *testing.T) {
	cases := []struct {
		err     numberedError
		name    string
		columns string
	}{
		{
			numberedError{
				2627,
				"Violation of UNIQUE KEY constraint 'users_email_key'. Cannot insert duplicate key " +
					"in object 'dbo.users'. The duplicate key value is (o'neil@example.com).",
			},
			"users_email_key",
			"",
		},
		{
			numberedError{
				2601,
				"Cannot insert duplicate key row in object 'dbo.users' with unique index " +
					"'users_org_handle_idx'. The duplicate key value is (acme, ann).",
			},
			"users_org_handle_idx",
			"",
		},
		{
			numberedError{
				547,
				`The INSERT statement conflicted with the FOREIGN KEY constraint "posts_user_id_fkey". ` +
					`The conflict occurred in database "db", table "dbo.users", column 'id'.`,
			},
			"posts_user_id_fkey",
			"",
		},
		{
			numberedError{
				515,
				"Cannot insert the value NULL into column 'nick', table 'db.dbo.users'; column does " +
					"not allow nulls. INSERT fails.",
			},
			"",
			"nick",
		},
	}

	for _, c := range cases {
		got, ok := violation(fmt.Errorf("wrapped: %w", c.err))
		if !ok || got.Name != c.name || strings.Join(got.Columns, ",") != c.columns {
			t.Errorf("%q: got %+v, %v", c.err.msg, got, ok)
		}
	}

	if _, ok := violation(numberedError{1205, "deadlock"}); ok {
		t.Error("a deadlock is no violation")
	}
}
