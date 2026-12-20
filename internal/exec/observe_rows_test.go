package exec

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type fakeRows struct {
	columns     []string
	columnsErr  error
	scanErr     error
	err         error
	closeErr    error
	closed      int
	scanCalls   int
	columnsCall int
	left        int
}

func (f *fakeRows) Next() bool {
	if f.left == 0 {
		return false
	}

	f.left--

	return true
}

func (f *fakeRows) Scan(...any) error {
	f.scanCalls++

	return f.scanErr
}

func (f *fakeRows) Close() error {
	f.closed++

	return f.closeErr
}

func (f *fakeRows) Err() error { return f.err }

func (f *fakeRows) Columns() ([]string, error) {
	f.columnsCall++

	return f.columns, f.columnsErr
}

func (f *fakeRows) ColumnTypes() ([]*sql.ColumnType, error) { return nil, f.columnsErr }

// A Columns failure (e.g. the rows were closed before introspection) must be
// captured so closing the wrapper still delivers it to After exactly once.
func TestObservedRowsColumnsErrorReachesFinish(t *testing.T) {
	columnsErr := errors.New("rows closed")

	var got []error

	r := &observedRows{
		Rows:   &fakeRows{columnsErr: columnsErr},
		finish: func(err error, _ int64) { got = append(got, err) },
	}

	_, err := r.Columns()
	require.ErrorIs(t, err, columnsErr)

	require.NoError(t, r.Close())
	require.NoError(t, r.Close(), "close is idempotent")

	require.Len(t, got, 1, "After must fire exactly once")
	require.ErrorIs(t, got[0], columnsErr)
}

// A scan conversion error is delivered to After on close.
func TestObservedRowsScanErrorReachesFinish(t *testing.T) {
	scanErr := errors.New("cannot scan text into int")

	var got error

	r := &observedRows{
		Rows:   &fakeRows{scanErr: scanErr},
		finish: func(err error, _ int64) { got = err },
	}

	require.ErrorIs(t, r.Scan(new(int)), scanErr)
	require.NoError(t, r.Close())
	require.ErrorIs(t, got, scanErr)
}

// A clean early stop reports no error.
func TestObservedRowsCleanCloseReportsNil(t *testing.T) {
	var got error

	r := &observedRows{
		Rows:   &fakeRows{},
		finish: func(err error, _ int64) { got = err },
	}

	require.False(t, r.Next())
	require.NoError(t, r.Close())
	require.NoError(t, got)
}

// A query that fails while its rows are read reports the error with the rows
// read before it.
func TestObservedRowsCountRowsReadBeforeAnError(t *testing.T) {
	lateErr := errors.New("division by zero")

	var (
		got  error
		read int64
	)

	r := &observedRows{
		Rows: &fakeRows{left: 2, err: lateErr},
		finish: func(err error, n int64) {
			got, read = err, n
		},
	}

	require.True(t, r.Next())
	require.True(t, r.Next())
	require.False(t, r.Next())

	require.NoError(t, r.Close())
	require.ErrorIs(t, got, lateErr)
	require.EqualValues(t, 2, read)
}
