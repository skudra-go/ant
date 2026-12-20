package pgselect

import (
	"slices"
	"strings"
	"testing"
)

func catalog() Catalog {
	tables := map[string]*Table{
		"users": {
			ID: 1,
			Columns: map[string]bool{
				"id":         true,
				"name":       true,
				"email":      true,
				"age":        true,
				"created_at": true,
				"tags":       true,
				"data":       true,
			},
		},
		"posts": {
			ID: 2,
			Columns: map[string]bool{
				"id":      true,
				"user_id": true,
				"title":   true,
			},
		},
		"app.accounts": {
			ID: 3,
			Columns: map[string]bool{
				"id":   true,
				"iban": true,
			},
		},
	}

	return func(schema, name string) *Table {
		if schema != "" {
			name = schema + "." + name
		}

		return tables[name]
	}
}

// missing writes what Check found missing as table:column, in order.
func missing(r Result) string {
	var out []string

	for _, m := range r.Missing {
		var ids []string

		for _, t := range m.Tables {
			if t == nil {
				ids = append(ids, "?")
			} else {
				ids = append(ids, string(rune('0'+t.ID)))
			}
		}

		out = append(out, strings.Join(ids, "+")+":"+m.Column)
	}

	return strings.Join(out, " ")
}

func TestCheckMissing(t *testing.T) {
	cases := []struct {
		sql  string
		want string // table ids and columns missing, or "skip" for a statement Check does not read
	}{
		{`SELECT id, emial FROM users`, "1:emial"},
		{`SELECT u.id, u.emial FROM users u`, "1:emial"},
		{`SELECT users.emial FROM users`, "1:emial"},
		{`select ID, Name from Users where AGE > $1`, ""},
		{
			`SELECT u.id FROM users AS u JOIN posts p ON p.user_id = u.id WHERE p.titel = ?`,
			"2:titel",
		},
		{`SELECT titel FROM users u JOIN posts p ON p.user_id = u.id`, "1+2:titel"},
		{`SELECT u.id FROM users u JOIN posts p ON p.usr_id = u.id`, "2:usr_id"},
		{`SELECT id FROM users JOIN posts USING (user_id)`, "1:user_id"},
		{
			`SELECT id FROM users WHERE id IN (SELECT user_id FROM posts WHERE title = 'x' AND age > 1)`,
			"",
		},
		{
			`SELECT id FROM users WHERE EXISTS (SELECT 1 FROM posts WHERE posts.user_id = users.id AND nme = 'x')`,
			"2:nme",
		},
		{`SELECT * FROM users`, ""},
		{`SELECT u.* FROM users u`, ""},
		{`SELECT x FROM views_we_do_not_know`, ""},
		{`SELECT emial FROM users, unknown_table`, ""},
		{`SELECT emial FROM users JOIN (SELECT 1 AS emial) s ON true`, ""},
		{`SELECT emial FROM users u, LATERAL (SELECT u.emial) s`, "1:emial"},
		{`SELECT x FROM generate_series(1, 3) g(x)`, ""},
		{`WITH users AS (SELECT 1 AS emial) SELECT emial FROM users`, ""},
		{`WITH recent AS (SELECT id, emial FROM users) SELECT * FROM recent`, "1:emial"},
		{
			`WITH RECURSIVE t(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM t WHERE n < 5) SELECT n FROM t`,
			"",
		},
		{`SELECT "emial" FROM users`, ""},
		{`SELECT u."emial" FROM users u`, "1:emial"},
		{`SELECT id FROM users WHERE name = "bob"`, ""},
		{`SELECT "Email" FROM users`, ""},
		{`SELECT u."Email" FROM users u`, ""},
		{`SELECT id FROM "Users"`, ""},
		{`SELECT iban, ibn FROM app.accounts`, "3:ibn"},
		{`SELECT iban FROM accounts`, ""},
		{`SELECT a.b.c FROM users`, ""},
		{`SELECT name AS n FROM users ORDER BY n, emial`, "1:emial"},
		{`SELECT name AS n FROM users GROUP BY n`, ""},
		{`SELECT name FROM users WHERE n = 1`, "1:n"},
		{`SELECT name FROM users UNION SELECT title FROM posts ORDER BY name`, ""},
		{`SELECT name FROM users UNION SELECT titl FROM posts`, "2:titl"},
		{`SELECT count(*) AS n, max(age) FROM users GROUP BY name HAVING count(*) > 1`, ""},
		{
			`SELECT extract(epoch FROM created_at), date_trunc('day', created_at)::date FROM users`,
			"",
		},
		{
			`SELECT created_at AT TIME ZONE 'UTC', interval '1 day', date '2024-01-01' FROM users`,
			"",
		},
		{
			`SELECT CAST(age AS double precision), age::numeric(10, 2), name::character varying FROM users`,
			"",
		},
		{`SELECT timestamp with time zone '2024-01-01', now() - interval '1' day FROM users`, ""},
		{`SELECT CASE WHEN age > 1 THEN name ELSE emial END FROM users`, "1:emial"},
		{`SELECT coalesce(name, '') FROM users WHERE name IS NOT NULL AND age BETWEEN 1 AND 2`, ""},
		{`SELECT name FROM users WHERE email NOT LIKE '%x' ESCAPE '!' AND name ILIKE $1`, ""},
		{
			`SELECT row_number() OVER (PARTITION BY age ORDER BY created_at DESC NULLS LAST) FROM users`,
			"",
		},
		{`SELECT sum(age) OVER w FROM users WINDOW w AS (ORDER BY nme)`, "1:nme"},
		{`SELECT count(*) FILTER (WHERE agee > 1) FROM users`, "1:agee"},
		{`SELECT string_agg(name, ',' ORDER BY nmae) FROM users`, "1:nmae"},
		{`SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY age) FROM users`, ""},
		{`SELECT id FROM users WHERE id = ANY($1) AND age = ANY(ARRAY[1, 2])`, ""},
		{`SELECT id FROM users WHERE name = ANY(@names) AND email = @email`, ""},
		{`SELECT id FROM users WHERE id IN (?, ?) AND name=?`, ""},
		{
			`SELECT substring(name FROM 1 FOR 2), position('a' IN email), trim(both ' ' from name) FROM users`,
			"",
		},
		{`SELECT u FROM users u`, ""},
		{`SELECT id FROM users LIMIT 10 OFFSET 5`, ""},
		{`SELECT id FROM users ORDER BY id FETCH FIRST 5 ROWS ONLY FOR UPDATE SKIP LOCKED`, ""},
		{`SELECT DISTINCT ON (emial) id FROM users`, "1:emial"},
		{
			`SELECT id FROM users -- emial
			/* emial */ WHERE name = 'emial'`,
			"",
		},
		{`SELECT id FROM users WHERE name = $tag$it's$tag$`, ""},
		{`SELECT id FROM users WHERE name = E'it\'s'`, ""},
		{`SELECT (SELECT emial) FROM users`, "1:emial"},
		{
			`SELECT id FROM users u JOIN LATERAL (SELECT title FROM posts WHERE posts.user_id = u.id) p ON true`,
			"",
		},
		{`SELECT (u).name FROM users u`, ""},
		{`SELECT id FROM users WHERE name IS DISTINCT FROM emial`, "1:emial"},
		{`SELECT id FROM users AS u(a, b)`, ""},
		{`SELECT x FROM (users u JOIN posts p ON p.user_id = u.id) j`, ""},
		{`SELECT p.titel FROM (users u JOIN posts p ON p.user_id = u.id)`, "2:titel"},
		{`SELECT 1`, ""},
		{`SELECT id FROM users; SELECT 2`, "skip"},
		{`UPDATE users SET emial = 1`, "skip"},
		{`INSERT INTO users (emial) VALUES (1)`, "skip"},
		{"SELECT `emial` FROM users", "skip"},
		{"SELECT id FROM users WHERE `UserName` = ?", "skip"},
		{`SELECT user_id, count(*) FROM posts GROUP BY user_id ORDER BY count DESC`, ""},
		{`SELECT user_id, count(*) FROM posts WHERE count > 1 GROUP BY user_id`, "2:count"},
		{`SELECT id, emial FROM users WHERE xmin::text::bigint > 5`, "1:emial"},
		{`SELECT id FROM users WHERE name = 'x' AND n > 1`, "1:n"},
		{`SELECT id FROM users WHERE normalize(name, NFC) = normalize(emial, NFKD)`, "1:emial"},
		{`SELECT TOP 10 emial FROM users`, "skip"},
		{`SELECT xmlelement(name foo, emial) FROM users`, "skip"},
		{`SELECT id FROM users TABLESAMPLE system (10)`, "skip"},
		{`SELECT U&"d\0061t\+000061" FROM users`, "skip"},
		{`SELECT id FROM users WHERE name = 'open`, "skip"},
	}

	for _, c := range cases {
		r, ok := Check(c.sql, catalog())

		got := missing(r)

		if !ok {
			got = "skip"
		}

		if got != c.want {
			t.Errorf("%s\n got %q, want %q", c.sql, got, c.want)
		}
	}
}

