package dialect_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/qb"
)

// PostgreSQL gets a cast on each result of a CASE that is all bound values, if
// it could not take the value as text. A column among them gives the type.
func TestRenderCaseOfBoundValues(t *testing.T) {
	render := func(then, other qb.Expr) *qb.Select {
		return &qb.Select{
			Columns: []qb.Selected{{
				Value: qb.Case{
					Whens: []qb.When{{If: qb.IsNull{Left: qb.Column{Name: "n"}}, Then: then}},
					Else:  other,
				},
			}},
		}
	}

	for _, c := range []struct {
		value any
		want  string
	}{
		{int64(1), "CAST($1 AS bigint)"},
		{int32(1), "CAST($1 AS integer)"},
		{true, "CAST($1 AS boolean)"},
		{1.5, "CAST($1 AS double precision)"},
		{time.Unix(0, 0), "CAST($1 AS timestamptz)"},
		{(*int64)(nil), "CAST($1 AS bigint)"},
		{sql.Null[int64]{V: 1, Valid: true}, "CAST($1 AS bigint)"},
		{sql.Null[int64]{}, "$1"},
		{(*sql.NullInt64)(nil), "$1"},
		{qb.Secret{V: 1}, "CAST($1 AS bigint)"},
		{"x", "$1"},
		{[]byte("x"), "$1"},
		{nil, "$1"},
	} {
		text, args, err := postgres.Dialect.Render(render(qb.Param{Value: c.value}, nil))
		require.NoError(t, err)
		require.Equal(t, `SELECT CASE WHEN "n" IS NULL THEN `+c.want+` END`, text)
		require.Len(t, args, 1)
	}

	// Anywhere but in what the statement returns, a time gets no type: a column
	// it meets there may have no time zone.
	at := qb.Param{Value: time.Unix(0, 0)}
	inner := render(at, nil).Columns[0].Value

	for _, e := range []qb.Expr{
		qb.Func{Name: "COALESCE", Args: []qb.Expr{inner}},
		qb.Subquery{Select: render(at, nil)},
	} {
		text, _, err := postgres.Dialect.Render(&qb.Select{Columns: []qb.Selected{{Value: e}}})
		require.NoError(t, err)
		require.NotContains(t, text, "CAST")
	}

	nested := render(at, qb.Case{Whens: inner.(qb.Case).Whens})
	text, _, err := postgres.Dialect.Render(nested)
	require.NoError(t, err)
	require.Contains(t, text, "ELSE CASE WHEN \"n\" IS NULL THEN CAST($2 AS timestamptz) END END")

	text, _, err = postgres.Dialect.Render(render(qb.Param{Value: 1}, qb.Column{Name: "m"}))
	require.NoError(t, err)
	require.Equal(t, `SELECT CASE WHEN "n" IS NULL THEN $1 ELSE "m" END`, text)

	text, _, err = sqlite.Dialect.Render(render(qb.Param{Value: 1}, qb.Param{Value: 2}))
	require.NoError(t, err)
	require.Equal(t, `SELECT CASE WHEN "n" IS NULL THEN ? ELSE ? END`, text)
}
