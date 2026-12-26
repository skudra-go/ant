package sqlserver

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/schema"
)

func migrations(t *testing.T) *schema.Dialect {
	t.Helper()

	m, err := schema.Of(Dialect)
	require.NoError(t, err)

	return m
}

// Split cuts at the semicolons outside strings, names, comments (which nest in
// T-SQL) and BEGIN ... END blocks, and at GO lines. A procedure runs to the
// next GO, since SQL Server takes the rest of the batch as its body. BEGIN
// TRANSACTION starts no block, and END TRY does not close a CASE.
func TestSplit(t *testing.T) {
	d := migrations(t)

	got := d.Runner.Split(d, `
		-- a comment; with a semicolon
		INSERT INTO t (a) VALUES (N'it''s; here'), ('x;y');
		/* outer /* inner; */ still; */ CREATE TABLE [a;b] (id int);
		IF 1 = 1
		BEGIN
			SELECT CASE WHEN 1 = 1 THEN 2 END;
			BEGIN TRY SELECT 1; END TRY
			BEGIN CATCH THROW; END CATCH
		END;
		BEGIN TRANSACTION;
		CREATE PROCEDURE p AS
			SELECT 1;
			SELECT 2;
GO
		SELECT "x;y"
go
		SELECT 3`)

	require.Len(t, got, 7, "%q", got)
	require.True(t, strings.HasSuffix(got[0], `INSERT INTO t (a) VALUES (N'it''s; here'), ('x;y')`))
	require.Equal(t, "/* outer /* inner; */ still; */ CREATE TABLE [a;b] (id int)", got[1])
	require.True(t, strings.HasPrefix(got[2], "IF 1 = 1"))
	require.True(t, strings.HasSuffix(got[2], "END CATCH\n\t\tEND"))
	require.Equal(t, "BEGIN TRANSACTION", got[3])
	require.True(t, strings.HasPrefix(got[4], "CREATE PROCEDURE p AS"))
	require.True(t, strings.HasSuffix(got[4], "SELECT 2;"))
	require.Equal(t, `SELECT "x;y"`, got[5])
	require.Equal(t, "SELECT 3", got[6])
}

// A GO line takes a comment and a count, which runs the whole batch that many
// times, as SQL Server's tools do. Anything else on the line is not a separator.
func TestSplitGoLines(t *testing.T) {
	d := migrations(t)

	for script, want := range map[string][]string{
		"SELECT 1\nGO -- end of batch\nSELECT 2": {"SELECT 1", "SELECT 2"},
		"SELECT 1\nGO\t-- tab\nSELECT 2":         {"SELECT 1", "SELECT 2"},
		"SELECT 1\r\nGO 2 -- twice\r\nSELECT 2":  {"SELECT 1", "SELECT 1", "SELECT 2"},
		"SELECT 1\nGO 3":                         {"SELECT 1", "SELECT 1", "SELECT 1"},
		"SELECT 1;\nGO 2\nSELECT 2":              {"SELECT 1", "SELECT 1", "SELECT 2"},
		"SELECT 0\nGO\nSELECT 1; SELECT 2\nGO 2\nSELECT 3": {
			"SELECT 0", "SELECT 1", "SELECT 2", "SELECT 1", "SELECT 2", "SELECT 3",
		},
		"SELECT 0\nGO\nSELECT 1; SELECT 2\nGO 0\nSELECT 3":     {"SELECT 0", "SELECT 3"},
		"CREATE VIEW v AS SELECT 1;\nGO 0\nSELECT 1; SELECT 2": {"SELECT 1", "SELECT 2"},
		"SELECT 1\nGO 2 3":              {"SELECT 1\nGO 2 3"},
		"SELECT 1\nGO +2":               {"SELECT 1\nGO +2"},
		"SELECT 1\nGO--glued\nSELECT 2": {"SELECT 1", "SELECT 2"},
		"SELECT 1\nGO 70000":            {"SELECT 1\nGO 70000"},
		"SELECT 1 AS\nGOAL":             {"SELECT 1 AS\nGOAL"},
		"SELECT '\nGO 2\n'":             {"SELECT '\nGO 2\n'"},
	} {
		require.Equal(t, want, d.Runner.Split(d, script), "%q", script)
	}
}

// typeName writes a type the one way SQL Server reports it, so that a model's
// type and the database's compare.
func TestTypeName(t *testing.T) {
	for in, want := range map[string]string{
		"INT":                             "int",
		"integer":                         "int",
		"NVARCHAR (255)":                  "nvarchar(255)",
		"nvarchar":                        "nvarchar(1)",
		"nvarchar(max)":                   "nvarchar(max)",
		"decimal":                         "decimal(18,0)",
		"DECIMAL(20, 0)":                  "decimal(20,0)",
		"dec(10,2)":                       "decimal(10,2)",
		"double precision":                "float",
		"float(24)":                       "real",
		"datetime2(7)":                    "datetime2",
		"datetime2(3)":                    "datetime2(3)",
		"rowversion":                      "timestamp",
		" national character varying(9) ": "nvarchar(9)",
	} {
		require.Equal(t, want, typeName(in), in)
	}
}

