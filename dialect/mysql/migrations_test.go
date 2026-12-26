package mysql

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

func migrations(t *testing.T, of any) *schema.Dialect {
	t.Helper()

	m, err := schema.Of(of)
	require.NoError(t, err)

	return m
}

// Split cuts at the semicolons outside strings, names, comments and the body
// of a stored routine, whose END IF and END LOOP close what they name and not
// the body.
func TestSplit(t *testing.T) {
	d := migrations(t, Dialect)

	got := d.Runner.Split(d, `
		-- a comment; with a semicolon
		INSERT INTO t (a) VALUES ('it\'s; here'), ("x;y");
		# a hash comment; too
		CREATE TABLE `+"`a;b`"+` (id int); /* block; */
		CREATE PROCEDURE p()
		BEGIN
			IF 1 = 1 THEN
				SELECT CASE WHEN 1 THEN 2 END;
			END IF;
			WHILE 0 DO SELECT 1; END WHILE;
		END;
		SELECT 1`)

	require.Len(t, got, 4, "%q", got)
	require.True(t, strings.HasSuffix(got[0], `INSERT INTO t (a) VALUES ('it\'s; here'), ("x;y")`))
	require.Equal(t, "# a hash comment; too\n\t\tCREATE TABLE `a;b` (id int)", got[1])
	require.True(t, strings.HasPrefix(got[2], "/* block; */\n\t\tCREATE PROCEDURE p()"))
	require.True(t, strings.HasSuffix(got[2], "END WHILE;\n\t\tEND"))
	require.Equal(t, "SELECT 1", got[3])
}

// A DELIMITER line sets the terminator until the next one, as mysqldump writes
// for a trigger or a routine, and the line is not sent to the server (#643).
func TestSplitDelimiter(t *testing.T) {
	d := migrations(t, Dialect)

	got := d.Runner.Split(d, `CREATE TABLE tb (id int, n int);
DELIMITER ;;
CREATE TRIGGER tr BEFORE INSERT ON tb FOR EACH ROW
BEGIN SET NEW.n = 1; END;;
DELIMITER ;
SELECT 1;`)

	require.Equal(
		t,
		[]string{
			"CREATE TABLE tb (id int, n int)",
			"CREATE TRIGGER tr BEFORE INSERT ON tb FOR EACH ROW\nBEGIN SET NEW.n = 1; END",
			"SELECT 1",
		},
		got,
	)

	// The terminators people write by hand. $ can be part of a word, so END$$ is
	// a word and a terminator, and the client ends a statement there whatever the
	// body around it.
	for _, delim := range []string{"$$", "//", "|", ";;"} {
		t.Run(delim, func(t *testing.T) {
			for _, newline := range []string{"\n", "\r\n"} {
				got := d.Runner.Split(d, strings.Join(
					[]string{
						"-- a procedure",
						"delimiter " + delim,
						"CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; END" + delim,
						"CREATE PROCEDURE q() main: BEGIN SELECT 2; END main " + delim,
						"CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.n = NEW.m" + delim,
						"DELIMITER ;",
						"SELECT 3;",
					},
					newline,
				))

				require.Equal(
					t,
					[]string{
						"CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; END",
						"CREATE PROCEDURE q() main: BEGIN SELECT 2; END main",
						"CREATE TRIGGER t BEFORE INSERT ON a FOR EACH ROW SET NEW.n = NEW.m",
						"SELECT 3",
					},
					got,
				)
			}
		})
	}

	// A column of that name is no such line.
	require.Equal(
		t,
		[]string{"CREATE TABLE t (\n\tdelimiter varchar(3),\n\tb int\n)", "SELECT 1"},
		d.Runner.Split(d, "CREATE TABLE t (\n\tdelimiter varchar(3),\n\tb int\n);\nSELECT 1"),
	)
}

