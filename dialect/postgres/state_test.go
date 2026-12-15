package postgres

import (
	"errors"
	"fmt"
	"testing"
)

// pgx's error for an integer that its parameter's type can't hold is 22003, as
// the server's own would be (#473).
func TestStateIntegerOutOfRange(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("failed to encode args[2]: %w", fmt.Errorf(
			"unable to encode 100000 into binary format for int2 (OID 21): %w",
			errors.New("100000 is greater than maximum value for int2"),
		)): "22003",
		errors.New("-2147483649 is less than minimum value for int4"): "22003",
		errors.New("duplicate key value violates unique constraint"):  "",
		errors.New("40000 is greater than maximum value for Uint32"):  "",
		fmt.Errorf("wrap: %w", errors.New("connection refused")):      "",
	} {
		if got := state(err); got != want {
			t.Errorf("state(%v) = %q, want %q", err, got, want)
		}
	}
}
