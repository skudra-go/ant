package sqlserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/qb"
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

// go-mssqldb sends an int8 as an unsigned tinyint, so the dialect binds it as
// an int64 (#459).
func TestInt8BindsWide(t *testing.T) {
	small := int8(-5)

	for _, v := range []any{int8(-5), &small} {
		if got := dialect.Arg(Dialect, v); got != int64(-5) {
			t.Fatalf("Arg(%T) = %#v, want int64(-5)", v, got)
		}
	}

	var none *int8
	if got := dialect.Arg(Dialect, none); got != any(none) {
		t.Fatalf("a nil *int8 stays as it is, got %#v", got)
	}
}

// Each number a client's mistake or a busy row raises has a SQLSTATE, so
// ant.KindOf places it as it does on PostgreSQL, rather than as an internal
// error (#450, #506).
func TestState(t *testing.T) {
	for number, want := range map[int32]string{
		2627: "23505",
		2601: "23505",
		515:  "23502",
		1205: "40P01",
		208:  "42P01",
		1222: "55P03",
		2628: "22001",
		8152: "22001",
		220:  "22003",
		232:  "22003",
		8115: "22003",
		517:  "22008",
		241:  "22007",
		242:  "22007",
		245:  "22P02",
		8114: "22P02",
		8169: "22P02",
		8134: "22012",
		102:  "",
	} {
		if got := state(numberedError{number, "message"}); got != want {
			t.Errorf("state(%d) = %q, want %q", number, got, want)
		}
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
