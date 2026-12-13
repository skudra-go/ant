package ant

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite" // driver "sqlite"
)

var errRefused = errors.New("refused")

// refusing is a value whose Scan always fails with errRefused.
type refusing struct{}

func (*refusing) Scan(any) error { return errRefused }

// An error met while rows are read comes back as it was, not joined to the
// nil that closing the rows returned, so errors.Unwrap and a comparison with
// the driver's error still work (#426, #445).
func TestReadErrorIsNotJoinedToASucceededClose(t *testing.T) {
	pool, err := sql.Open("sqlite", "file:close-error?mode=memory")
	require.NoError(t, err)

	t.Cleanup(func() { _ = pool.Close() })

	rows, err := pool.Query("SELECT 1")
	require.NoError(t, err)

	_, err = collect[refusing](rows)
	require.ErrorIs(t, err, errRefused)

	require.Equal(
		t,
		errRefused,
		errors.Unwrap(err),
		"got %T; the scan error should come back unjoined",
		err,
	)
}
