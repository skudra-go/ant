package dialect

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/skudra-go/ant/qb"
)

// Reading inside JSON documents, in each database's syntax. A path is a list of
// object keys. PostgreSQL takes each key as a text literal after -> or ->>; the
// others take one path, $."a"."b", with every key in double quotes, so a key
// with a dot, a space, a quote or a non-ASCII letter stays one key. Keys come
// from json tags or from the program, never from a request, but they are
// quoted all the same: a key is never written into the statement unquoted
// (decision 217).

// jsonPathText is keys as a JSON path, $."a"."b".
func jsonPathText(keys []string) string {
	var b strings.Builder

	b.WriteByte('$')

	for _, k := range keys {
		b.WriteString(jsonMember(k))
	}

	return b.String()
}

// jsonMember is one key as a step of a JSON path, ."k", with a backslash and
// a double quote escaped.
func jsonMember(key string) string {
	return `."` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(key) + `"`
}

// jsonText writes s as a string literal, or binds it where a literal could not
// hold it as it is: a NUL byte, or a backslash on MySQL and MariaDB, where its
// meaning hangs on the session's sql_mode. A literal keeps the expression the
// same text in every statement, so an expression index on it serves a query.
func (r *renderer) jsonText(s string) {
	mysql := r.s.JSON == JSONMySQL || r.s.JSON == JSONMariaDB

	if strings.ContainsRune(s, 0) || mysql && strings.Contains(s, `\`) {
		r.bind(s)

		return
	}

	if r.s.JSON == JSONSQLServer {
		r.write("N")
	}

	r.write("'")
	r.write(strings.ReplaceAll(s, "'", "''"))
	r.write("'")
}

// jsonPath writes keys as a JSON path literal.
func (r *renderer) jsonPath(keys []string) { r.jsonText(jsonPathText(keys)) }

// pgJSON writes doc followed by keys as -> steps, the last as ->> when text is
// set. With no keys, text reads the whole document as text, with #>> '{}'.
func (r *renderer) pgJSON(doc qb.Expr, keys []string, text bool) {
	r.write("(")
	r.expr(doc)

	switch {
	case len(keys) == 0 && text:
		r.write(" #>> '{}'")
	default:
		for i, k := range keys {
			if text && i == len(keys)-1 {
				r.write(" ->> ")
			} else {
				r.write(" -> ")
			}

			r.jsonText(k)
		}
	}

	r.write(")")
}

// call writes name(doc, path) and anything after, as JSON_EXTRACT(doc, '$.a').
func (r *renderer) jsonCall(name string, doc qb.Expr, keys []string, after string) {
	r.write(name)
	r.write("(")
	r.jsonDoc(doc)
	r.write(", ")
	r.jsonPath(keys)
	r.write(after)
	r.write(")")
}

// jsonDoc writes the document a JSON function reads. SQL Server's functions fail on
// one that is not an object or an array, such as the null an empty pointer, map or
// slice is stored as, so there it is read as NULL (#635). ISJSON tells, but parses
// the document a second time, so it is asked only of one as short as null is: 8
// bytes in nvarchar. Comparing with N'null' would not do for a column of SQL Server
// 2025's json type, which compares with nothing.
func (r *renderer) jsonDoc(doc qb.Expr) {
	if r.s.JSON != JSONSQLServer {
		r.expr(doc)

		return
	}

	r.write("CASE WHEN DATALENGTH(")
	r.expr(doc)
	r.write(") > 8 OR ISJSON(")
	r.expr(doc)
	r.write(") = 1 THEN ")
	r.expr(doc)
	r.write(" END")
}

// jsonValue writes the value at a path inside a document, cast to its type. A
// JSON null and a missing key are both NULL.
func (r *renderer) jsonValue(v qb.JSONValue) {
	switch r.s.JSON {
	case JSONMySQL:
		r.mysqlJSONValue(v)
	case JSONMariaDB:
		r.mariaJSONValue(v)
	case JSONSQLite:
		r.sqliteJSONValue(v)
	case JSONSQLServer:
		r.mssqlJSONValue(v)
	default:
		r.pgJSONValue(v)
	}
}

func (r *renderer) pgJSONValue(v qb.JSONValue) {
	types := map[qb.JSONType]string{
		qb.JSONInteger:  "bigint",
		qb.JSONUnsigned: "numeric",
		qb.JSONFloat:    "double precision",
		qb.JSONBool:     "boolean",
		qb.JSONTime:     "timestamptz",
	}

	cast, ok := types[v.As]
	if !ok {
		r.pgJSON(v.Doc, v.Path, true)

		return
	}

	r.write("CAST(")
	r.pgJSON(v.Doc, v.Path, true)
	r.write(" AS " + cast + ")")
}

// mysqlJSONText writes the value as text, with a JSON null as NULL, where
// JSON_UNQUOTE alone gives the text null.
func (r *renderer) mysqlJSONText(v qb.JSONValue) {
	r.write("JSON_UNQUOTE(NULLIF(")
	r.jsonCall("JSON_EXTRACT", v.Doc, v.Path, "")
	r.write(", CAST('null' AS JSON)))")
}

func (r *renderer) mysqlJSONValue(v qb.JSONValue) {
	switch v.As {
	case qb.JSONInteger, qb.JSONBool:
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, " RETURNING SIGNED")
	case qb.JSONUnsigned:
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, " RETURNING UNSIGNED")
	case qb.JSONFloat:
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, " RETURNING DOUBLE")
	case qb.JSONTime:
		r.mysqlUTC(func() { r.mysqlJSONText(v) })
	default:
		r.mysqlJSONText(v)
	}
}

func (r *renderer) mariaJSONValue(v qb.JSONValue) {
	switch v.As {
	case qb.JSONInteger, qb.JSONBool:
		r.write("CAST(")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" AS SIGNED)")
	case qb.JSONUnsigned:
		r.write("CAST(")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" AS UNSIGNED)")
	case qb.JSONFloat:
		r.write("CAST(")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" AS DOUBLE)")
	case qb.JSONTime:
		r.mysqlUTC(func() { r.jsonCall("JSON_VALUE", v.Doc, v.Path, "") })
	case qb.JSONDocument:
		// JSON_VALUE reads only a scalar; JSON_EXTRACT writes a JSON null as
		// the text null, and a string "null" with its quotes.
		r.write("CASE WHEN JSON_TYPE(")
		r.jsonCall("JSON_EXTRACT", v.Doc, v.Path, "")
		r.write(") <> 'NULL' THEN ")
		r.jsonCall("JSON_EXTRACT", v.Doc, v.Path, "")
		r.write(" END")
	case qb.JSONScalarText:
		// JSON_VALUE reads true as 1. NULLIF(..., 'null') would also take a
		// string "null" for a JSON null, so the type decides.
		r.write("CASE WHEN JSON_TYPE(")
		r.jsonCall("JSON_EXTRACT", v.Doc, v.Path, "")
		r.write(") <> 'NULL' THEN JSON_UNQUOTE(")
		r.jsonCall("JSON_EXTRACT", v.Doc, v.Path, "")
		r.write(") END")
	default:
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
	}
}

// mysqlUTC writes an RFC 3339 time, as encoding/json writes one, as a DATETIME
// in UTC. MariaDB's CAST drops the offset, and MySQL's moves the time to the
// session's zone, so the offset is cut off and applied with CONVERT_TZ, which
// takes a numeric offset without the time zone tables.
func (r *renderer) mysqlUTC(text func()) {
	r.write("CONVERT_TZ(CAST(LEFT(")
	text()
	r.write(", CHAR_LENGTH(")
	text()
	r.write(") - IF(RIGHT(")
	text()
	r.write(", 1) = 'Z', 1, 6)) AS DATETIME(6)), IF(RIGHT(")
	text()
	r.write(", 1) = 'Z', '+00:00', RIGHT(")
	text()
	r.write(", 6)), '+00:00')")
}

// sqliteTimeFormat is the text SQLite writes a time in UTC as, to the
// millisecond. Both sides of a comparison are put in it, so that text compares
// as time.
const sqliteTimeFormat = "'%Y-%m-%d %H:%M:%f'"

func (r *renderer) sqliteJSONValue(v qb.JSONValue) {
	// json_extract gives an integer, a real or text as each is, and true and
	// false as 1 and 0, which compare as they are.
	if v.As == qb.JSONTime {
		r.write("strftime(" + sqliteTimeFormat + ", ")
		r.jsonCall("json_extract", v.Doc, v.Path, "")
		r.write(")")

		return
	}

	if v.As == qb.JSONScalarText {
		// json_extract reads a number as a number, and true as 1.
		r.write("CASE ")
		r.jsonCall("json_type", v.Doc, v.Path, "")
		r.write(" WHEN 'true' THEN 'true' WHEN 'false' THEN 'false' ELSE CAST(")
		r.jsonCall("json_extract", v.Doc, v.Path, "")
		r.write(" AS TEXT) END")

		return
	}

	r.jsonCall("json_extract", v.Doc, v.Path, "")
}

// jsonOperand returns how a value compared with e is to be written, when e is
// a JSON column or a value read from a JSON document, and its database needs it:
// nil otherwise.
func (r *renderer) jsonOperand(e qb.Expr) func(qb.Expr) qb.Expr {
	if c, ok := e.(qb.Column); ok && c.JSON && r.s.JSON == JSONMySQL {
		return asJSON
	}

	if row, ok := e.(qb.Row); ok && r.s.JSON == JSONMySQL {
		return rowAsJSON(row)
	}

	v, ok := e.(qb.JSONValue)
	if !ok {
		return nil
	}

	mysql := r.s.JSON == JSONMySQL || r.s.JSON == JSONMariaDB

	switch {
	case v.As == qb.JSONTime && r.s.JSON == JSONSQLite:
		return sqliteTimeOf
	case v.As == qb.JSONTime && mysql:
		return boundAs(mysqlTimeText)
	case v.As == qb.JSONUnsigned && r.s.JSON == JSONSQLite:
		return boundAs(unsignedAs(func(u uint64) any { return float64(u) }))
	case v.As == qb.JSONUnsigned && r.s.JSON == JSONSQLServer:
		return boundAs(unsignedAs(func(u uint64) any { return strconv.FormatUint(u, 10) }))
	}

	return nil
}

// rowAsJSON is asJSON for the values of a row compared with left, beside each
// column of left that holds JSON, and nil if none does.
func rowAsJSON(left qb.Row) func(qb.Expr) qb.Expr {
	holds := func(e qb.Expr) bool {
		c, ok := e.(qb.Column)

		return ok && c.JSON
	}

	if !slices.ContainsFunc(left.Values, holds) {
		return nil
	}

	return func(e qb.Expr) qb.Expr {
		row, ok := e.(qb.Row)
		if !ok || len(row.Values) != len(left.Values) {
			return e
		}

		out := qb.Row{Values: slices.Clone(row.Values)}

		for i, column := range left.Values {
			if holds(column) {
				out.Values[i] = asJSON(out.Values[i])
			}
		}

		return out
	}
}

// asJSON writes a bound value as the JSON document it is the text of. MySQL
// takes plain text beside a JSON column for a JSON string, which equals no
// object or array, so a condition on one matched nothing (#545).
func asJSON(e qb.Expr) qb.Expr {
	if _, ok := qb.ParamOf(e); ok {
		return qb.Cast{Value: e, Type: "JSON"}
	}

	return e
}

// boundAs returns what writes a bound value as f gives it, a secret one kept
// secret.
func boundAs(f func(any) any) func(qb.Expr) qb.Expr {
	var each func(any) any

	each = func(v any) any {
		if s, ok := v.(qb.Secret); ok {
			return qb.Secret{V: each(s.V)}
		}

		return f(v)
	}

	return func(e qb.Expr) qb.Expr {
		if p, ok := qb.ParamOf(e); ok {
			return qb.Param{Value: each(p.Value)}
		}

		return e
	}
}

// mysqlTimeText is v as DATETIME text in UTC, if v is a time. The driver
// writes the zero time as 0000-00-00, which matches no time a document holds,
// where encoding/json writes 0001-01-01.
func mysqlTimeText(v any) any {
	const layout = "2006-01-02 15:04:05.999999"

	switch t := v.(type) {
	case time.Time:
		return t.UTC().Format(layout)
	case *time.Time:
		if t != nil {
			return t.UTC().Format(layout)
		}
	}

	return v
}

// unsignedAs returns what writes an unsigned integer past the largest int64 as
// f gives it: database/sql binds none such, and SQLite reads one from a
// document as a real, SQL Server compares it with a decimal.
func unsignedAs(f func(uint64) any) func(any) any {
	return func(v any) any {
		rv := reflect.ValueOf(v)

		for rv.Kind() == reflect.Pointer && !rv.IsNil() {
			rv = rv.Elem()
		}

		switch rv.Kind() {
		case reflect.Uint, reflect.Uint64, reflect.Uintptr:
			if u := rv.Uint(); u > math.MaxInt64 {
				return f(u)
			}
		}

		return v
	}
}

// sqliteTimeOf is e in sqliteTimeFormat. A bound time is written as text
// strftime reads, in UTC: the driver's own text for a time is time.String's,
// which it does not.
func sqliteTimeOf(e qb.Expr) qb.Expr {
	if p, ok := qb.ParamOf(e); ok {
		e = qb.Param{Value: sqliteTimeText(p.Value)}
	}

	return qb.Func{Name: "strftime", Args: []qb.Expr{qb.Fragment{SQL: sqliteTimeFormat}, e}}
}

// sqliteTimeText is v as text strftime reads, if v is a time.
func sqliteTimeText(v any) any {
	const layout = "2006-01-02 15:04:05.999999999-07:00"

	switch t := v.(type) {
	case time.Time:
		return t.UTC().Format(layout)
	case *time.Time:
		if t != nil {
			return t.UTC().Format(layout)
		}
	case qb.Secret:
		return qb.Secret{V: sqliteTimeText(t.V)}
	}

	return v
}

func (r *renderer) mssqlJSONValue(v qb.JSONValue) {
	switch v.As {
	case qb.JSONInteger:
		r.write("CAST(")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" AS bigint)")
	case qb.JSONUnsigned:
		r.write("CAST(")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" AS decimal(20, 0))")
	case qb.JSONFloat:
		r.write("CAST(")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" AS float)")
	case qb.JSONBool:
		r.write("CASE ")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" WHEN 'true' THEN CAST(1 AS bit) WHEN 'false' THEN CAST(0 AS bit) END")
	case qb.JSONTime:
		// datetimeoffset reads an RFC 3339 time with its offset, and rounds
		// nine digits of a second to seven. ant stores a time as a datetime2
		// in UTC.
		r.write("CAST(SWITCHOFFSET(CAST(")
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
		r.write(" AS datetimeoffset), '+00:00') AS datetime2)")
	case qb.JSONDocument:
		r.jsonCall("JSON_QUERY", v.Doc, v.Path, "")
	default:
		r.jsonCall("JSON_VALUE", v.Doc, v.Path, "")
	}
}

// jsonLength writes the length of an array, NULL for anything else.
func (r *renderer) jsonLength(e qb.JSONLength) {
	switch r.s.JSON {
	case JSONMySQL, JSONMariaDB:
		r.write("CASE JSON_TYPE(")
		r.jsonCall("JSON_EXTRACT", e.Doc, e.Path, "")
		r.write(") WHEN 'ARRAY' THEN ")
		r.jsonCall("JSON_LENGTH", e.Doc, e.Path, "")
		r.write(" END")
	case JSONSQLite:
		r.write("CASE ")
		r.jsonCall("json_type", e.Doc, e.Path, "")
		r.write(" WHEN 'array' THEN ")
		r.jsonCall("json_array_length", e.Doc, e.Path, "")
		r.write(" END")
	case JSONSQLServer:
		r.write("CASE WHEN ")
		r.mssqlOpens(e.Doc, e.Path, "[")
		r.write(" THEN (SELECT COUNT(*) FROM ")
		r.jsonCall("OPENJSON", e.Doc, e.Path, "")
		r.write(") END")
	default:
		r.write("CASE jsonb_typeof")
		r.pgJSON(e.Doc, e.Path, false)
		r.write(" WHEN 'array' THEN jsonb_array_length")
		r.pgJSON(e.Doc, e.Path, false)
		r.write(" END")
	}
}

// mssqlOpens writes whether the value at a path is an object, with open {, or
// an array, with open [.
func (r *renderer) mssqlOpens(doc qb.Expr, keys []string, open string) {
	r.mssqlFirst(func() { r.jsonCall("JSON_QUERY", doc, keys, "") }, open)
}

// mssqlFirst writes whether the text of what query writes, a JSON_QUERY, starts
// with open. JSON_QUERY gives the text of an object or an array, and NULL for a
// scalar or nothing. On a json column, of SQL Server 2025, it gives json, which
// LTRIM takes no argument of, so it is cast to text first (#680).
func (r *renderer) mssqlFirst(query func(), open string) {
	r.write("LEFT(LTRIM(CAST(")
	query()
	r.write(" AS nvarchar(max))), 1) = '" + open + "'")
}

// jsonHasKey writes whether the object at a path has a key, whatever its value.
func (r *renderer) jsonHasKey(c qb.JSONHasKey) {
	member := append(slices.Clip(c.Path), c.Key)

	switch r.s.JSON {
	case JSONMySQL, JSONMariaDB:
		r.write("JSON_CONTAINS_PATH(")
		r.expr(c.Doc)
		r.write(", 'one', ")
		r.jsonPath(member)
		r.write(") = 1")
	case JSONSQLite:
		r.jsonCall("json_type", c.Doc, member, "")
		r.write(" IS NOT NULL")
	case JSONSQLServer:
		r.write("(")
		r.mssqlOpens(c.Doc, c.Path, "{")
		r.write(" AND EXISTS (SELECT 1 FROM ")
		r.jsonCall("OPENJSON", c.Doc, c.Path, "")
		r.write(" AS ant_json WHERE ant_json.[key] = ")
		r.jsonText(c.Key)
		r.write("))")
	default:
		// ? on an array matches a string element; the key of an object is
		// what is asked.
		r.write("(jsonb_typeof")
		r.pgJSON(c.Doc, c.Path, false)
		r.write(" = 'object' AND ")
		r.pgJSON(c.Doc, c.Path, false)
		r.write(" ? ")
		r.jsonText(c.Key)
		r.write(")")
	}
}

// jsonContains writes whether the value at a path contains c.Value, as
// PostgreSQL's @> decides it. MySQL and MariaDB have JSON_CONTAINS, which
// decides it as @> does but for a scalar inside a nested array (see
// docs/databases.md). SQLite and SQL Server have no such function, so the
// condition is spelled out from the value: a key at a time, and an element of
// an array through json_each or OPENJSON.
func (r *renderer) jsonContains(c qb.JSONContains) {
	switch r.s.JSON {
	case JSONMySQL, JSONMariaDB:
		r.write("JSON_CONTAINS(")
		r.expr(c.Doc)
		r.write(", ")
		r.jsonBind(c.Text, c.Sensitive)
		r.write(", ")
		r.jsonPath(c.Path)
		r.write(") = 1")
	case JSONSQLite, JSONSQLServer:
		at := jsonPlace{keys: c.Path}
		(&jsonSpelled{r: r, doc: c.Doc, sensitive: c.Sensitive}).contains(at, c.Value, true)
	default:
		r.write("(")
		r.pgJSON(c.Doc, c.Path, false)
		r.write(" @> CAST(")
		r.jsonBind(c.Text, c.Sensitive)
		r.write(" AS jsonb))")
	}
}

// jsonBind binds v, as a secret when the document holds secrets.
func (r *renderer) jsonBind(v any, sensitive bool) {
	if sensitive {
		v = qb.Secret{V: v}
	}

	r.bind(v)
}

// jsonPlace is a place inside the document: the element an alias of json_each
// or OPENJSON stands on, or the root when alias is empty, then keys below it.
// up is the place of the array the alias's element is in, which SQL Server
// needs to write the element's path.
type jsonPlace struct {
	up    *jsonPlace
	alias string
	keys  []string
}

// child is the place of key below p.
func (p jsonPlace) child(key string) jsonPlace {
	p.keys = append(slices.Clip(p.keys), key)

	return p
}

// jsonSpelled writes containment as conditions, for SQLite and SQL Server.
type jsonSpelled struct {
	r         *renderer
	doc       qb.Expr
	sensitive bool
	depth     int
}

// path writes the JSON path of p.
func (s *jsonSpelled) path(p jsonPlace) {
	r := s.r

	switch {
	case p.alias == "":
		r.jsonPath(p.keys)

		return
	case r.s.JSON == JSONSQLite:
		// fullkey is the element's path from the root, as $."a"[2].
		if len(p.keys) == 0 {
			r.write(p.alias + ".fullkey")

			return
		}

		r.write("(" + p.alias + ".fullkey || ")
		r.jsonText(jsonPathText(p.keys)[1:])
		r.write(")")

		return
	}

	// OPENJSON's key has a collation of its own, which a path made with it has
	// too, and what is read at that path then has that and the document's, and
	// compares with nothing.
	r.write("CONCAT(")
	s.path(*p.up)
	r.write(", '[', " + p.alias + ".[key] COLLATE DATABASE_DEFAULT, ']'")

	if len(p.keys) > 0 {
		r.write(", ")
		r.jsonText(jsonPathText(p.keys)[1:])
	}

	r.write(")")
}

// call writes name(doc, path of p).
func (s *jsonSpelled) call(name string, p jsonPlace) {
	s.r.write(name + "(")
	s.r.jsonDoc(s.doc)
	s.r.write(", ")
	s.path(p)
	s.r.write(")")
}

// is writes whether the value at p is an object, for open {, or an array,
// for open [.
func (s *jsonSpelled) is(p jsonPlace, open string) {
	if s.r.s.JSON == JSONSQLite {
		s.call("json_type", p)
		s.r.write(map[string]string{"{": " = 'object'", "[": " = 'array'"}[open])

		return
	}

	s.r.mssqlFirst(func() { s.call("JSON_QUERY", p) }, open)
}

// contains writes whether the value at p contains want. top says p is the
// place the condition names, whose array contains a scalar equal to one of its
// elements.
func (s *jsonSpelled) contains(p jsonPlace, want any, top bool) {
	r := s.r

	switch want := want.(type) {
	case map[string]any:
		r.write("(")
		s.is(p, "{")

		keys := make([]string, 0, len(want))

		for k := range want {
			keys = append(keys, k)
		}

		slices.Sort(keys)

		for _, k := range keys {
			r.write(" AND ")
			s.contains(p.child(k), want[k], false)
		}

		r.write(")")
	case []any:
		r.write("(")
		s.is(p, "[")

		for _, element := range want {
			r.write(" AND ")
			s.element(p, func(at jsonPlace) { s.contains(at, element, false) })
		}

		r.write(")")
	default:
		if !top {
			s.scalar(p, want)

			return
		}

		r.write("(")
		s.scalar(p, want)
		r.write(" OR ")
		s.is(p, "[")
		r.write(" AND ")
		s.element(p, func(at jsonPlace) { s.scalar(at, want) })
		r.write(")")
	}
}

// element writes whether an element of the array at p meets cond.
func (s *jsonSpelled) element(p jsonPlace, cond func(jsonPlace)) {
	r := s.r

	s.depth++
	alias := "ant_json" + strconv.Itoa(s.depth)

	r.write("EXISTS (SELECT 1 FROM ")

	if r.s.JSON == JSONSQLite {
		s.call("json_each", p)
	} else {
		s.call("OPENJSON", p)
	}

	r.write(" AS " + alias + " WHERE ")
	cond(jsonPlace{up: &p, alias: alias})
	r.write(")")

	s.depth--
}

// scalar writes whether the value at p is the scalar want, of the same JSON
// type: the string "1" is not the number 1.
func (s *jsonSpelled) scalar(p jsonPlace, want any) {
	if s.r.s.JSON == JSONSQLite {
		s.sqliteScalar(p, want)

		return
	}

	// OPENJSON gives the type and text of each member and element, which a
	// place reads from the row of its parent: the alias's own row for an
	// element, or a row of the object above it.
	if len(p.keys) == 0 && p.alias != "" {
		s.mssqlScalar(p.alias, want)

		return
	}

	if len(p.keys) == 0 {
		// The root as a scalar: JSON_VALUE reads it, without its type, and
		// reads a null and nothing alike, so a null is compared as text.
		if want == nil {
			s.r.write("CAST(")
			s.r.expr(s.doc)
			s.r.write(" AS nvarchar(max)) = N'null'")

			return
		}

		s.r.write("JSON_VALUE(")
		s.r.jsonDoc(s.doc)
		s.r.write(", '$') = ")
		s.r.jsonBind(scalarText(want), s.sensitive)

		return
	}

	up := p
	up.keys = p.keys[:len(p.keys)-1]

	s.depth++
	alias := "ant_json" + strconv.Itoa(s.depth)

	s.r.write("EXISTS (SELECT 1 FROM ")
	s.call("OPENJSON", up)
	s.r.write(" AS " + alias + " WHERE " + alias + ".[key] = ")
	s.r.jsonText(p.keys[len(p.keys)-1])
	s.r.write(" AND ")
	s.mssqlScalar(alias, want)
	s.r.write(")")

	s.depth--
}

// mssqlScalar writes whether the OPENJSON row alias holds want. Its type is 0
// for null, 1 for a string, 2 for a number and 3 for true or false.
func (s *jsonSpelled) mssqlScalar(alias string, want any) {
	r := s.r

	switch want := want.(type) {
	case nil:
		r.write(alias + ".[type] = 0")
	case string:
		r.write("(" + alias + ".[type] = 1 AND " + alias + ".[value] = ")
		r.jsonBind(want, s.sensitive)
		r.write(")")
	case json.Number:
		r.write("(" + alias + ".[type] = 2 AND TRY_CAST(" + alias + ".[value] AS float) = ")

		f, _ := want.Float64()
		r.jsonBind(f, s.sensitive)
		r.write(")")
	case bool:
		r.write("(" + alias + ".[type] = 3 AND " + alias + ".[value] = ")
		r.jsonText(strconv.FormatBool(want))
		r.write(")")
	}
}

func (s *jsonSpelled) sqliteScalar(p jsonPlace, want any) {
	r := s.r

	switch want := want.(type) {
	case nil:
		s.call("json_type", p)
		r.write(" = 'null'")
	case bool:
		s.call("json_type", p)
		r.write(" = '" + strconv.FormatBool(want) + "'")
	case string:
		r.write("(")
		s.call("json_type", p)
		r.write(" = 'text' AND ")
		s.call("json_extract", p)
		r.write(" = ")
		r.jsonBind(want, s.sensitive)
		r.write(")")
	case json.Number:
		r.write("(")
		s.call("json_type", p)
		r.write(" IN ('integer', 'real') AND ")
		s.call("json_extract", p)
		r.write(" = ")
		r.jsonBind(numberValue(want), s.sensitive)
		r.write(")")
	}
}

// numberValue is n as an int64 if it is one, else as a float64, so SQLite
// compares it with an integer exactly.
func numberValue(n json.Number) any {
	if i, err := n.Int64(); err == nil {
		return i
	}

	f, _ := n.Float64()

	return f
}

// scalarText is a scalar as JSON_VALUE writes it.
func scalarText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}

	return ""
}
