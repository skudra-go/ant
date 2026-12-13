package migrations

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// A new NOT NULL column that is also unique on a table with rows must not be
// added with the zero value as a blanket DEFAULT: every existing row gets the
// same zero (the empty string for a text column), so the unique constraint
// fails with 23505 on the duplicate the DEFAULT itself wrote (#304). Like a
// required foreign-key column (#186, decision 131), the column is added NULL,
// the file leaves the rows to be filled with distinct values in between, and
// only then is NOT NULL enforced and the unique constraint added.

type UniqueNickV1 struct {
	ID   int64
	Name string
}

func (UniqueNickV1) Configure(b *ant.ModelBuilder[UniqueNickV1]) { b.Table("unique_nicks") }

type UniqueNickV1DB struct {
	ant.Context
	UniqueNicks ant.Table[UniqueNickV1]
}

type UniqueNickV2 struct {
	ID   int64
	Name string
	Nick string `ant:"unique"`
}

func (UniqueNickV2) Configure(b *ant.ModelBuilder[UniqueNickV2]) { b.Table("unique_nicks") }

type UniqueNickV2DB struct {
	ant.Context
	UniqueNicks ant.Table[UniqueNickV2]
}

// deferredShape pins the dialect-specific SQL the deferred unique-column shape
// takes. add is the nullable ADD COLUMN statement (without its terminating
// semicolon); enforce is the statement that makes the column NOT NULL; unique
// is a substring of the unique constraint/index; unfilledError is a stable
// fragment of the error the unfilled skeleton raises.
type deferredShape struct {
	add           string
	enforce       string
	unique        string
	unfilledError string
}

func nickDeferredShape(dialect string) deferredShape {
	switch dialect {
	case "postgres":
		return deferredShape{
			add:           `ALTER TABLE "unique_nicks" ADD COLUMN "nick" text`,
			enforce:       `ALTER TABLE "unique_nicks" ALTER COLUMN "nick" SET NOT NULL`,
			unique:        `UNIQUE ("nick")`,
			unfilledError: "contains null values",
		}
	case "sqlite":
		// SQLite cannot alter a column to NOT NULL: the nullable ADD runs in
		// place, then the table is rebuilt with the final NOT NULL column and
		// its unique constraint.
		return deferredShape{
			add:           `ALTER TABLE "unique_nicks" ADD COLUMN "nick" text`,
			enforce:       `"nick" text NOT NULL`,
			unique:        `CONSTRAINT "unique_nicks_nick_key" UNIQUE ("nick")`,
			unfilledError: "NOT NULL constraint failed",
		}
	case "mysql":
		return deferredShape{
			add:           "ALTER TABLE `unique_nicks` ADD COLUMN `nick` varchar(255)",
			enforce:       "ALTER TABLE `unique_nicks` MODIFY COLUMN `nick` varchar(255) NOT NULL",
			unique:        "UNIQUE KEY `unique_nicks_nick_key` (`nick`)",
			unfilledError: "Invalid use of NULL value",
		}
	case "mariadb":
		// MariaDB 11.8 reports the strict-mode rejection of the NULLs as a
		// data-truncation error instead of MySQL's "Invalid use of NULL value".
		return deferredShape{
			add:           "ALTER TABLE `unique_nicks` ADD COLUMN `nick` varchar(255)",
			enforce:       "ALTER TABLE `unique_nicks` MODIFY COLUMN `nick` varchar(255) NOT NULL",
			unique:        "UNIQUE KEY `unique_nicks_nick_key` (`nick`)",
			unfilledError: "data truncated",
		}
	case "sqlserver":
		return deferredShape{
			add:           "ALTER TABLE [unique_nicks] ADD [nick] nvarchar(255)",
			enforce:       "ALTER TABLE [unique_nicks] ALTER COLUMN [nick] nvarchar(255) NOT NULL",
			unique:        "UNIQUE ([nick])",
			unfilledError: "NULL",
		}
	default:
		return deferredShape{}
	}
}

// prepareUniqueNickProject builds the two-version project with two existing
// rows and returns the generated add_nick migration text.
func prepareUniqueNickProject(t *testing.T, p *project) string {
	t.Helper()

	must[UniqueNickV1DB](p, "diff", "start")
	must[UniqueNickV1DB](p, "up")
	p.sql("INSERT INTO unique_nicks (name) VALUES ('alice'), ('bob')")

	must[UniqueNickV2DB](p, "diff", "add_nick")

	return p.read("versions/0002_add_nick.up.sql")
}

