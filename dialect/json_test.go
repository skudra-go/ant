package dialect_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/qb"
)

// jsonWhere renders SELECT 1 FROM users WHERE c, and returns the condition.
func jsonWhere(t *testing.T, d dialect.Dialect, c qb.Cond) (string, []any) {
	t.Helper()

	users := &qb.TableRef{Name: "users"}

	text, args, err := d.Render(&qb.Select{
		Columns: []qb.Selected{{Value: qb.Fragment{SQL: "1"}}},
		From:    qb.Source{Table: users},
		Where:   []qb.Cond{c},
	})
	require.NoError(t, err)

	_, where, _ := strings.Cut(text, " WHERE ")

	return where, args
}

var jsonDialects = map[string]dialect.Dialect{
	"postgres":  postgres.Dialect,
	"mysql":     mysql.Dialect,
	"mariadb":   mysql.MariaDB,
	"sqlite":    sqlite.Dialect,
	"sqlserver": sqlserver.Dialect,
}

// A value inside a JSON document renders in each database's syntax, with its
// keys quoted and cast to its type, so it compares as its type (#521).
func TestRenderJSONValue(t *testing.T) {
	doc := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta"}
	city := qb.JSONValue{Doc: doc, Path: []string{"address", "city"}, As: qb.JSONText}
	age := qb.JSONValue{Doc: doc, Path: []string{"age"}, As: qb.JSONInteger}

	want := map[string]struct{ city, age string }{
		"postgres": {
			`("users"."meta" -> 'address' ->> 'city') = $1`,
			`CAST(("users"."meta" ->> 'age') AS bigint) > $1`,
		},
		"mysql": {
			"JSON_UNQUOTE(NULLIF(JSON_EXTRACT(`users`.`meta`, '$.\"address\".\"city\"'), CAST('null' AS JSON))) = ?",
			"JSON_VALUE(`users`.`meta`, '$.\"age\"' RETURNING SIGNED) > ?",
		},
		"mariadb": {
			"JSON_VALUE(`users`.`meta`, '$.\"address\".\"city\"') = ?",
			"CAST(JSON_VALUE(`users`.`meta`, '$.\"age\"') AS SIGNED) > ?",
		},
		"sqlite": {
			`json_extract("users"."meta", '$."address"."city"') = ?`,
			`json_extract("users"."meta", '$."age"') > ?`,
		},
		"sqlserver": {
			`JSON_VALUE(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."address"."city"') = @p1`,
			`CAST(JSON_VALUE(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."age"') AS bigint) > @p1`,
		},
	}

	for name, d := range jsonDialects {
		t.Run(name, func(t *testing.T) {
			got, _ := jsonWhere(
				t,
				d,
				qb.Compare{Left: city, Op: qb.OpEq, Right: qb.Param{Value: "Riga"}},
			)
			require.Equal(t, want[name].city, got)

			got, _ = jsonWhere(t, d, qb.Compare{Left: age, Op: qb.OpGt, Right: qb.Param{Value: 3}})
			require.Equal(t, want[name].age, got)
		})
	}
}

// A key is quoted in the statement, never spliced in as it is: a quote is
// doubled, a double quote and a backslash are escaped in a JSON path, and on
// MySQL and MariaDB, whose literals read a backslash by sql_mode, a path with
// one is bound instead.
func TestRenderJSONKeys(t *testing.T) {
	doc := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta"}
	odd := qb.IsNull{Left: qb.JSONValue{Doc: doc, Path: []string{`it's "a.b"`}, As: qb.JSONText}}
	slash := qb.IsNull{Left: qb.JSONValue{Doc: doc, Path: []string{`a\b`}, As: qb.JSONText}}

	want := map[string]struct {
		odd, slash string
		oddArgs    []any
		args       []any
	}{
		"postgres": {
			`("users"."meta" ->> 'it''s "a.b"') IS NULL`,
			`("users"."meta" ->> 'a\b') IS NULL`,
			nil,
			nil,
		},
		"mysql": {
			"JSON_UNQUOTE(NULLIF(JSON_EXTRACT(`users`.`meta`, ?), CAST('null' AS JSON))) IS NULL",
			"JSON_UNQUOTE(NULLIF(JSON_EXTRACT(`users`.`meta`, ?), CAST('null' AS JSON))) IS NULL",
			[]any{`$."it's \"a.b\""`},
			[]any{`$."a\\b"`},
		},
		"sqlite": {
			`json_extract("users"."meta", '$."it''s \"a.b\""') IS NULL`,
			`json_extract("users"."meta", '$."a\\b"') IS NULL`,
			nil,
			nil,
		},
		"sqlserver": {
			`JSON_VALUE(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."it''s \"a.b\""') IS NULL`,
			`JSON_VALUE(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."a\\b"') IS NULL`,
			nil,
			nil,
		},
	}

	for name, w := range want {
		t.Run(name, func(t *testing.T) {
			got, args := jsonWhere(t, jsonDialects[name], odd)
			require.Equal(t, w.odd, got)
			require.Equal(t, w.oddArgs, args)

			got, args = jsonWhere(t, jsonDialects[name], slash)
			require.Equal(t, w.slash, got)
			require.Equal(t, w.args, args)
		})
	}
}