// END CASE closes the CASE statement it ends, a nested BEGIN ... END; closes its
// own block, and a word after a dot is a column, so END in NEW.end is no keyword.
// Each of them, read as one, leaves the routine open and the next statement in it (#735).
func TestSplitEndWords(t *testing.T) {
	d := migrations(t, Dialect)

	cases := []struct {
		name, script string
	}{
		{"end case", "CREATE PROCEDURE p(x INT)\nBEGIN\n" +
			"  CASE x WHEN 1 THEN SELECT 1; ELSE SELECT 2; END CASE;\nEND;\n" +
			"INSERT INTO t VALUES (1)"},
		{"nested block", "CREATE PROCEDURE p() BEGIN BEGIN SELECT 1; END; END;\nSELECT 2"},
		{"block in a case", "CREATE PROCEDURE p(x INT)\nBEGIN\n" +
			"  CASE x WHEN 1 THEN BEGIN SELECT CASE WHEN x THEN 1 ELSE 2 END; END; END CASE;\n" +
			"END;\nSELECT 2;"},
		{"column named end", "CREATE TRIGGER tr BEFORE UPDATE ON t FOR EACH ROW " +
			"BEGIN SET NEW.end = 1; END;\nSELECT 2"},
		{
			"comment ending in a period",
			"CREATE PROCEDURE p() BEGIN SELECT 1; -- done.\nEND;\nSELECT 2",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := d.Runner.Split(d, c.script)
			require.Len(t, got, 2, "%q", got)
		})
	}
}

// A dump's version comment is a statement where the server runs it. One it skips
// is not, as the server answers it with error 1065, and neither is a plain
// comment, or a version comment in a string or in a line comment.
func TestSplitVersionComments(t *testing.T) {
	const (
		neither = 0
		my      = 1
		maria   = 2
		both    = my | maria
	)

	for statement, want := range map[string]int{
		"/*! SELECT 1 */":                                  both,
		"/*!50001 SELECT 1 */":                             both,
		"/*!50699 SELECT 1 */":                             both,
		"/*!50700 SELECT 1 */":                             my,
		"/*!80013 SELECT 1 */":                             my,
		"/*!99999 SELECT 1 */":                             neither,
		"/*!100100 SELECT 1 */":                            maria,
		"/*!999999 SELECT 1 */":                            neither,
		"/*M! SELECT 1 */":                                 maria,
		"/*M!50701 SELECT 1 */":                            maria,
		"/*M!100100 SELECT 1 */":                           maria,
		"/*M!999999\\- enable the sandbox */":              neither,
		"/*!50001 */":                                      neither,
		"/* SELECT 1 */":                                   neither,
		"-- /*!50001 SELECT 1 */":                          neither,
		"/*!50001 CREATE*/ /*!50001 VIEW v AS SELECT 1 */": both,
		"SELECT '/*!999999 x*/'":                           both,
	} {
		for flag, of := range map[int]dialect.Dialect{my: Dialect, maria: MariaDB} {
			d := migrations(t, of)

			got := d.Runner.Split(d, statement+";\nSELECT 2;")

			if want&flag == 0 {
				require.Len(t, got, 1, "%s: %s", d.Name, statement)

				continue
			}

			require.Equal(t, []string{statement, "SELECT 2"}, got, d.Name)
		}
	}
}

// A statement that changes a table commits the transaction it runs in, but a
// temporary table's, and a row's change, do not.
func TestImplicitCommit(t *testing.T) {
	d := migrations(t, Dialect)

	for statement, want := range map[string]bool{
		"CREATE TABLE t (id int)":              true,
		"alter table t add column a int":       true,
		"/* why */ DROP INDEX i ON t":          true,
		"RENAME TABLE a TO b":                  true,
		"CREATE TEMPORARY TABLE t (id int)":    false,
		"DROP TEMPORARY TABLE t":               false,
		"INSERT INTO t VALUES (1)":             false,
		"UPDATE t SET a = 'CREATE TABLE x'":    false,
		"-- CREATE TABLE\nDELETE FROM t":       false,
		"SET FOREIGN_KEY_CHECKS = 0":           false,
		"TRUNCATE TABLE t":                     true,
		"/*!50001 CREATE VIEW v AS SELECT 1*/": true,
		"/*!50001 SET sql_notes = 0*/":         false,
		"CREATE PROCEDURE p() BEGIN SELECT 1;": true,
	} {
		require.Equal(t, want, d.Runner.ImplicitCommit(d, statement), statement)
	}
}

// typeName writes a type the one way both servers report it, so that a model's
// type and the database's compare.
func TestTypeName(t *testing.T) {
	for in, want := range map[string]string{
		"INT":                    "int",
		"integer":                "int",
		"int(11)":                "int",
		"bigint(20) unsigned":    "bigint unsigned",
		"BOOLEAN":                "tinyint(1)",
		"tinyint(1)":             "tinyint(1)",
		"tinyint(4)":             "tinyint",
		"numeric(10, 2)":         "decimal(10,2)",
		"VARCHAR(255)":           "varchar(255)",
		"double precision":       "double",
		"enum('A b','c''d')":     "enum('A b','c''d')",
		"ENUM('Draft','Live')":   "enum('Draft','Live')",
		"datetime(6)":            "datetime(6)",
		" character varying(9) ": "varchar(9)",
	} {
		require.Equal(t, want, typeName(in), in)
	}
}

