package sqlserver

import (
	"errors"
	"fmt"
	"testing"
)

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
