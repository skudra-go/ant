package exec

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/require"
)

// An error rows end with names its statement, once, whichever executor ran it.
func TestLateErrorNamesItsStatement(t *testing.T) {
	late := errors.New("duplicate key")
	c := &Config{Detailed: true}

	err := c.named(&fakeRows{err: late}, "INSERT INTO t").Err()
	require.ErrorIs(t, err, late)

	failed, ok := errors.AsType[*Error](err)
	require.True(t, ok)
	require.Equal(t, "INSERT INTO t", failed.SQL)
	require.Equal(t, "duplicate key [sql: INSERT INTO t]", err.Error())

	again := c.named(&fakeRows{err: err}, "another").Err()
	require.Same(t, failed, again, "an error that names its statement stays as it is")

	require.NoError(t, c.named(&fakeRows{}, "SELECT 1").Err())
}

type fakeExecutor struct {
	Executor
	rows Rows
}

func (f fakeExecutor) QueryContext(context.Context, string, ...any) (Rows, error) {
	return f.rows, nil
}

// Only a database that needs its rows wrapped pays for it.
func TestPlainWrapsRowsOnlyWhereNeeded(t *testing.T) {
	rows := &fakeRows{}

	for name, c := range map[string]struct {
		config Config
		wraps  bool
	}{
		"plain":       {Config{}, false},
		"late errors": {Config{LateErrors: true}, true},
		"GUIDs":       {Config{SwapsGUIDs: true}, true},
		"detailed":    {Config{Detailed: true}, true},
	} {
		got, err := Wrap(fakeExecutor{rows: rows}, c.config).QueryContext(t.Context(), "SELECT 1")
		require.NoError(t, err)

		_, wrapped := got.(*statementRows)
		require.Equal(t, c.wraps, wrapped, name)
	}
}

// Rows that cannot say their column types fail the scan rather than give a UUID
// in the wrong order.
func TestScanReportsMissingColumnTypes(t *testing.T) {
	closed := errors.New("rows closed")
	c := &Config{SwapsGUIDs: true}

	var id uuid.UUID

	require.ErrorIs(t, c.named(&fakeRows{columnsErr: closed}, "").Scan(&id), closed)
}

// Only a type that keeps the bytes as they come needs them put in order.
func TestCopiesGUID(t *testing.T) {
	for _, c := range []struct {
		dest any
		want bool
	}{
		{new(uuid.UUID), true},
		{new(*uuid.UUID), true},
		{new(sql.Null[uuid.UUID]), true},
		{new(uuid.NullUUID), true},
		{new(mssql.UniqueIdentifier), false},
		{new(*mssql.UniqueIdentifier), false},
		{new(sql.Null[mssql.UniqueIdentifier]), false},
		{new([]byte), false},
		{new(string), false},
		{new(any), false},
		{new([16]byte), false},
		{nil, false},
	} {
		require.Equal(t, c.want, copiesGUID(reflect.TypeOf(c.dest)), "%T", c.dest)
	}
}