// The values of an enum type are read from its definition.
func TestEnumValues(t *testing.T) {
	require.Equal(t, []string{"a b", "c'd", ""}, enumValues("enum('a b','c''d','')"))
	require.Nil(t, enumValues("varchar(10)"))
}

// A string with a backslash is written in hexadecimal, which reads the same
// whatever sql_mode says about backslashes.
func TestLiteral(t *testing.T) {
	d := migrations(t, Dialect)

	require.Equal(t, "'it''s'", d.Literal("it's"))
	require.Equal(t, "_utf8mb4 X'615c62'", d.Literal(`a\b`))
	require.Equal(t, "1", d.Literal(true))
	require.Equal(t, "NULL", d.Literal(nil))
}

// Expressions are the same however the server printed them: MySQL quotes
// names, wraps the whole in parentheses, and puts a character set before each
// string.
func TestSameExpression(t *testing.T) {
	d := migrations(t, Dialect)

	same := [][2]string{
		{"status IN ('a', 'b')", "(`status` in (_utf8mb4'a',_utf8mb4'b'))"},
		{"now(6)", "CURRENT_TIMESTAMP(6)"},
		{"1.5", "1.50"},
		{"true", "1"},
		{`"x"`, "'x'"},
		{"a + b", "(`a` + `b`)"},
	}

	for _, pair := range same {
		require.True(
			t,
			d.Inspector.SameExpression(d, pair[0], pair[1]),
			"%s = %s",
			pair[0],
			pair[1],
		)
	}

	require.False(t, d.Inspector.SameExpression(d, "a > 1", "a > 2"))
	require.False(t, d.Inspector.SameExpression(d, "'A'", "'a'"))
}

// MySQL's information_schema escapes the quotes of an expression, and
// MariaDB's does not.
func TestStored(t *testing.T) {
	require.Equal(t, "_utf8mb4'x' + 'a\\b'", parts{}.stored(`_utf8mb4\'x\' + \'a\\b\'`))
	require.Equal(t, `'x\'`, parts{maria: true}.stored(`'x\'`))
}

func people() *schema.Schema {
	return &schema.Schema{
		Tables: []*schema.Table{{
			Name: "people",
			Columns: []*schema.Column{
				{Name: "id", Type: "bigint", Identity: true},
				{Name: "name", Type: "varchar(255)"},
				{
					Name:     "bio",
					Type:     "text",
					Nullable: true,
					Default:  "'none'",
				},
				{Name: "born", Type: "datetime(6)", Default: "CURRENT_TIMESTAMP(6)"},
			},
			PrimaryKey: &schema.Key{Name: "people_pkey", Columns: []string{"id"}},
			Uniques:    []*schema.Key{{Name: "people_name_key", Columns: []string{"name"}}},
			Checks:     []*schema.Check{{Name: "people_name_check", Expr: "name <> ''"}},
		}},
	}
}

func script(t *testing.T, d *schema.Dialect, from, to *schema.Schema) string {
	t.Helper()

	plan, err := schema.Diff(from, to)
	require.NoError(t, err)

	schema.Backfill(d, plan)

	out, err := schema.Script(d, plan)
	require.NoError(t, err)

	return out
}

// A table is created with its keys and checks inline, a text column's default
// in parentheses, as MySQL takes it, and a datetime's bare.
func TestCreateTable(t *testing.T) {
	d := migrations(t, Dialect)

	out := script(t, d, nil, people())

	require.Contains(t, out, schema.NoTransaction)

	for _, want := range []string{
		"CREATE TABLE `people` (",
		"`id` bigint NOT NULL AUTO_INCREMENT,",
		"`bio` text NULL DEFAULT ('none'),",
		"`born` datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),",
		"PRIMARY KEY (`id`),",
		"CONSTRAINT `people_name_key` UNIQUE KEY `people_name_key` (`name`),",
		"CONSTRAINT `people_name_check` CHECK (name <> '')",
	} {
		require.Contains(t, out, want)
	}
}