// A string is written N'...', which holds any text, and a bool as a bit holds
// it.
func TestLiteral(t *testing.T) {
	d := migrations(t)

	require.Equal(t, "N'it''s'", d.Literal("it's"))
	require.Equal(t, "N'Ā'", d.Literal("Ā"))
	require.Equal(t, "1", d.Literal(true))
	require.Equal(t, "0", d.Literal(false))
	require.Equal(t, "NULL", d.Literal(nil))
	require.Equal(t, "7", d.Literal(7))
}

// Expressions are the same however the server printed them: SQL Server quotes
// names, wraps the whole in parentheses, writes IN as a chain of OR, and
// stores CURRENT_TIMESTAMP as getdate().
func TestSameExpression(t *testing.T) {
	d := migrations(t)

	same := [][2]string{
		{"status IN ('a','b')", "([status]=N'b' OR [status]=N'a')"},
		{"CURRENT_TIMESTAMP", "(getdate())"},
		{"((1.5))", "1.50"},
		{"true", "((1))"},
		{"N'x'", "('x')"},
		{"score >= 0", "([score]>=(0))"},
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

	require.False(
		t,
		d.Inspector.SameExpression(d, "status IN ('a','b')", "([status]=N'a' OR [status]=N'c')"),
	)

	require.False(
		t,
		d.Inspector.SameExpression(d, "status IN ('a','b')", "([status]=N'a' AND [other]=N'b')"),
	)
}

// A computed column is written CAST(e AS type), and SQL Server stores it as a
// CONVERT, which the inspector takes off again.
func TestUnconverted(t *testing.T) {
	require.Equal(t, "[n]+(1)", unconverted("(CONVERT([bigint],[n]+(1)))", "bigint"))
	require.Equal(t, "[n]+(1)", unconverted("(CONVERT([bigint],[n]+(1),0))", "bigint"))

	require.Equal(
		t,
		"upper([a])",
		unconverted("(CONVERT([nvarchar](20),upper([a])))", "nvarchar(20)"),
	)

	// Another type, or no CONVERT, is left as it is.
	require.Equal(t, "(CONVERT([int],[n]))", unconverted("(CONVERT([int],[n]))", "bigint"))
	require.Equal(t, "([n]+(1))", unconverted("([n]+(1))", "bigint"))
}

// A column that changes its type cannot have an index on it as it changes, so
// the script drops the index first and makes it again after.
func TestScriptRemakesAnIndexAroundAColumnChange(t *testing.T) {
	d := migrations(t)

	before := &schema.Schema{
		Tables: []*schema.Table{
			{
				Name: "gauges",
				Columns: []*schema.Column{
					{Name: "id", Type: "bigint", Identity: true},
					{Name: "score", Type: "int"},
					{Name: "label", Type: "nvarchar(20)", Default: "N'x'"},
				},
				PrimaryKey: &schema.Key{Name: "gauges_pkey", Columns: []string{"id"}},
				Indexes: []*schema.Index{
					{Name: "gauges_score_idx", Parts: []schema.IndexPart{{Column: "score"}}},
				},
			},
		},
	}

	after := before.Clone()
	after.Tables[0].Columns[1].Type = "bigint"
	after.Tables[0].Columns[2].Type = "nvarchar(40)"

	plan, err := schema.Diff(before, after)
	require.NoError(t, err)

	script, err := schema.Script(d, plan)
	require.NoError(t, err)

	order := []string{
		"DROP INDEX [gauges_score_idx] ON [gauges]",
		"ALTER TABLE [gauges] ALTER COLUMN [score] bigint NOT NULL",
		"sys.default_constraints",
		"ALTER TABLE [gauges] ALTER COLUMN [label] nvarchar(40) NOT NULL",
		"ALTER TABLE [gauges] ADD DEFAULT (N'x') FOR [label]",
		"CREATE INDEX [gauges_score_idx] ON [gauges] ([score])",
	}

	at := 0

	for _, want := range order {
		i := strings.Index(script[at:], want)
		require.GreaterOrEqual(t, i, 0, "%q is missing, or out of order, in:\n%s", want, script)

		at += i + len(want)
	}

	require.NotContains(t, script, "gauges_pkey", "the key's column does not change")
}

// Guarded runs each statement in an EXEC of its own, all in one transaction,
// and the whole is one statement to Split.
func TestGuarded(t *testing.T) {
	d := migrations(t)

	text, err := d.Runner.Guarded(
		d,
		"1 = 1",
		"DECLARE @x int = 1\nSELECT @x;\nCREATE VIEW v AS SELECT 'it''s' AS a",
		"INSERT INTO h (v) VALUES (N'1')",
	)
	require.NoError(t, err)

	require.Equal(
		t,
		"IF 1 = 1\nBEGIN\n"+
			"    BEGIN TRY\n        BEGIN TRANSACTION\n"+
			"        EXEC(N'DECLARE @x int = 1\nSELECT @x')\n"+
			"        EXEC(N'CREATE VIEW v AS SELECT ''it''''s'' AS a')\n"+
			"        EXEC(N'INSERT INTO h (v) VALUES (N''1'')')\n"+
			"        COMMIT TRANSACTION\n    END TRY\n"+
			"    BEGIN CATCH\n        IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION;\n        THROW;\n    END CATCH\n"+
			"END",
		text,
	)

	require.Len(t, d.Runner.Split(d, text+";\nSELECT 1"), 2)
}

// The rows a table holds take the default of a column added to it, as they do on
// the other databases, whether the column stays nullable or not.
func TestAddedColumnFillsRowsWithItsDefault(t *testing.T) {
	d := migrations(t)
	users := schema.Ref{Name: "users"}

	for name, c := range map[string]struct {
		column schema.Column
		owner  *schema.Ref
		want   string
	}{
		"nullable": {
			schema.Column{
				Name:     "n",
				Type:     "int",
				Nullable: true,
				Default:  "2",
			},
			nil,
			"ALTER TABLE [users] ADD [n] int NULL DEFAULT (2) WITH VALUES",
		},
		"not null": {
			schema.Column{Name: "n", Type: "int", Default: "2"},
			nil,
			"ALTER TABLE [users] ADD [n] int NOT NULL DEFAULT (2)",
		},
		"nullable with no default": {
			schema.Column{Name: "n", Type: "int", Nullable: true},
			nil,
			"ALTER TABLE [users] ADD [n] int NULL",
		},
		"not null after its rows are filled": {
			schema.Column{Name: "n", Type: "int", Default: "2"},
			&schema.Ref{Name: "teams"},
			"ALTER TABLE [users] ADD [n] int NULL DEFAULT (2) WITH VALUES",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := parts{}.addColumn(d, schema.AddColumn{
				Table:      users,
				Column:     &c.column,
				References: c.owner,
			})

			require.Equal(t, c.want, got[0])
		})
	}
}

