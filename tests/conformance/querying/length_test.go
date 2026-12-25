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
	Code  string
}

func (phrase) Configure(b *ant.ModelBuilder[phrase]) { b.Column(&phrases.Code).Fixed(10) }

type phraseDB struct {
	ant.Context
	Phrases ant.Table[phrase]
}

var phrases = ant.Fields[phrase]()

// codeLength is built before Configure runs, and still knows its column is fixed.
var codeLength = ant.Length(&phrases.Code)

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

		for _, code := range []string{"ab", "hé"} {
			p := &phrase{Code: code}
			require.NoError(t, db.Phrases.Insert(ctx, p))

			row := db.Phrases.Where(ant.Eq(&phrases.ID, p.ID))

			for name, length := range map[string]ant.Expr[int]{
				"built in the query":     ant.Length(&phrases.Code),
				"built at package level": codeLength,
			} {
				found, err := row.Where(length.Eq(2)).Exists(ctx)
				require.NoError(t, err)
				require.True(t, found, "%q without its padding, %s", code, name)
			}
		}

		n, err = db.Phrases.Where(ant.Length(&phrases.Bytes).Eq(6)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n, "a column of bytes counts bytes")
	})
}

// A Filter on Length is kept: the length of a row that does not meet it is NULL.
// PostgreSQL and SQLite take a FILTER for aggregates only, and refuse it (#646).
func TestLengthKeepsItsFilter(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openPhrases(t, target)
		ctx := t.Context()
		require.NoError(t, db.Phrases.Insert(ctx, &phrase{Text: "héllo "}))

		length := func(id int64) ant.Expr[int] {
			return ant.Length(&phrases.Text).Filter(ant.Gt(&phrases.ID, id))
		}

		met, err := db.Phrases.Where(length(0).Eq(6)).Count(ctx)

		if target.Name == "postgres" || target.Name == "sqlite" {
			require.Error(t, err)

			return
		}

		require.NoError(t, err)
		require.EqualValues(t, 1, met)

		counted, err := db.Phrases.Where(length(1000).Gte(0)).Count(ctx)
		require.NoError(t, err)
		require.Zero(t, counted)
	})
}

// Length is not a window function, and an Over on it is refused, not left out (#646).
func TestLengthDoesNotDropAWindow(t *testing.T) {
	type size struct{ Length int }

	sizes := ant.Fields[size]()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db := openPhrases(t, target)
		ctx := t.Context()
		require.NoError(t, db.Phrases.Insert(ctx, &phrase{Text: "hello"}))

		length := ant.Length(&phrases.Text)

		rows, err := ant.Project[size](
			db.Phrases.Limit(1),
			ant.IntoExpr(&sizes.Length, length),
		).All(ctx)
		require.NoError(t, err)
		require.Equal(t, 5, rows[0].Length)

		_, err = ant.Project[size](
			db.Phrases.Limit(1),
			ant.IntoExpr(&sizes.Length, length.Over(ant.PartitionBy(&phrases.ID))),
		).All(ctx)
		require.Error(t, err)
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
					(id BIGINT IDENTITY PRIMARY KEY, text `+column+` NOT NULL, maybe NVARCHAR(10), bytes VARBINARY(10), code NCHAR(10) NOT NULL)`,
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