// Only a bare timestamp default takes the column's fractional precision (#566).
func TestTimestampDefaultPrecision(t *testing.T) {
	d := migrations(t, Dialect)
	model := people()
	model.Tables[0].Columns = append(
		model.Tables[0].Columns,
		&schema.Column{Name: "created", Type: "datetime(6)", Default: "CURRENT_TIMESTAMP"},
		&schema.Column{Name: "recorded", Type: "timestamp(3)", Default: "current_timestamp"},
		&schema.Column{Name: "sent", Type: "datetime", Default: "CURRENT_TIMESTAMP"},
		&schema.Column{Name: "updated", Type: "datetime(4)", Default: "NOW"},
	)

	out := script(t, d, nil, model)
	require.Contains(t, out, "`created` datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),")
	require.Contains(t, out, "`recorded` timestamp(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),")
	require.Contains(t, out, "`sent` datetime NOT NULL DEFAULT CURRENT_TIMESTAMP,")
	require.Contains(t, out, "`updated` datetime(4) NOT NULL DEFAULT CURRENT_TIMESTAMP(4),")
}

// A file with only rows to change keeps its transaction, as nothing in it
// commits.
func TestDataKeepsTransaction(t *testing.T) {
	d := migrations(t, Dialect)

	plan := &schema.Plan{}
	out, err := schema.Script(d, plan)
	require.NoError(t, err)
	require.NotContains(t, out, schema.NoTransaction)
}

// Each kind of constraint is dropped and renamed MySQL's way, and MariaDB's
// check its own way; a comment is a MODIFY COLUMN, and a dropped foreign key
// takes the index MySQL made for it along.
func TestConstraints(t *testing.T) {
	for _, of := range []any{Dialect, MariaDB} {
		d := migrations(t, of)

		t.Run(d.Name, func(t *testing.T) {
			to := people()
			to.Tables[0].Uniques = nil
			to.Tables[0].Checks = nil
			to.Tables[0].Columns[1].Comment = "the name"

			out := script(t, d, people(), to)

			require.Contains(t, out, "ALTER TABLE `people` DROP INDEX `people_name_key`;")

			if d.Name == "mariadb" {
				require.Contains(
					t,
					out,
					"ALTER TABLE `people` DROP CONSTRAINT `people_name_check`;",
				)
			} else {
				require.Contains(t, out, "ALTER TABLE `people` DROP CHECK `people_name_check`;")
			}

			require.Contains(
				t,
				out,
				"ALTER TABLE `people` MODIFY COLUMN `name` varchar(255) NOT NULL COMMENT 'the name';",
			)
		})
	}

	d := migrations(t, Dialect)

	pets := func() *schema.Schema {
		s := people()
		s.Tables = append(s.Tables, &schema.Table{
			Name: "pets",
			Columns: []*schema.Column{
				{Name: "id", Type: "bigint"},
				{Name: "owner_id", Type: "bigint"},
			},
			PrimaryKey: &schema.Key{Name: "pets_pkey", Columns: []string{"id"}},
			ForeignKeys: []*schema.ForeignKey{{
				Name:       "pets_owner_id_fkey",
				Columns:    []string{"owner_id"},
				RefTable:   "people",
				RefColumns: []string{"id"},
			}},
		})

		return s
	}

	to := pets()
	to.Tables[1].ForeignKeys = nil

	out := script(t, d, pets(), to)
	require.Contains(t, out, "ALTER TABLE `pets` DROP FOREIGN KEY `pets_owner_id_fkey`;")
	require.Contains(t, out, "DROP INDEX `pets_owner_id_fkey` ON `pets`;")

	// An index that begins with the key's columns serves it, and MySQL made
	// none.
	served := func() *schema.Schema {
		s := pets()
		s.Tables[1].Indexes = []*schema.Index{{
			Name:  "pets_owner_id_idx",
			Parts: []schema.IndexPart{{Column: "owner_id"}, {Column: "id"}},
		}}

		return s
	}

	to = served()
	to.Tables[1].ForeignKeys = nil

	out = script(t, d, served(), to)
	require.Contains(t, out, "DROP FOREIGN KEY")
	require.NotContains(t, out, "DROP INDEX `pets_owner_id_fkey`")
}

// A foreign key takes a new name by being dropped and added again, as MySQL has
// no RENAME CONSTRAINT for it, and it is not a check.
func TestRenameForeignKey(t *testing.T) {
	d := migrations(t, Dialect)

	pets := func() *schema.Schema {
		s := people()
		s.Tables = append(s.Tables, &schema.Table{
			Name: "pets",
			Columns: []*schema.Column{
				{Name: "id", Type: "bigint"},
				{Name: "owner_id", Type: "bigint"},
			},
			PrimaryKey: &schema.Key{Name: "pets_pkey", Columns: []string{"id"}},
			ForeignKeys: []*schema.ForeignKey{{
				Name:       "pets_owner_id_fkey",
				Columns:    []string{"owner_id"},
				RefTable:   "people",
				RefColumns: []string{"id"},
			}},
		})

		return s
	}

	to := pets()
	to.Tables[1].ForeignKeys[0].Name = "pets_owner_fkey"

	out := script(t, d, pets(), to)
	require.Contains(t, out, "ALTER TABLE `pets` DROP FOREIGN KEY `pets_owner_id_fkey`;")
	require.Contains(t, out, "ADD CONSTRAINT `pets_owner_fkey` FOREIGN KEY")
}

