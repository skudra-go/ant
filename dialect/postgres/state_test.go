package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStateIntegerEncodeRange(t *testing.T) {
	// The exact shape pgx v5.13 wraps: a bare range error under the codec's
	// "unable to encode ..." wrapper under pgx's "failed to encode args".
	chain := fmt.Errorf("failed to encode args[2]: %w",
		fmt.Errorf("unable to encode 100000 into binary format for int2 (OID 21): %w",
			errors.New("100000 is greater than maximum value for int2")))

	require.Equal(t, "22003", state(chain))

	low := fmt.Errorf("unable to encode -2147483649 into binary format for int4 (OID 23): %w",
		errors.New("-2147483649 is less than minimum value for int4"))
	require.Equal(t, "22003", state(low))

	// Text format uses the same codec wording.
	text := fmt.Errorf("unable to encode 40000 into text format for int2 (OID 21): %w",
		errors.New("40000 is greater than maximum value for int2"))
	require.Equal(t, "22003", state(text))
}

func TestStateIgnoresUnrelatedErrors(t *testing.T) {
	require.Empty(t, state(nil))
	require.Empty(t, state(errors.New("duplicate key value violates unique constraint")))
	require.Empty(t, state(fmt.Errorf("wrap: %w", errors.New("connection refused"))))
}