// On SQLite a time inside a document and the time it is compared with are both
// put in one text form in UTC, which compares as time; a bound time is given in
// a form strftime reads.
func TestRenderJSONTimeOnSQLite(t *testing.T) {
	doc := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta"}
	at := qb.JSONValue{Doc: doc, Path: []string{"at"}, As: qb.JSONTime}
	when := time.Date(2026, 1, 2, 15, 4, 5, 0, time.FixedZone("", 3*60*60))

	got, args := jsonWhere(
		t,
		sqlite.Dialect,
		qb.Compare{Left: at, Op: qb.OpGt, Right: qb.Param{Value: when}},
	)
	require.Equal(
		t,
		`strftime('%Y-%m-%d %H:%M:%f', json_extract("users"."meta", '$."at"')) > strftime('%Y-%m-%d %H:%M:%f', ?)`,
		got,
	)

	require.Equal(t, []any{"2026-01-02 12:04:05+00:00"}, args)
}

// Containment is spelled out on SQLite and SQL Server, which have no such
// function, with what it compares with bound, as a secret when the document
// holds one.
func TestRenderJSONContains(t *testing.T) {
	doc := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta"}
	c := qb.JSONContains{
		Doc:       doc,
		Path:      []string{"tags"},
		Text:      `["go"]`,
		Value:     []any{"go"},
		Sensitive: true,
	}

	want := map[string]string{
		"postgres":  `(("users"."meta" -> 'tags') @> CAST($1 AS jsonb))`,
		"mysql":     "JSON_CONTAINS(`users`.`meta`, ?, '$.\"tags\"') = 1",
		"sqlite":    `(json_type("users"."meta", '$."tags"') = 'array' AND EXISTS (SELECT 1 FROM json_each("users"."meta", '$."tags"') AS ant_json1 WHERE (json_type("users"."meta", ant_json1.fullkey) = 'text' AND json_extract("users"."meta", ant_json1.fullkey) = ?)))`,
		"sqlserver": `(LEFT(LTRIM(CAST(JSON_QUERY(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."tags"') AS nvarchar(max))), 1) = '[' AND EXISTS (SELECT 1 FROM OPENJSON(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."tags"') AS ant_json1 WHERE (ant_json1.[type] = 1 AND ant_json1.[value] = @p1)))`,
	}

	for name, sql := range want {
		t.Run(name, func(t *testing.T) {
			got, args := jsonWhere(t, jsonDialects[name], c)
			require.Equal(t, sql, got)
			require.Len(t, args, 1)
			require.IsType(t, qb.Secret{}, args[0])
		})
	}
}

// On SQL Server JSONHasKey, which JSONHas renders as, and JSONLength tell an
// object from an array by the text of JSON_QUERY, cast so that a json column's
// works too (#680).
func TestRenderJSONHasKeyAndLengthOnSQLServer(t *testing.T) {
	doc := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta"}

	got, _ := jsonWhere(t, sqlserver.Dialect, qb.JSONHasKey{Doc: doc, Key: "nick"})
	require.Equal(
		t,
		`(LEFT(LTRIM(CAST(JSON_QUERY(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$') AS nvarchar(max))), 1) = '{' AND EXISTS (SELECT 1 FROM OPENJSON(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$') AS ant_json WHERE ant_json.[key] = N'nick'))`,
		got,
	)

	got, _ = jsonWhere(t, sqlserver.Dialect, qb.Compare{
		Left:  qb.JSONLength{Doc: doc, Path: []string{"tags"}},
		Op:    qb.OpEq,
		Right: qb.Param{Value: 2},
	})
	require.Equal(
		t,
		`CASE WHEN LEFT(LTRIM(CAST(JSON_QUERY(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."tags"') AS nvarchar(max))), 1) = '[' THEN (SELECT COUNT(*) FROM OPENJSON(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."tags"')) END = @p1`,
		got,
	)
}