// owned is a table whose owner_id points at people by the foreign key key, with
// the indexes given.
func owned(table, key string, indexes ...*schema.Index) *schema.Schema {
	s := people()
	s.Tables = append(s.Tables, &schema.Table{
		Name: table,
		Columns: []*schema.Column{
			{Name: "id", Type: "bigint"},
			{Name: "owner_id", Type: "bigint"},
		},
		PrimaryKey: &schema.Key{Name: table + "_pkey", Columns: []string{"id"}},
		Indexes:    indexes,
		ForeignKeys: []*schema.ForeignKey{{
			Name:       key,
			Columns:    []string{"owner_id"},
			RefTable:   "people",
			RefColumns: []string{"id"},
		}},
	})

	return s
}

// A renamed table takes its foreign key's new name too: the diff renames the
// table first, so the key is found under the table's new name.
func TestRenameForeignKeyOfRenamedTable(t *testing.T) {
	d := migrations(t, Dialect)

	plan, err := schema.Diff(
		owned("orders", "orders_owner_id_fkey"),
		owned("purchases", "purchases_owner_id_fkey"),
		"orders=purchases",
	)
	require.NoError(t, err)

	schema.Backfill(d, plan)

	out, err := schema.Script(d, plan)
	require.NoError(t, err)

	require.Contains(t, out, "RENAME TABLE `orders` TO `purchases`;")
	require.Contains(t, out, "ALTER TABLE `purchases` DROP FOREIGN KEY `orders_owner_id_fkey`;")
	require.Contains(t, out, "ADD CONSTRAINT `purchases_owner_id_fkey` FOREIGN KEY")
}

// MySQL makes an index for a foreign key that no index of the table serves, and
// names it as the key. Renaming the key drops that index only when an index of
// the table serves the new key, which then needs none of its own; and it must
// come after the key is dropped, as MySQL refuses to drop an index a key uses.
func TestRenameForeignKeyIndex(t *testing.T) {
	d := migrations(t, Dialect)

	serving := &schema.Index{
		Name:  "pets_owner_id_idx",
		Parts: []schema.IndexPart{{Column: "owner_id"}},
	}

	for _, tc := range []struct {
		name     string
		from, to *schema.Schema
		drops    bool
	}{
		{
			name:  "new key served",
			from:  owned("pets", "pets_owner_id_fkey"),
			to:    owned("pets", "pets_owner_fkey", serving),
			drops: true,
		},
		{
			name: "new key unserved",
			from: owned("pets", "pets_owner_id_fkey"),
			to:   owned("pets", "pets_owner_fkey"),
		},
		{
			name: "old key served",
			from: owned("pets", "pets_owner_id_fkey", serving),
			to:   owned("pets", "pets_owner_fkey", serving),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := script(t, d, tc.from, tc.to)
			require.Contains(t, out, "ADD CONSTRAINT `pets_owner_fkey` FOREIGN KEY")

			if !tc.drops {
				require.NotContains(t, out, "DROP INDEX `pets_owner_id_fkey`")

				return
			}

			drop := strings.Index(out, "DROP FOREIGN KEY `pets_owner_id_fkey`")
			index := strings.Index(out, "DROP INDEX `pets_owner_id_fkey` ON `pets`;")
			add := strings.Index(out, "ADD CONSTRAINT `pets_owner_fkey`")

			require.NotEqual(t, -1, index)
			require.Less(t, drop, index)
			require.Less(t, index, add)
		})
	}
}

