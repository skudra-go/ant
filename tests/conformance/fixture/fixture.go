// Package fixture holds the models and helpers that more than one section of
// tests/conformance shares. A model or helper that one section alone uses stays
// in that section's package.
//
// The conformance tests run on every database in ANT_TEST_DATABASES, and each
// covers something the dialects write differently. Where a database lacks a
// feature, the test asks for the error instead, because a clear refusal is part
// of what a dialect promises.
package fixture

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
)

// Has reports whether the database of target supports f.
func Has(
	target testdb.Target,
	f dialect.Feature,
) bool {
	return dialect.Supports(target.Dialect, f)
}

// Names returns the names of users, which may be User or *User values.
func Names[S ~[]E, E any](users S) []string {
	out := make([]string, 0, len(users))

	for _, u := range users {
		switch u := any(u).(type) {
		case *User:
			out = append(out, u.Name)
		case User:
			out = append(out, u.Name)
		}
	}

	return out
}

// Titles returns the titles of posts, in order.
func Titles(posts []Post) []string {
	out := make([]string, 0, len(posts))

	for _, p := range posts {
		out = append(out, p.Title)
	}

	return out
}

// CountRows reads through database/sql, independently of ant.
func CountRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()

	var n int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n))

	return n
}

// RowIDs returns the key of each row, read with id.
func RowIDs[S ~[]E, E any](rows S, id func(E) int64) []int64 {
	out := make([]int64, 0, len(rows))

	for _, r := range rows {
		out = append(out, id(r))
	}

	return out
}
