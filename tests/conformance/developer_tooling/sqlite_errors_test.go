//go:build cgo

package developer_tooling

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	_ "github.com/skudra-go/ant/dialect/sqlite"
)

func TestSQLiteDriverErrors(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	db, err := sql.Open(
		"sqlite3",
		filepath.Join(t.TempDir(), "test.db")+"?_foreign_keys=on&_busy_timeout=0&_txlock=immediate",
	)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	_, err = db.ExecContext(ctx, `
		CREATE TABLE parents (id INTEGER PRIMARY KEY);
		CREATE TABLE children (
			id INTEGER PRIMARY KEY,
			parent_id INTEGER NOT NULL REFERENCES parents (id),
			name TEXT NOT NULL UNIQUE,
			score INTEGER CHECK (score >= 0)
		);
		INSERT INTO parents VALUES (1);
		INSERT INTO children VALUES (1, 1, 'first', 0);
	`)
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		sql   string
		state string
		kind  ant.ErrorKind
		match func(error) bool
	}{
		{"primary key", "INSERT INTO parents VALUES (1)", "23505", ant.KindConflict, ant.IsUniqueViolation},
		{"unique", "INSERT INTO children VALUES (2, 1, 'first', 0)", "23505", ant.KindConflict, ant.IsUniqueViolation},
		{"foreign key", "INSERT INTO children VALUES (2, 9, 'next', 0)", "23503", ant.KindConflict, ant.IsForeignKeyViolation},
		{"not null", "INSERT INTO children VALUES (2, 1, NULL, 0)", "23502", ant.KindInvalid, ant.IsNotNullViolation},
		{"check", "INSERT INTO children VALUES (2, 1, 'next', -1)", "23514", ant.KindInvalid, ant.IsCheckViolation},
		{"missing table", "INSERT INTO missing VALUES (1)", "42P01", ant.KindInternal, nil},
		{"syntax error", "INSERT INTO", "", ant.KindInternal, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.ExecContext(t.Context(), tc.sql)
			require.Error(t, err)

			err = fmt.Errorf(
				"executing statement: %w",
				errors.Join(errors.New("query failed"), err),
			)

			require.Equal(t, tc.state, ant.SQLState(err))
			require.Equal(t, tc.kind, ant.KindOf(err))

			if tc.match != nil {
				require.True(t, tc.match(err))
			}
		})
	}

	t.Run("busy", func(t *testing.T) {
		ctx := t.Context()
		conn, err := db.Conn(ctx)
		require.NoError(t, err)

		defer conn.Close()

		tx, err := conn.BeginTx(ctx, nil)
		require.NoError(t, err)

		defer tx.Rollback()

		_, err = db.ExecContext(ctx, "INSERT INTO parents VALUES (2)")
		require.Error(t, err)
		require.Equal(t, "40001", ant.SQLState(err))
		require.Equal(t, ant.KindRetry, ant.KindOf(err))
		require.True(t, ant.IsRetryable(err))
	})
}