// What MySQL or MariaDB cannot make is refused, and says what and why.
func TestRefused(t *testing.T) {
	with := func(i *schema.Index) *schema.Schema {
		s := people()
		s.Tables[0].Indexes = []*schema.Index{i}

		return s
	}

	for _, c := range []struct {
		of    any
		index *schema.Index
		want  string
	}{
		{Dialect, &schema.Index{Name: "i", Parts: []schema.IndexPart{{Column: "name"}}, Where: "id > 0"}, "partial indexes"},
		{Dialect, &schema.Index{Name: "i", Parts: []schema.IndexPart{{Column: "name"}}, Method: "gin"}, "index method gin"},
		{MariaDB, &schema.Index{Name: "i", Parts: []schema.IndexPart{{Expr: "lower(name)"}}}, "indexes on expressions"},
	} {
		d := migrations(t, c.of)

		plan, err := schema.Diff(people(), with(c.index))
		require.NoError(t, err)

		_, err = schema.Script(d, plan)
		require.ErrorIs(t, err, schema.ErrUnsupported)
		require.ErrorContains(t, err, c.want)
	}

	d := migrations(t, Dialect)

	_, err := d.Types.NextValue(d, "s")
	require.ErrorIs(t, err, schema.ErrUnsupported)

	_, err = d.Runner.Guarded(d, "1 = 1", "SELECT 1")
	require.ErrorIs(t, err, schema.ErrUnsupported)
}

// MySQL takes an index on an expression in parentheses of its own.
func TestExpressionIndex(t *testing.T) {
	d := migrations(t, Dialect)

	s := people()
	s.Tables[0].Indexes = []*schema.Index{{
		Name:  "people_lower_idx",
		Parts: []schema.IndexPart{{Expr: "lower(name)", Desc: true}},
	}}

	out := script(t, d, people(), s)
	require.Contains(t, out, "CREATE INDEX `people_lower_idx` ON `people` ((lower(name)) DESC);")
}

// priced is a table whose price a check, an index on an expression, a default and
// a generated column read, and a receipt that refers to its number.
func priced(price, number string) *schema.Schema {
	return &schema.Schema{
		Tables: []*schema.Table{
			{
				Name: "lines",
				Columns: []*schema.Column{
					{Name: number, Type: "bigint"},
					{Name: price, Type: "bigint"},
					{Name: "asked", Type: "bigint", Default: "(" + price + " * 3)"},
					{Name: "total", Type: "bigint", Generated: price + " * 2"},
				},
				PrimaryKey: &schema.Key{Name: "lines_pkey", Columns: []string{number}},
				Checks: []*schema.Check{
					{Name: "lines_price_check", Expr: price + " >= 0"},
					{Name: "lines_total_check", Expr: "total < 9"},
				},
				Indexes: []*schema.Index{
					{
						Name:  "lines_abs_idx",
						Parts: []schema.IndexPart{{Expr: "abs(" + price + ")"}},
					},
					{Name: "lines_total_idx", Parts: []schema.IndexPart{{Column: "total"}}},
				},
			},
			{
				Name:    "receipts",
				Columns: []*schema.Column{{Name: "line", Type: "bigint"}},
				Indexes: []*schema.Index{
					{Name: "receipts_line_idx", Parts: []schema.IndexPart{{Column: "line"}}},
				},
				ForeignKeys: []*schema.ForeignKey{{
					Name:       "receipts_line_fkey",
					Columns:    []string{"line"},
					RefTable:   "lines",
					RefColumns: []string{number},
				}},
			},
		},
	}
}