// assertDeferredWarning pins the warning comment line itself: loose substrings
// like "UPDATE" or "unique" also match the SQL statements (#369 review).
func assertDeferredWarning(t *testing.T, text string) {
	t.Helper()

	var warningLine string

	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "need distinct values for the unique column") {
			warningLine = line
		}
	}

	require.NotEmpty(
		t,
		warningLine,
		"the deferred-unique warning must be emitted as a comment line",
	)

	require.Contains(t, warningLine, "-- WARNING:")
	require.Contains(t, warningLine, "UPDATE unique_nicks SET nick = ...")
}

// insertFillAfterAdd puts the distinct-value UPDATE immediately after the
// nullable ADD COLUMN statement, which is the fill point every dialect's
// deferred shape leaves.
func insertFillAfterAdd(t *testing.T, text, addStatement string) string {
	t.Helper()

	idx := strings.Index(text, addStatement)
	require.GreaterOrEqual(t, idx, 0, "nullable ADD COLUMN statement missing")

	semi := strings.Index(text[idx:], ";")
	require.GreaterOrEqual(t, semi, 0)

	pos := idx + semi + 1

	return text[:pos] + "\nUPDATE unique_nicks SET nick = name;" + text[pos:]
}

func TestNewUniqueNotNullColumnOnRows(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		shape := nickDeferredShape(p.target.Name)
		require.NotEmpty(t, shape.add, "unknown dialect %q", p.target.Name)

		text := prepareUniqueNickProject(t, p)

		// The column is added nullable with no blanket zero DEFAULT, so the
		// generator does not itself write duplicate '' values into existing rows.
		require.Contains(t, text, shape.add)
		require.NotContains(t, text, "DEFAULT ''")

		addCol := strings.Index(text, shape.add)
		enforce := strings.Index(text, shape.enforce)
		addUnique := strings.Index(text, shape.unique)

		require.GreaterOrEqual(t, addCol, 0)
		require.GreaterOrEqual(t, enforce, 0, "NOT NULL enforcement missing")
		require.GreaterOrEqual(t, addUnique, 0, "unique constraint missing")
		require.Less(t, addCol, enforce, "ADD COLUMN must precede NOT NULL enforcement")

		require.Less(
			t,
			enforce,
			addUnique,
			"NOT NULL enforcement must precede the UNIQUE constraint",
		)

		assertDeferredWarning(t, text)

		// Fill the new column from the already-unique names before the NOT NULL
		// enforcement, then apply: the file reaches No drift and the stored
		// nicks are the distinct fill values.
		filled := insertFillAfterAdd(t, text, shape.add)
		p.write("versions/0002_add_nick.up.sql", filled)

		must[UniqueNickV2DB](p, "up")
		require.Contains(t, must[UniqueNickV2DB](p, "drift"), "No drift")

		rows, err := p.target.DB.QueryContext(t.Context(),
			`SELECT nick FROM unique_nicks ORDER BY name`)
		require.NoError(t, err)

		defer rows.Close()

		var nicks []string

		for rows.Next() {
			var nick string
			require.NoError(t, rows.Scan(&nick))
			nicks = append(nicks, nick)
		}

		require.NoError(t, rows.Err())
		require.Equal(t, []string{"alice", "bob"}, nicks)
	})
}

// The unfilled skeleton must fail loudly at NOT NULL enforcement rather than
// silently writing duplicate zeros. Dialects that commit DDL outside a
// transaction leave the first statements applied, so this test only asserts
// the error and does not re-run the same project.
func TestNewUniqueNotNullColumnUnfilledFails(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		shape := nickDeferredShape(p.target.Name)
		require.NotEmpty(t, shape.add, "unknown dialect %q", p.target.Name)

		prepareUniqueNickProject(t, p)

		_, err := run[UniqueNickV2DB](p, "up")
		require.Error(t, err)
		require.Contains(t, strings.ToLower(err.Error()), strings.ToLower(shape.unfilledError))
	})
}

// Two new single-column unique NOT NULL columns in one SQLite change must both
// survive the table rebuild (#369 review). deferredAddColumn used to return
// only the first, so the second was never added nullable/copied and got no
// value in the rebuild.
type UniquePairV1 struct {
	ID   int64
	Name string
}

func (UniquePairV1) Configure(b *ant.ModelBuilder[UniquePairV1]) { b.Table("unique_pairs") }

type UniquePairV1DB struct {
	ant.Context
	UniquePairs ant.Table[UniquePairV1]
}

type UniquePairV2 struct {
	ID    int64
	Name  string
	Nick  string `ant:"unique"`
	Alias string `ant:"unique"`
}

func (UniquePairV2) Configure(b *ant.ModelBuilder[UniquePairV2]) { b.Table("unique_pairs") }

type UniquePairV2DB struct {
	ant.Context
	UniquePairs ant.Table[UniquePairV2]
}