// SQL Server refuses to rename a column that a check or a filtered index reads,
// so they go before the rename and come back after it, under their new names,
// and what the plan had to say of them is not done twice. The index on the column
// goes too, as the column also changes its type.
func TestRenamedColumnRemakesWhatReadsIt(t *testing.T) {
	d := migrations(t)

	before := &schema.Schema{
		Tables: []*schema.Table{
			{
				Name: "gauges",
				Columns: []*schema.Column{
					{Name: "score", Type: "int"},
					{Name: "label", Type: "int"},
				},
				Checks: []*schema.Check{
					{Name: "gauges_label_check", Expr: "[label] > 0"},
					{Name: "gauges_score_check", Expr: "[score] > 0"},
					{Name: "gauges_score_old_check", Expr: "[score] < 9"},
				},
				Indexes: []*schema.Index{
					{
						Name:  "gauges_open_idx",
						Parts: []schema.IndexPart{{Column: "label"}},
						Where: "[score] > 5",
					},
					{Name: "gauges_score_idx", Parts: []schema.IndexPart{{Column: "score"}}},
				},
			},
		},
	}

	after := before.Clone()
	table := after.Tables[0]
	table.Columns[0].Name, table.Columns[0].Type = "points", "bigint"

	table.Checks = []*schema.Check{
		{Name: "gauges_label_check", Expr: "[label] > 0"},
		{Name: "gauges_points_check", Expr: "[points] > 0"},
	}

	table.Indexes = []*schema.Index{
		{
			Name:  "gauges_open_idx",
			Parts: []schema.IndexPart{{Column: "label"}},
			Where: "[points] > 5",
		},
		{Name: "gauges_points_idx", Parts: []schema.IndexPart{{Column: "points"}}},
	}

	plan, err := schema.Diff(before, after, "gauges.score=points")
	require.NoError(t, err)

	script, err := schema.Script(d, plan)
	require.NoError(t, err)

	at := 0

	for _, want := range []string{
		"DROP INDEX [gauges_open_idx]",
		"DROP INDEX [gauges_score_idx]",
		"DROP CONSTRAINT [gauges_score_check]",
		"DROP CONSTRAINT [gauges_score_old_check]",
		"EXEC sp_rename N'[gauges].[score]', N'points', N'COLUMN'",
		"ALTER COLUMN [points] bigint",
		"CREATE INDEX [gauges_open_idx] ON [gauges] ([label]) WHERE [points] > 5",
		"CREATE INDEX [gauges_points_idx] ON [gauges] ([points])",
		"ADD CONSTRAINT [gauges_points_check] CHECK ([points] > 0)",
	} {
		i := strings.Index(script[at:], want)
		require.GreaterOrEqual(t, i, 0, "%q is missing, or out of order, in:\n%s", want, script)
		require.Equal(t, 1, strings.Count(script, want), "%q in:\n%s", want, script)

		at += i + len(want)
	}

	require.NotContains(t, script, "gauges_label_check")
	require.NotContains(t, script, "sp_rename N'[gauges_score_check]'")
	require.NotContains(t, script, "sp_rename N'[gauges].[gauges_score_idx]'")
}

