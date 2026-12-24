package querying

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

type phrase struct {
	ID    int64
	Text  string
	Maybe *string
	Bytes []byte
}

type phraseDB struct {
	ant.Context
	Phrases ant.Table[phrase]
}

var phrases = ant.Fields[phrase]()

func openPhrases(t *testing.T, target testdb.Target) *phraseDB {
	t.Helper()

	db, err := ant.Open[phraseDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.EnsureCreated(t.Context()))

	return db
}

// Length counts characters, not bytes, trailing spaces among them. The length of
// NULL is NULL (#646).
func TestConformanceLength(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openPhrases(t, target)
		ctx := t.Context()

		for text, want := range map[string]int{
			"":        0,
			"hello":   5,
			"héllo":   5,
			"日本":      2,
			"hello  ": 7,
			"  ":      2,
			" a b ":   5,
		} {
			p := &phrase{Text: text, Maybe: &text}
			require.NoError(t, db.Phrases.Insert(ctx, p))

			row := db.Phrases.Where(ant.Eq(&phrases.ID, p.ID))

			for name, length := range map[string]ant.Cond{
				"text":     ant.Length(&phrases.Text).Eq(want),
				"nullable": ant.Length(&phrases.Maybe).Eq(want),
			} {
				found, err := row.Where(length).Exists(ctx)
				require.NoError(t, err)
				require.True(t, found, "%s of %q", name, text)
			}
		}

		require.NoError(
			t,
			db.Phrases.Insert(ctx, &phrase{Text: "no maybe", Bytes: []byte("héllo")}),
		)

		n, err := db.Phrases.Where(ant.Length(&phrases.Maybe).Gte(0)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 7, n)

		n, err = db.Phrases.Where(ant.Length(&phrases.Bytes).Eq(6)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "a column of bytes counts bytes")
	})
}

// The longest text a column of a fixed size holds is counted whole.
func TestLengthOfAFullSQLServerColumn(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for column, size := range map[string]int{"NVARCHAR(4000)": 4000, "VARCHAR(8000)": 8000} {
			t.Run(column, func(t *testing.T) {
				_, err := target.DB.ExecContext(
					ctx,
					`DROP TABLE IF EXISTS phrases; CREATE TABLE phrases
					(id BIGINT IDENTITY PRIMARY KEY, text `+column+` NOT NULL, maybe NVARCHAR(10), bytes VARBINARY(10))`,
				)
				require.NoError(t, err)

				db, err := ant.Open[phraseDB](ctx, target.Dialect, target.DSN)
				require.NoError(t, err)

				defer func() { _ = db.Close() }()

				require.NoError(
					t,
					db.Phrases.Insert(ctx, &phrase{Text: strings.Repeat("a ", size/2)}),
				)

				found, err := db.Phrases.Where(ant.Length(&phrases.Text).Eq(size)).Exists(ctx)
				require.NoError(t, err)
				require.True(t, found)
			})
		}
	})
}