func TestNewTwoUniqueColumnsSQLiteRebuild(t *testing.T) {
	eachOf(t, []string{"sqlite"}, func(t *testing.T, p *project) {
		must[UniquePairV1DB](p, "diff", "start")
		must[UniquePairV1DB](p, "up")
		p.sql("INSERT INTO unique_pairs (name) VALUES ('alice'), ('bob')")

		must[UniquePairV2DB](p, "diff", "add_pair")

		file := "versions/0002_add_pair.up.sql"
		text := p.read(file)

		addNick := `ALTER TABLE "unique_pairs" ADD COLUMN "nick" text`
		addAlias := `ALTER TABLE "unique_pairs" ADD COLUMN "alias" text`

		require.Contains(t, text, addNick, "nick must be added nullable in place")
		require.Contains(t, text, addAlias, "alias must also be added nullable in place")

		// Fill both columns with distinct per-row values after the ADDs and
		// before the rebuild copy reads them.
		marker := `INSERT INTO "ant_new_unique_pairs"`
		idx := strings.Index(text, marker)
		require.GreaterOrEqual(t, idx, 0, "rebuild copy INSERT missing")

		fill := "UPDATE unique_pairs SET nick = name, alias = name;\n"
		text = text[:idx] + fill + text[idx:]
		p.write(file, text)

		must[UniquePairV2DB](p, "up")
		require.Contains(t, must[UniquePairV2DB](p, "drift"), "No drift")

		rows, err := p.target.DB.QueryContext(t.Context(),
			`SELECT nick, alias FROM unique_pairs ORDER BY name`)
		require.NoError(t, err)

		defer rows.Close()

		type pair struct{ nick, alias string }

		var got []pair

		for rows.Next() {
			var n, a string
			require.NoError(t, rows.Scan(&n, &a))
			got = append(got, pair{n, a})
		}

		require.NoError(t, rows.Err())
		require.Equal(t, []pair{{"alice", "alice"}, {"bob", "bob"}}, got)
	})
}

// A unique uuid NOT NULL column added to a table with rows keeps the dialect's
// per-row generator as its backfill: gen_random_uuid() gives every existing
// row a distinct value, so the constant-zero deferral built for text-like
// columns must not apply to generator zero values (#369 review). This generator
// is PostgreSQL's; the constant-zero classifier itself is pinned in
// schema/script_not_null_test.go.
type UniqueUUIDV1 struct {
	ID   int64
	Name string
}

func (UniqueUUIDV1) Configure(b *ant.ModelBuilder[UniqueUUIDV1]) { b.Table("unique_uuids") }

type UniqueUUIDV1DB struct {
	ant.Context
	UniqueUuids ant.Table[UniqueUUIDV1]
}

type UniqueUUIDV2 struct {
	ID   int64
	Name string
	UUID string `ant:"unique"`
}

var uniqueUUIDV2Fields = ant.Fields[UniqueUUIDV2]()

func (UniqueUUIDV2) Configure(b *ant.ModelBuilder[UniqueUUIDV2]) {
	b.Table("unique_uuids")
	b.Column(&uniqueUUIDV2Fields.UUID).Type("uuid")
}

type UniqueUUIDV2DB struct {
	ant.Context
	UniqueUuids ant.Table[UniqueUUIDV2]
}

func TestNewUniqueUUIDNotNullColumnOnRows(t *testing.T) {
	eachOf(t, []string{"postgres"}, func(t *testing.T, p *project) {
		must[UniqueUUIDV1DB](p, "diff", "start")
		must[UniqueUUIDV1DB](p, "up")
		p.sql("INSERT INTO unique_uuids (name) VALUES ('alice'), ('bob')")

		must[UniqueUUIDV2DB](p, "diff", "add_uuid")

		file := "versions/0002_add_uuid.up.sql"
		text := p.read(file)

		// The uuid column keeps its per-row generator backfill instead of the
		// nullable-defer shape, so existing rows receive distinct UUIDs.
		require.Contains(
			t,
			text,
			`ALTER TABLE "unique_uuids" ADD COLUMN "uuid" uuid NOT NULL DEFAULT gen_random_uuid()`,
		)

		require.NotContains(t, text, "need distinct values for the unique column")

		// The generated migration applies to the two existing rows and the
		// unique constraint is satisfied by the distinct generated values.
		must[UniqueUUIDV2DB](p, "up")
		require.Contains(t, must[UniqueUUIDV2DB](p, "drift"), "No drift")

		rows, err := p.target.DB.QueryContext(t.Context(),
			`SELECT uuid FROM unique_uuids ORDER BY name`)
		require.NoError(t, err)

		defer rows.Close()

		var uuids []string

		for rows.Next() {
			var u string
			require.NoError(t, rows.Scan(&u))
			uuids = append(uuids, u)
		}

		require.NoError(t, rows.Err())
		require.Len(t, uuids, 2)
		require.NotEqual(t, uuids[0], uuids[1])
	})
}

