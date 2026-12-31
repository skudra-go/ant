// Package drivers checks the drivers that ant reads the errors of, next to those
// it is tested with. It is a module of its own so that ant's go.mod, which its
// users get, does not name them.
package drivers

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	_ "github.com/lib/pq"
	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Parent and Note break one constraint of each kind.
type Parent struct{ ID int64 }

// Note belongs to a Parent.
type Note struct {
	ID       int64
	ParentID int64
	Parent   *Parent
	Name     string `ant:"unique"`
	Score    int
}

// Configure gives the constraints names to compare with.
func (n *Note) Configure(b *ant.ModelBuilder[Note]) {
	b.Check("score_not_negative", "score >= 0")
}

// DB holds both.
type DB struct {
	ant.Context
	Parents ant.Table[Parent]
	Notes   ant.Table[Note]
}

// Every driver gives the same answer to the same failure, whatever shape its
// errors have.
func TestFailures(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		drivers := []string{target.Dialect.DriverName()}

		switch target.Name {
		case "postgres":
			drivers = append(drivers, "postgres")
		case "sqlite":
			drivers = append(drivers, "sqlite3")
		}

		for _, driver := range drivers {
			t.Run(driver, func(t *testing.T) { failures(t, target, driver) })
		}
	})
}

func open(t *testing.T, target testdb.Target, driver string) *sql.DB {
	t.Helper()

	dsn := target.DSN

	if driver == "sqlite3" {
		dsn = "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "ant.db")) +
			"?_pragma=foreign_keys(1)&_pragma=busy_timeout(50)&_txlock=immediate"
	}

	db, err := sql.Open(driver, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	return db
}

func failures(t *testing.T, target testdb.Target, driver string) {
	t.Helper()

	ctx := t.Context()

	// Detailed errors have the SQL after the driver's message, which must not get
	// into the name of a constraint or a column.
	db, err := ant.Wrap[DB](target.Dialect, open(t, target, driver), ant.WithDetailedErrors())
	require.NoError(t, err)

	require.NoError(t, db.EnsureCreated(ctx))
	t.Cleanup(func() { drop(t, db) })

	parent := &Parent{}
	require.NoError(t, db.Parents.Insert(ctx, parent))

	require.NoError(
		t,
		db.Notes.Insert(ctx, &Note{ParentID: parent.ID, Name: "first"}),
	)

	insert := func(parent, name, score string) string {
		return fmt.Sprintf(
			"INSERT INTO notes (parent_id, name, score) VALUES (%s, %s, %s)",
			parent,
			name,
			score,
		)
	}

	own := fmt.Sprint(parent.ID)

	for _, tc := range []struct {
		name  string
		sql   string
		state string
		kind  ant.ErrorKind
		match func(error) bool
	}{
		{"unique", insert(own, "'first'", "0"), "23505", ant.KindConflict, ant.IsUniqueViolation},
		{"foreign key", insert("999", "'b'", "0"), "23503", ant.KindConflict, ant.IsForeignKeyViolation},
		{"not null", insert(own, "NULL", "0"), "23502", ant.KindInvalid, ant.IsNotNullViolation},
		{"check", insert(own, "'c'", "-1"), "23514", ant.KindInvalid, ant.IsCheckViolation},
		{"missing table", "DELETE FROM missing", "42P01", ant.KindInternal, nil},
		{"syntax", "INSERT INTO", "", ant.KindInternal, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ant.Raw[int](db, tc.sql).Exec(ctx)
			require.Error(t, err)
			t.Logf("%T: %v", err, err)

			require.Equal(t, tc.kind, ant.KindOf(err))
			require.False(t, ant.IsRetryable(err))

			// Only some databases have a code for a syntax error.
			if tc.state != "" {
				require.Equal(t, tc.state, ant.SQLState(err))
			}

			if tc.match != nil {
				require.True(t, tc.match(err))
			}

			name, columns := ant.ConstraintName(err), ant.ConstraintColumns(err)

			switch {
			case tc.name == "check":
				require.Equal(t, "score_not_negative", name)
			case tc.name == "not null":
				require.Equal(t, []string{"name"}, columns)
			case tc.name == "unique" && target.Name == "sqlite":
				require.Equal(t, []string{"name"}, columns)
			case tc.name == "unique":
				require.Contains(t, name, "name")
			case tc.name == "foreign key" && target.Name != "sqlite":
				require.Contains(t, name, "parent")
			}
		})
	}

	t.Run("locked", func(t *testing.T) { locked(t, target, db) })
}

// locked asks for a row that another transaction holds, or on SQLite for the
// database, without waiting.
func locked(t *testing.T, target testdb.Target, db *DB) {
	t.Helper()

	ctx := t.Context()

	hold, err := ant.Begin(ctx, db)
	require.NoError(t, err)

	defer hold.Rollback()

	_, err = ant.Raw[int](hold, "UPDATE notes SET score = 1").Exec(ctx)
	require.NoError(t, err)

	conn, err := db.DB().Conn(ctx)
	require.NoError(t, err)

	defer conn.Close()

	set := map[string]string{
		"postgres":  "SET lock_timeout = '50ms'",
		"mysql":     "SET innodb_lock_wait_timeout = 1",
		"mariadb":   "SET innodb_lock_wait_timeout = 1",
		"sqlserver": "SET LOCK_TIMEOUT 50",
		"sqlite":    "PRAGMA busy_timeout = 50",
	}

	_, err = conn.ExecContext(ctx, set[target.Name])
	require.NoError(t, err)

	_, err = conn.ExecContext(ctx, "UPDATE notes SET score = 2")
	require.Error(t, err)
	t.Logf("%T: %v", err, err)
	require.Equal(t, ant.KindRetry, ant.KindOf(err))
}

func drop(t *testing.T, db *DB) {
	t.Helper()

	for _, table := range []string{"notes", "parents"} {
		_, err := ant.Raw[int](db, "DROP TABLE "+table).Exec(context.WithoutCancel(t.Context()))
		require.NoError(t, err)
	}
}

// lib/pq's lost connection is one too.
func TestALostConnection(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		for _, reset := range []bool{false, true} {
			db, err := ant.Wrap[DB](target.Dialect, target.Cut(t, "postgres", reset))
			require.NoError(t, err)

			_, err = ant.Raw[int](
				db,
				"SELECT 1 /* "+testdb.CutMarker+" */",
			).Exec(context.WithoutCancel(t.Context()))
			require.Error(t, err)
			t.Logf("%T: %v", err, err)
			require.Equal(t, ant.KindUnavailable, ant.KindOf(err))
		}
	})
}
