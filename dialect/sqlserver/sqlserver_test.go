package sqlserver

import (
	"errors"
	"fmt"
	"github.com/skudra-go/ant/qb"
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

// fakeSQLError is the shape the driver's error has, without the import.
type fakeSQLError struct {
	number  int32
	message string
}

func (e *fakeSQLError) Error() string           { return fmt.Sprintf("mssql: error %d", e.number) }
func (e *fakeSQLError) SQLErrorNumber() int32   { return e.number }
func (e *fakeSQLError) SQLErrorMessage() string { return e.message }

// The driver's error numbers become the SQLSTATE codes ant classifies errors
// by, so a lock timeout, a truncated value and a bad date read as they do on
// PostgreSQL instead of as KindInternal.
func TestState(t *testing.T) {
	cases := map[int32]string{
		2601: "23505",
		2627: "23505",
		547:  "23503",
		515:  "23502",
		1205: "40P01",
		208:  "42P01",
		1222: "55P03",
		2628: "22001",
		8152: "22001",
		220:  "22003",
		232:  "22003",
		517:  "22008",
		8169: "22018",
		8115: "22003",
		241:  "22007",
		8134: "22012",
		245:  "22018",
		8114: "22018",
		242:  "22008",
		102:  "",
	}

	for number, want := range cases {
		err := fmt.Errorf("wrapped: %w", &fakeSQLError{number: number})

		if got := state(err); got != want {
			t.Errorf("error %d: state %q, want %q", number, got, want)
		}
	}

	if got := state(errors.New("not a driver error")); got != "" {
		t.Errorf("a plain error: state %q, want %q", got, "")
	}
}

// 547 covers a foreign key and a check failure, told apart by the message.
func TestStateCheckConstraint(t *testing.T) {
	check := &fakeSQLError{
		number:  547,
		message: "The INSERT statement conflicted with the CHECK constraint \"age_limit\".",
	}

	if got := state(check); got != "23514" {
		t.Errorf("a check failure: state %q, want %q", got, "23514")
	}

	foreign := &fakeSQLError{
		number: 547,
		message: "The INSERT statement conflicted with the FOREIGN KEY " +
			"constraint \"posts_user_id_fkey\".",
	}

	if got := state(foreign); got != "23503" {
		t.Errorf("a foreign key failure: state %q, want %q", got, "23503")
	}
}

// COLLATE takes a bare name on SQL Server, where a quoted one is a syntax error,
// and a name that is not a plain word is refused rather than written as SQL.
func TestCollationIsBare(t *testing.T) {
	name := qb.Column{Name: "name"}

	sql, _, err := Dialect.Render(&qb.Select{
		Columns: []qb.Selected{{Value: qb.Collate{Value: name, Collation: "Latin1_General_BIN"}}},
		From:    qb.Source{Name: "users"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(sql, "[name] COLLATE Latin1_General_BIN") {
		t.Fatalf("got %s", sql)
	}

	for _, bad := range []string{"", "Latin1 General", "x]; DROP TABLE users; --"} {
		_, _, err := Dialect.Render(&qb.Select{
			Columns: []qb.Selected{{Value: qb.Collate{Value: name, Collation: bad}}},
			From:    qb.Source{Name: "users"},
		})
		if err == nil {
			t.Fatalf("collation %q was written", bad)
		}
	}
}