// MySQL refuses to rename a column while something reads it, unless the same
// statement writes that again. What does not read it is left alone.
func TestRenamedColumnTakesWhatReadsIt(t *testing.T) {
	d := migrations(t, Dialect)

	renamed := func(t *testing.T, d *schema.Dialect, to *schema.Schema, renames ...string) string {
		t.Helper()

		plan, err := schema.Diff(priced("price", "id"), to, renames...)
		require.NoError(t, err)

		out, err := schema.Script(d, plan)
		require.NoError(t, err)

		return out
	}

	t.Run("one statement", func(t *testing.T) {
		out := renamed(t, d, priced("cost", "id"), "lines.price=cost")

		require.Contains(t, out, strings.Join(
			[]string{
				"ALTER TABLE `lines`",
				"    DROP CHECK `lines_price_check`,",
				"    DROP INDEX `lines_abs_idx`,",
				"    RENAME COLUMN `price` TO `cost`,",
				"    MODIFY COLUMN `asked` bigint NOT NULL DEFAULT (cost * 3),",
				"    MODIFY COLUMN `total` bigint GENERATED ALWAYS AS (cost * 2) STORED NOT NULL,",
				"    ADD CONSTRAINT `lines_price_check` CHECK (cost >= 0),",
				"    ADD INDEX `lines_abs_idx` ((abs(cost)));",
			},
			"\n",
		))

		require.Equal(t, 1, strings.Count(out, "ALTER TABLE"), out)
	})

	// Only a default is written again without reading the table or copying it.
	t.Run("warns when writes wait", func(t *testing.T) {
		for name, keep := range map[string]func(t *schema.Table){
			"check": func(t *schema.Table) {
				t.Indexes, t.Columns = nil, t.Columns[:2]
			},
			"generated column": func(t *schema.Table) {
				t.Indexes, t.Checks, t.Columns = nil, nil, slices.Delete(t.Columns, 2, 3)
			},
			"index": func(t *schema.Table) {
				t.Indexes, t.Checks, t.Columns = t.Indexes[:1], nil, t.Columns[:2]
			},
			"default": func(t *schema.Table) {
				t.Indexes, t.Checks, t.Columns = nil, nil, t.Columns[:3]
			},
		} {
			from, to := priced("price", "id"), priced("cost", "id")
			keep(from.Tables[0])
			keep(to.Tables[0])

			plan, err := schema.Diff(from, to, "lines.price=cost")
			require.NoError(t, err, name)

			out, err := schema.Script(d, plan)
			require.NoError(t, err, name)

			require.Contains(t, out, "RENAME COLUMN `price` TO `cost`", name)
			require.Equal(t, 1, strings.Count(out, "ALTER TABLE"), "%s:\n%s", name, out)

			require.Equal(
				t,
				name != "default",
				strings.Contains(out, "writes to it wait"),
				"%s:\n%s",
				name,
				out,
			)
		}
	})

	// MySQL renames a column that a foreign key points at only in place (error
	// 1846), and it copies the table to add a check.
	t.Run("three under a foreign key", func(t *testing.T) {
		out := renamed(t, d, priced("cost", "number"), "lines.price=cost", "lines.id=number")
		at := 0

		for _, want := range []string{
			"ALTER TABLE `lines`\n    DROP CHECK `lines_price_check`,\n    DROP INDEX `lines_abs_idx`,\n" +
				"    MODIFY COLUMN `asked` bigint NOT NULL,\n    MODIFY COLUMN `total` bigint NOT NULL;",
			"ALTER TABLE `lines`\n    RENAME COLUMN `price` TO `cost`,\n" +
				"    RENAME COLUMN `id` TO `number`;",
			"ALTER TABLE `lines`\n    MODIFY COLUMN `asked` bigint NOT NULL DEFAULT (cost * 3),\n",
		} {
			i := strings.Index(out[at:], want)
			require.GreaterOrEqual(t, i, 0, "%q is missing, or out of order, in:\n%s", want, out)

			at += i + len(want)
		}

		require.Equal(t, 3, strings.Count(out, "ALTER TABLE"), out)
	})

	// The plan drops the check and changes the generated column, once each.
	t.Run("with the plan's own changes", func(t *testing.T) {
		to := priced("cost", "id")
		to.Tables[0].Checks = to.Tables[0].Checks[1:]
		to.Tables[0].Indexes[0].Name = "lines_cost_idx"
		to.Tables[0].Column("total").Generated = "cost * 4"

		out := renamed(t, d, to, "lines.price=cost")

		require.Equal(t, 1, strings.Count(out, "lines_price_check"), out)
		require.Equal(t, 1, strings.Count(out, "lines_abs_idx"), out)
		require.Equal(t, 1, strings.Count(out, "`lines_cost_idx`"), out)
		require.Contains(t, out, "    MODIFY COLUMN `total` bigint NOT NULL;")
		require.Contains(t, out, "(cost * 4)")
		require.NotContains(t, out, "(cost * 2)")
	})

	t.Run("nothing reads it", func(t *testing.T) {
		out := renamed(t, d, priced("price", "number"), "lines.id=number")

		require.Contains(t, out, "ALTER TABLE `lines` RENAME COLUMN `id` TO `number`;")
		require.Equal(t, 1, strings.Count(out, "ALTER TABLE"), out)
	})

	t.Run("MariaDB follows it", func(t *testing.T) {
		out := renamed(t, migrations(t, MariaDB), priced("cost", "id"), "lines.price=cost")

		require.Contains(t, out, "ALTER TABLE `lines` RENAME COLUMN `price` TO `cost`;")
		require.Equal(t, 1, strings.Count(out, "ALTER TABLE"), out)
	})
}

// A required column is added with its zero value as a default that fills the
// rows there, and the default is then dropped.
func TestBackfill(t *testing.T) {
	d := migrations(t, Dialect)

	to := people()
	to.Tables[0].Columns = append(to.Tables[0].Columns, &schema.Column{Name: "age", Type: "int"})

	out := script(t, d, people(), to)
	require.Contains(t, out, "ALTER TABLE `people` ADD COLUMN `age` int NOT NULL DEFAULT 0;")
	require.Contains(t, out, "ALTER TABLE `people` ALTER COLUMN `age` DROP DEFAULT;")
}