// SQL Server changes nothing about a computed column, so one that reads a renamed
// column is dropped and added again, with its comment, the index and the key on
// it, and the foreign key that points at it, which comes back last.
func TestRenamedColumnRemakesTheComputedColumnThatReadsIt(t *testing.T) {
	d := migrations(t)

	lines := func(price string) *schema.Schema {
		return &schema.Schema{
			Tables: []*schema.Table{
				{
					Name: "lines",
					Columns: []*schema.Column{
						{Name: price, Type: "bigint"},
						{Name: "note", Type: "int"},
						{
							Name:      "total",
							Type:      "bigint",
							Generated: "[" + price + "] * 2",
							Comment:   "what it costs",
						},
					},
					Uniques: []*schema.Key{{Name: "lines_total_key", Columns: []string{"total"}}},
					Indexes: []*schema.Index{
						{Name: "lines_note_idx", Parts: []schema.IndexPart{{Column: "note"}}},
						{Name: "lines_total_idx", Parts: []schema.IndexPart{{Column: "total"}}},
					},
				},
				{
					Name:    "receipts",
					Columns: []*schema.Column{{Name: "paid", Type: "bigint"}},
					ForeignKeys: []*schema.ForeignKey{{
						Name:       "receipts_paid_fkey",
						Columns:    []string{"paid"},
						RefTable:   "lines",
						RefColumns: []string{"total"},
					}},
				},
			},
		}
	}

	plan, err := schema.Diff(lines("price"), lines("cost"), "lines.price=cost")
	require.NoError(t, err)

	script, err := schema.Script(d, plan)
	require.NoError(t, err)

	at := 0

	for _, want := range []string{
		"DROP CONSTRAINT [receipts_paid_fkey]",
		"DROP INDEX [lines_total_idx]",
		"DROP CONSTRAINT [lines_total_key]",
		"ALTER TABLE [lines] DROP COLUMN [total]",
		"EXEC sp_rename N'[lines].[price]', N'cost', N'COLUMN'",
		"ALTER TABLE [lines] ADD [total] AS CAST(([cost] * 2) AS bigint) PERSISTED NOT NULL",
		"sp_addextendedproperty @name = N'MS_Description', @value = N'what it costs'",
		"CREATE INDEX [lines_total_idx] ON [lines] ([total])",
		"ADD CONSTRAINT [lines_total_key] UNIQUE ([total])",
		"ADD CONSTRAINT [receipts_paid_fkey] FOREIGN KEY ([paid])",
	} {
		i := strings.Index(script[at:], want)
		require.GreaterOrEqual(t, i, 0, "%q is missing, or out of order, in:\n%s", want, script)
		require.Equal(t, 1, strings.Count(script, want), "%q in:\n%s", want, script)

		at += i + len(want)
	}

	require.NotContains(t, script, "lines_note_idx")
}

// A default that is a single string literal is written with N, so SQL Server
// keeps its accents. Other expressions stay as they are (#737).
func TestDefaultTextKeepsItsAccents(t *testing.T) {
	for def, want := range map[string]string{
		"'Rīga'":            "(N'Rīga')",
		" 'it''s' ":         "(N'it''s')",
		"N'Rīga'":           "(N'Rīga')",
		"n'x'":              "(n'x')",
		"''":                "(N'')",
		"'a' + 'b'":         "('a' + 'b')",
		"lower('Rīga')":     "(lower('Rīga'))",
		"2":                 "(2)",
		"CURRENT_TIMESTAMP": "(CURRENT_TIMESTAMP)",
	} {
		got := defaultValue(&schema.Column{Name: "city", Type: "nvarchar(50)", Default: def})
		require.Equal(t, want, got, def)
	}
}
