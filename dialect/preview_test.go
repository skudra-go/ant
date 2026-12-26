package dialect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/qb"
)

func TestPreviewSQL(t *testing.T) {
	tests := []struct {
		name, query, want string
		d                 dialect.Dialect
		literals          []any
		hidden            bool
	}{
		{
			name:     "numbered, repeated, out of order",
			d:        postgres.Dialect,
			query:    `SELECT $10, '{}'? $1, $10, $2,$3,$4,$5,$6,$7,$8,$9, $q$ $1 $q$, "$2" /* $9 */ WHERE a$3 = a$3`,
			want:     `SELECT 10, '{}'? 'a', 10, $2,$3,$4,$5,$6,$7,$8,$9, $q$ $1 $q$, "$2" /* $9 */ WHERE a$3 = a$3`,
			literals: []any{"'a'", "", "", "", "", "", "", "", "", "10"},
			hidden:   true,
		},
		{
			name:     "unsupported value",
			d:        postgres.Dialect,
			query:    `SELECT $2, $1, $2`,
			want:     `SELECT 'b', $1, 'b'`,
			literals: []any{"", "'b'"},
			hidden:   true,
		},
		{
			name:     "out of range",
			d:        postgres.Dialect,
			query:    `SELECT $1, $2`,
			want:     `SELECT $1, $2`,
			literals: []any{"1"},
			hidden:   true,
		},
		{
			name:     "negative value after a minus sign",
			d:        postgres.Dialect,
			query:    `SELECT 10-$1`,
			want:     `SELECT 10-(-2)`,
			literals: []any{"-2"},
		},
		{
			name:     "sqlserver identifiers",
			d:        sqlserver.Dialect,
			query:    `SELECT @p2, [@p1]],text], @p1, @@ROWCOUNT, @p22other`,
			want:     `SELECT N'b', [@p1]],text], 1, @@ROWCOUNT, @p22other`,
			literals: []any{"1", "N'b'"},
		},
		{
			name:     "mysql quoted text and backslashes",
			d:        mysql.Dialect,
			query:    "SELECT '\\'?', `?`, ?, ? # ?",
			want:     "SELECT '\\'?', `?`, '?', 2 # ?",
			literals: []any{"'?'", "2"},
		},
		{
			name:     "sqlite comments and string",
			d:        sqlite.Dialect,
			query:    "SELECT '?', ?, -- ?\n ?",
			want:     "SELECT '?', 'a', [redacted]",
			literals: []any{"'a'", qb.Secret{V: "secret"}},
			hidden:   true,
		},
		{
			name:     "sqlite native numeric mark",
			d:        sqlite.Dialect,
			query:    `SELECT ?1, ?`,
			want:     `SELECT ?1, ?`,
			literals: []any{"'a'", "'b'"},
			hidden:   true,
		},
		{
			name:     "line comment before a write condition",
			d:        sqlite.Dialect,
			query:    "UPDATE users SET active = 0 -- disable account\nWHERE id = ?",
			want:     "UPDATE users SET active = 0 WHERE id = 7",
			literals: []any{"7"},
		},
		{
			name:     "mysql hash comment before a write condition",
			d:        mysql.Dialect,
			query:    "UPDATE users SET active = 0 # disable account\nWHERE id = ?",
			want:     "UPDATE users SET active = 0 WHERE id = 7",
			literals: []any{"7"},
		},
		{
			name:  "bare carriage return inside a postgres line comment",
			d:     postgres.Dialect,
			query: "UPDATE users SET active = false -- note\rWHERE id = 7\n",
			want:  `-- escaped SQL: "UPDATE users SET active = false -- note\rWHERE id = 7\n"`,
		},
		{
			name:  "windows line ending after a comment",
			d:     postgres.Dialect,
			query: "UPDATE users SET active = false -- note\r\nWHERE id = 7",
			want:  "UPDATE users SET active = false WHERE id = 7",
		},
		{
			name:  "folding keeps spaces inside a string",
			d:     postgres.Dialect,
			query: "SELECT  'keep   these'\n  AS value",
			want:  "SELECT 'keep   these' AS value",
		},
		{
			name:  "folding leaves quoted names, dollar quotes and comments intact",
			d:     postgres.Dialect,
			query: `SELECT  "two  spaces",  $q$also  two$q$  /* keep  me */  -- me  too`,
			want:  `SELECT "two  spaces", $q$also  two$q$ /* keep  me */ -- me  too`,
		},
		{
			name:  "string with a line break is not executable",
			d:     postgres.Dialect,
			query: "SELECT 'first\nsecond'",
			want:  `-- escaped SQL: "SELECT 'first\nsecond'"`,
		},
		{
			name:  "postgres concatenates adjacent literals separated by a newline",
			d:     postgres.Dialect,
			query: "SELECT 'first'\n'second'",
			want:  `-- escaped SQL: "SELECT 'first'\n'second'"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := dialect.PreviewSQL(tt.d, tt.query, tt.literals, func(v any) (string, bool) {
				text := v.(string)

				return text, text != ""
			})
			require.Equal(t, dialect.SQLPreview{Text: tt.want, HidesArguments: tt.hidden}, got)
		})
	}
}