// withKey returns a table with a slug column of the given type and collation.
func withKey(
	kind, collation string,
	uniques []*schema.Key,
	indexes []*schema.Index,
) *schema.Schema {
	return &schema.Schema{
		Tables: []*schema.Table{{
			Name: "articles",
			Columns: []*schema.Column{
				{Name: "id", Type: "bigint", Identity: true},
				{Name: "slug", Type: kind, Collation: collation},
				{Name: "place", Type: "varchar(255)"},
			},
			PrimaryKey: &schema.Key{Name: "articles_pkey", Columns: []string{"id"}},
			Uniques:    uniques,
			Indexes:    indexes,
		}},
	}
}

// A key the server refuses is refused when the migration is written, as up would
// leave the table without it (#476). MariaDB takes a unique key of any length,
// and cuts a plain index that is too long.
func TestKeyLengths(t *testing.T) {
	unique := func(columns ...string) []*schema.Key {
		return []*schema.Key{{Name: "articles_slug_key", Columns: columns}}
	}

	index := func(columns ...string) []*schema.Index {
		i := &schema.Index{Name: "articles_slug_idx"}

		for _, column := range columns {
			i.Parts = append(i.Parts, schema.IndexPart{Column: column})
		}

		return []*schema.Index{i}
	}

	for name, c := range map[string]struct {
		schema  *schema.Schema
		mysql   string
		mariadb string
	}{
		"an index on text": {
			schema: withKey("text", "", nil, index("slug")),
			mysql:  "only a prefix of a text column",
		},
		"an index on text and another column": {
			schema:  withKey("text", "", nil, index("slug", "place")),
			mysql:   "only a prefix of a text column",
			mariadb: "at most 3072 bytes",
		},
		"a unique text": {
			schema: withKey("longtext", "", unique("slug"), nil),
			mysql:  "only a prefix of a longtext column",
		},
		"a unique varchar(1000)": {
			schema: withKey("varchar(1000)", "", unique("slug"), nil),
			mysql:  "at most 3072 bytes",
		},
		"an index on varchar(1000)": {
			schema: withKey("varchar(1000)", "", nil, index("slug")),
			mysql:  "at most 3072 bytes",
		},
		"the longest that fits": {
			schema: withKey("varchar(768)", "", unique("slug"), index("slug")),
		},
		"one more": {
			schema: withKey("varchar(769)", "utf8mb4_bin", unique("slug"), nil),
			mysql:  "at most 3072 bytes",
		},
		"two columns together": {
			schema:  withKey("varchar(600)", "", nil, index("slug", "place")),
			mysql:   "at most 3072 bytes",
			mariadb: "at most 3072 bytes",
		},
		"one byte a character": {
			schema: withKey("varchar(3000)", "latin1_bin", unique("slug"), nil),
		},
		"a character set in the type": {
			schema: withKey("varchar(3000) character set latin1", "", unique("slug"), nil),
		},
		"bytes": {
			schema: withKey("varbinary(3072)", "", unique("slug"), nil),
		},
	} {
		for of, want := range map[any]string{Dialect: c.mysql, MariaDB: c.mariadb} {
			d := migrations(t, of)

			plan, err := schema.Diff(nil, c.schema)
			require.NoError(t, err)

			_, err = schema.Script(d, plan)

			if want == "" {
				require.NoError(t, err, "%s on %s", name, d.Name)

				continue
			}

			require.ErrorIs(t, err, schema.ErrUnsupported, "%s on %s", name, d.Name)
			require.ErrorContains(t, err, want, "%s on %s", name, d.Name)
		}
	}

	t.Run("a column that grows under its key", func(t *testing.T) {
		plan, err := schema.Diff(
			withKey("varchar(100)", "", unique("slug"), nil),
			withKey("text", "", unique("slug"), nil),
		)
		require.NoError(t, err)

		_, err = schema.Script(migrations(t, Dialect), plan)
		require.ErrorContains(t, err, "articles_slug_key")
	})

	t.Run("a key that was there already is left alone", func(t *testing.T) {
		from := withKey("varchar(1000)", "", unique("slug"), nil)
		to := withKey("varchar(1000)", "", unique("slug"), index("place"))

		plan, err := schema.Diff(from, to)
		require.NoError(t, err)

		_, err = schema.Script(migrations(t, Dialect), plan)
		require.NoError(t, err)
	})
}
