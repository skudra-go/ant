package schema_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/schema"
)

// splitOf returns the SQL of each file that changing from into to is written as.
func splitOf(t *testing.T, from, to *schema.Schema, renames ...string) [][]string {
	t.Helper()

	plan, err := schema.Diff(from, to, renames...)
	require.NoError(t, err)

	parts, err := plan.Split(ddl(t))
	require.NoError(t, err)

	var out [][]string

	for _, part := range parts {
		statements, err := schema.Statements(ddl(t), part)
		require.NoError(t, err)

		out = append(out, statements)
	}

	return out
}

func onlineIndex(name string, unique bool, columns ...string) *schema.Index {
	out := &schema.Index{Name: name, Unique: unique, Concurrent: true}

	for _, c := range columns {
		out.Parts = append(out.Parts, schema.IndexPart{Column: c})
	}

	return out
}

func item(change func(*schema.Table)) *schema.Table {
	t := &schema.Table{
		Name: "items",
		Columns: []*schema.Column{
			{Name: "id", Type: "bigint"},
			{Name: "code", Type: "text"},
		},
		PrimaryKey: &schema.Key{Name: "items_pkey", Columns: []string{"id"}},
	}

	if change != nil {
		change(t)
	}

	return t
}

func tag(change func(*schema.Table)) *schema.Table {
	t := item(change)
	t.Name = "tags"
	t.PrimaryKey = &schema.Key{Name: "tags_pkey", Columns: []string{"id"}}

	return t
}

func TestSplit(t *testing.T) {
	added := &schema.Column{Name: "note", Type: "text", Nullable: true}
	codeIndex := onlineIndex("items_code_idx", false, "code")

	indexed := func(t *schema.Table) { t.Indexes = []*schema.Index{codeIndex} }

	t.Run("a plan with nothing online is one file", func(t *testing.T) {
		got := splitOf(t, of(item(nil)), of(item(func(t *schema.Table) {
			t.Columns = append(t.Columns, added)
		})))
		require.Len(t, got, 1)
	})

	t.Run("so is one with online changes only", func(t *testing.T) {
		got := splitOf(t, of(item(nil)), of(item(indexed)))
		require.Len(t, got, 1)
		require.Contains(t, got[0][1], "CREATE INDEX CONCURRENTLY")
	})

	t.Run("a dropped index goes with the change of its table", func(t *testing.T) {
		got := splitOf(t, of(item(indexed)), of(item(func(t *schema.Table) {
			t.Columns[1] = &schema.Column{Name: "code", Type: "bigint"}
		})))
		require.Len(t, got, 1)
		require.Equal(t, `DROP INDEX "items_code_idx"`, got[0][0], "in the transaction, first")
	})

	t.Run("and goes online when another table changes", func(t *testing.T) {
		got := splitOf(t, of(item(indexed), tag(nil)), of(item(nil), tag(func(t *schema.Table) {
			t.Columns = append(t.Columns, added)
		})))
		require.Len(t, got, 2)
		require.Equal(t, []string{`DROP INDEX CONCURRENTLY IF EXISTS "items_code_idx"`}, got[1])
	})

	t.Run("a name that goes to another index is free by then", func(t *testing.T) {
		got := splitOf(t, of(item(indexed), tag(nil)), of(item(nil), tag(func(t *schema.Table) {
			t.Indexes = []*schema.Index{
				{Name: "items_code_idx", Parts: []schema.IndexPart{{Column: "code"}}},
			}
		})))
		require.Len(t, got, 1)
		require.Equal(t, `DROP INDEX "items_code_idx"`, got[0][0])
		require.Contains(t, got[0][1], `CREATE INDEX "items_code_idx" ON "tags"`)
	})

	t.Run("a foreign key follows the unique index it needs", func(t *testing.T) {
		got := splitOf(t, of(item(nil), tag(nil)), of(
			item(func(t *schema.Table) {
				t.Columns = append(t.Columns, added)
				t.Indexes = []*schema.Index{onlineIndex("items_code_key", true, "code")}
			}),
			tag(func(t *schema.Table) {
				t.ForeignKeys = []*schema.ForeignKey{{
					Name:       "tags_code_fkey",
					Columns:    []string{"code"},
					RefTable:   "items",
					RefColumns: []string{"code"},
				}}
			}),
		))
		require.Len(t, got, 2)
		require.Len(t, got[0], 1)
		require.Contains(t, got[0][0], "ADD COLUMN")
		require.Contains(t, got[1][1], "CREATE UNIQUE INDEX CONCURRENTLY")
		require.Contains(t, got[1][2], "FOREIGN KEY")
	})

	t.Run("a plan that replaces a column stays whole", func(t *testing.T) {
		got := splitOf(t, of(item(nil)), of(item(func(t *schema.Table) {
			t.Columns[1] = &schema.Column{Name: "code", Type: "text", Generated: "id::text"}
			t.Indexes = []*schema.Index{codeIndex}
		})))
		require.Len(t, got, 1)
	})

	t.Run("a hint goes where the column it is about is added", func(t *testing.T) {
		plan, err := schema.Diff(of(item(nil)), of(item(func(t *schema.Table) {
			t.Columns[1] = &schema.Column{Name: "label", Type: "text"}
			t.Indexes = []*schema.Index{onlineIndex("items_id_idx", false, "id")}
		})))
		require.NoError(t, err)
		require.Len(t, plan.Hints, 1)

		parts, err := plan.Split(ddl(t))
		require.NoError(t, err)
		require.Len(t, parts, 2)
		require.Len(t, parts[0].Hints, 1)
		require.Empty(t, parts[1].Hints)
	})

	t.Run("the header says a file of online changes can run again", func(t *testing.T) {
		plan, err := schema.Diff(of(item(nil)), of(item(indexed)))
		require.NoError(t, err)
		text, err := schema.Script(ddl(t), plan)
		require.NoError(t, err)
		require.Contains(t, text, "run repair and up")
		require.NotContains(t, text, "a file of their own")
	})
}