// TestCheckValid holds statements that are right on at least one database ant
// supports, and so must give no report: a false report teaches users to turn
// the check off (#522).
func TestCheckValid(t *testing.T) {
	valid := []string{
		// Output names of functions, in ORDER BY and GROUP BY.
		`SELECT user_id, count(*) FROM posts GROUP BY user_id ORDER BY count DESC`,
		`SELECT lower(name) FROM users ORDER BY lower`,
		`SELECT max(id) FROM users ORDER BY max`,
		`SELECT sum(age) FROM users ORDER BY sum`,
		`SELECT date_trunc('day', created_at), count(*) FROM users GROUP BY date_trunc`,
		`SELECT coalesce(name, email) FROM users ORDER BY coalesce`,

		// System columns.
		`SELECT ctid, id FROM users`,
		`SELECT id FROM users WHERE xmin::text::bigint > 5`,
		`SELECT tableoid::regclass, u.cmin, u.cmax, u.xmax FROM users u`,
		`SELECT "ctid" FROM users`,
		`SELECT u."xmin" FROM users u`,

		// Output names in WHERE and HAVING, as MySQL, MariaDB and SQLite allow.
		`SELECT name, count(*) c FROM users GROUP BY name HAVING c > 1`,
		`SELECT user_id, sum(id) AS s FROM posts GROUP BY user_id HAVING s > 10`,
		`SELECT age * 2 AS dbl FROM users WHERE dbl > 5`,

		// Normalization forms.
		`SELECT id FROM users WHERE normalize(name, NFC) = 'x'`,
		`SELECT id FROM users WHERE name IS NORMALIZED`,
		`SELECT id FROM users WHERE name IS NOT NFKC NORMALIZED`,

		// Shapes of PostgreSQL that the resolver follows.
		`SELECT u.id, u.name FROM users u`,
		`SELECT u.id FROM users AS u WHERE u.email = $1`,
		`SELECT p.* FROM posts p`,
		`SELECT id FROM users JOIN posts USING (id)`,
		`SELECT title FROM users NATURAL JOIN posts`,
		`SELECT u.id, p.title FROM users u, LATERAL (SELECT title FROM posts WHERE posts.user_id = u.id) p`,
		`WITH users AS (SELECT 1 AS x) SELECT x FROM users`,
		`WITH r AS (SELECT id FROM users) SELECT id FROM r ORDER BY id`,
		`SELECT name FROM users UNION SELECT title FROM posts ORDER BY name`,
		`SELECT id FROM users INTERSECT SELECT user_id FROM posts`,
		`SELECT id FROM users EXCEPT SELECT user_id FROM posts`,
		`SELECT row_number() OVER (PARTITION BY age ORDER BY id) FROM users`,
		`SELECT sum(age) OVER w FROM users WINDOW w AS (ORDER BY id)`,
		`SELECT name, count(*) FROM users GROUP BY 1 ORDER BY 2`,
		`SELECT count(*) FILTER (WHERE age > 1) FROM users`,
		`SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY age) FROM users`,
		`SELECT age::text, CAST(age AS bigint) FROM users`,
		`SELECT data->'a', data->>'b', data #>> '{c}' FROM users WHERE data @> '{}'`,
		`SELECT tags[1], tags[1:2] FROM users`,
		`SELECT id FROM users u WHERE EXISTS (SELECT 1 FROM posts p WHERE p.user_id = u.id)`,
		`SELECT id FROM users WHERE id IN (SELECT user_id FROM posts)`,
		`SELECT id FROM public.users`,
		`SELECT id FROM other.users WHERE nothing = 1`,
		`SELECT a.id, b.id FROM users a JOIN users b ON a.id = b.id`,
		`SELECT "name" FROM users`,
		`SELECT "Name" FROM users`,
		`SELECT id FROM users WHERE name = $tag$x$tag$ AND email = E'\''`,
		`SELECT id FROM users -- nothing
			/* nothing */`,
		`SELECT id FROM users WHERE id = $1 AND name = ? AND email = @email`,
		`SELECT DISTINCT ON (age) id FROM users ORDER BY age, id`,
		`SELECT id FROM users u FOR UPDATE OF u SKIP LOCKED`,
		`SELECT x FROM (VALUES (1), (2)) v(x)`,
		`SELECT u.x FROM unnest(ARRAY[1, 2]) AS u(x)`,
		`SELECT n, o FROM unnest(ARRAY[1]) WITH ORDINALITY AS t(n, o)`,
		`SELECT u FROM users u`,
		`SELECT row_to_json(u) FROM users u`,
		`SELECT id FROM users WHERE name = "bob"`,
	}

	for _, sql := range valid {
		r, _ := Check(sql, catalog())
		if got := missing(r); got != "" {
			t.Errorf("%s\n reports %q", sql, got)
		}
	}
}

func TestCheckOutputs(t *testing.T) {
	cases := []struct {
		sql  string
		want []string
	}{
		{
			`SELECT id, u.name, email AS mail, "Quoted", age::text, count(*), * FROM users u`,
			[]string{"id", "name", "mail", "Quoted", "age"},
		},
		{`SELECT count(*) AS n FROM users`, []string{"n"}},
		{`(SELECT name FROM users) UNION SELECT title AS other FROM posts`, []string{"name"}},
		{`WITH t AS (SELECT 1 AS a) SELECT a AS b FROM t`, []string{"b"}},
		{`SELECT name n FROM users`, []string{"n"}},
		{`VALUES (1)`, nil},
	}

	for _, c := range cases {
		toks, ok := lex(c.sql)
		if !ok {
			t.Errorf("%s: not read", c.sql)

			continue
		}

		var got []string

		for _, o := range outputs(parse(toks)) {
			got = append(got, o.name)
		}

		if !slices.Equal(got, c.want) {
			t.Errorf("%s\n got %q, want %q", c.sql, got, c.want)
		}
	}
}