// A unique time.Time column added to a table with rows must be deferred on
// every dialect, not just SQLite (#369 second review). Its zero fill is a
// statement-time function (now() / CURRENT_TIMESTAMP(6) / SYSUTCDATETIME())
// that is evaluated once and gives every row the same timestamp, so the
// non-deferred DEFAULT path fails the unique constraint with a duplicate.
// The decision is type-based: time types defer, only the uuid generator is
// per-row.
type UniqueTimeV1 struct {
	ID   int64
	Name string
}

func (UniqueTimeV1) Configure(b *ant.ModelBuilder[UniqueTimeV1]) { b.Table("unique_times") }

type UniqueTimeV1DB struct {
	ant.Context
	UniqueTimes ant.Table[UniqueTimeV1]
}

type UniqueTimeV2 struct {
	ID   int64
	Name string
	Seen time.Time `ant:"unique"`
}

func (UniqueTimeV2) Configure(b *ant.ModelBuilder[UniqueTimeV2]) { b.Table("unique_times") }

type UniqueTimeV2DB struct {
	ant.Context
	UniqueTimes ant.Table[UniqueTimeV2]
}

func timeDeferredAdd(dialect string) string {
	switch dialect {
	case "postgres":
		return `ALTER TABLE "unique_times" ADD COLUMN "seen" timestamptz`
	case "sqlite":
		return `ALTER TABLE "unique_times" ADD COLUMN "seen" datetime`
	case "mysql", "mariadb":
		return "ALTER TABLE `unique_times` ADD COLUMN `seen` datetime(6)"
	case "sqlserver":
		return `ALTER TABLE [unique_times] ADD [seen] datetime2`
	default:
		return ""
	}
}

func timeDistinctFill(dialect string) string {
	switch dialect {
	case "postgres":
		return "UPDATE unique_times SET seen = timestamp '2026-01-01 00:00:00+00' + (id * interval '1 day');"
	case "mysql", "mariadb":
		return "UPDATE unique_times SET seen = DATE_ADD('2026-01-01 00:00:00', INTERVAL id DAY);"
	case "sqlserver":
		return "UPDATE unique_times SET seen = DATEADD(day, id, CAST('2026-01-01 00:00:00' AS datetime2));"
	case "sqlite":
		return "UPDATE unique_times SET seen = datetime('2026-01-01 00:00:00', '+' || id || ' days');"
	default:
		return ""
	}
}

func TestNewUniqueTimeColumnOnRows(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		add := timeDeferredAdd(p.target.Name)
		require.NotEmpty(t, add, "unknown dialect %q", p.target.Name)

		must[UniqueTimeV1DB](p, "diff", "start")
		must[UniqueTimeV1DB](p, "up")
		p.sql("INSERT INTO unique_times (name) VALUES ('alice'), ('bob')")

		must[UniqueTimeV2DB](p, "diff", "add_seen")
		text := p.read("versions/0002_add_seen.up.sql")

		// The time column takes the nullable-defer shape on every dialect; it
		// must not keep a constant statement-time DEFAULT that duplicates rows.
		require.Contains(t, text, add)
		require.NotContains(t, text, "DEFAULT now()")
		require.NotContains(t, text, "DEFAULT CURRENT_TIMESTAMP")
		require.NotContains(t, text, "DEFAULT SYSUTCDATETIME()")

		var warningLine string

		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "need distinct values for the unique column seen") {
				warningLine = line
			}
		}

		require.Contains(t, warningLine, "-- WARNING:")
		require.Contains(t, warningLine, "UPDATE unique_times SET seen = ...")

		fill := timeDistinctFill(p.target.Name)
		require.NotEmpty(t, fill)
		filled := insertFillAfterAdd(t, text, add)
		// insertFillAfterAdd uses the nick table/column; replace its UPDATE with
		// the dialect-specific time fill.
		filled = strings.Replace(filled, "UPDATE unique_nicks SET nick = name;", fill, 1)
		p.write("versions/0002_add_seen.up.sql", filled)

		must[UniqueTimeV2DB](p, "up")
		require.Contains(t, must[UniqueTimeV2DB](p, "drift"), "No drift")

		var total, distinct int
		require.NoError(t, p.target.DB.QueryRowContext(t.Context(),
			`SELECT COUNT(*), COUNT(DISTINCT seen) FROM unique_times`).Scan(&total, &distinct))

		require.Equal(t, 2, total)
		require.Equal(t, 2, distinct, "existing rows must receive distinct timestamps")
	})
}