// A place inside an array is reached on SQL Server by a path made of OPENJSON's
// key, whose own collation conflicts with the document's when both meet in one
// function, so the key takes the database's.
func TestRenderJSONContainsInsideAnArrayOnSQLServer(t *testing.T) {
	got, _ := jsonWhere(t, jsonDialects["sqlserver"], qb.JSONContains{
		Doc:   qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta"},
		Text:  `[{"b": ["x"]}]`,
		Value: []any{map[string]any{"b": []any{"x"}}},
	})

	require.Contains(t, got, "ant_json1.[key] COLLATE DATABASE_DEFAULT, ']'")
	require.NotContains(t, got, ".[key], ")
}

// An unsigned integer is read as a type that holds every uint64, and one past
// the largest int64, which database/sql binds on no driver of SQLite or SQL
// Server, is bound as the value each compares it with; a time on MySQL and
// MariaDB is bound as text in UTC, so the zero time is not 0000-00-00 (#521).
func TestRenderJSONUnsignedAndTimeOperands(t *testing.T) {
	doc := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta"}
	big := qb.JSONValue{Doc: doc, Path: []string{"big"}, As: qb.JSONUnsigned}
	at := qb.JSONValue{Doc: doc, Path: []string{"at"}, As: qb.JSONTime}
	huge := uint64(1 << 63)

	want := map[string]struct {
		sql string
		arg any
	}{
		"postgres": {`CAST(("users"."meta" ->> 'big') AS numeric) = $1`, huge},
		"mysql":    {"JSON_VALUE(`users`.`meta`, '$.\"big\"' RETURNING UNSIGNED) = ?", huge},
		"mariadb":  {"CAST(JSON_VALUE(`users`.`meta`, '$.\"big\"') AS UNSIGNED) = ?", huge},
		"sqlite":   {`json_extract("users"."meta", '$."big"') = ?`, float64(huge)},
		"sqlserver": {
			`CAST(JSON_VALUE(CASE WHEN DATALENGTH([users].[meta]) > 8 OR ISJSON([users].[meta]) = 1 THEN [users].[meta] END, N'$."big"') AS decimal(20, 0)) = @p1`,
			"9223372036854775808",
		},
	}

	for name, w := range want {
		t.Run(name, func(t *testing.T) {
			got, args := jsonWhere(
				t,
				jsonDialects[name],
				qb.Compare{Left: big, Op: qb.OpEq, Right: qb.Param{Value: &huge}},
			)
			require.Equal(t, w.sql, got)
			require.Len(t, args, 1)

			if p, ok := args[0].(*uint64); ok {
				require.Equal(t, w.arg, *p)
			} else {
				require.Equal(t, w.arg, args[0])
			}
		})
	}

	for _, name := range []string{"mysql", "mariadb"} {
		_, args := jsonWhere(
			t,
			jsonDialects[name],
			qb.Compare{Left: at, Op: qb.OpEq, Right: qb.Param{Value: qb.Secret{V: time.Time{}}}},
		)
		require.Equal(t, []any{qb.Secret{V: "0001-01-01 00:00:00"}}, args, name)
	}
}

// MySQL compares a JSON column with a document, not with the text of one, which
// it takes for a JSON string (#545). LIKE reads the column as text, and the
// other databases compare what they store.
func TestRenderJSONColumnCondition(t *testing.T) {
	meta := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "meta", JSON: true}
	id := qb.Column{Table: &qb.TableRef{Name: "users"}, Name: "id"}
	doc := qb.Param{Value: "{}"}

	for want, c := range map[string]qb.Cond{
		"`users`.`meta` = CAST(? AS JSON)": qb.Compare{
			Left:  meta,
			Op:    qb.OpEq,
			Right: doc,
		},
		"`users`.`meta` = `users`.`meta`": qb.Compare{
			Left:  meta,
			Op:    qb.OpEq,
			Right: meta,
		},
		"`users`.`meta` LIKE ?": qb.Compare{
			Left:  meta,
			Op:    qb.OpLike,
			Right: doc,
		},
		"`users`.`meta` IN (CAST(? AS JSON), CAST(? AS JSON))": qb.In{
			Left:   meta,
			Values: []qb.Expr{doc, &qb.Param{Value: "[]"}},
		},
		"(`users`.`id`, `users`.`meta`) IN ((?, CAST(? AS JSON)))": qb.In{
			Left:   qb.Row{Values: []qb.Expr{id, meta}},
			Values: []qb.Expr{qb.Row{Values: []qb.Expr{qb.Param{Value: 1}, doc}}},
		},
		"`users`.`id` = ?": qb.Compare{Left: id, Op: qb.OpEq, Right: doc},
	} {
		got, _ := jsonWhere(t, mysql.Dialect, c)
		require.Equal(t, want, got)

		got, _ = jsonWhere(t, mysql.MariaDB, c)
		require.NotContains(t, got, "CAST")
	}
}
