package postgres

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/schema"
)

// Each change that holds a lock while it reads or writes the whole table says
// so, and what to do on a large one (#184).
func TestLockWarning(t *testing.T) {
	d := Dialect.(schema.Provider).Migrations()
	items := schema.Ref{Name: "items"}
	index := &schema.Index{Name: "items_name_idx", Parts: []schema.IndexPart{{Column: "name"}}}
	online := *index
	online.Concurrent = true
	key := &schema.ForeignKey{Name: "items_user_fkey", RefTable: "users"}

	for name, c := range map[string]struct {
		change schema.Change
		want   []string
	}{
		"an index": {
			schema.CreateIndex{Table: items, Index: index},
			[]string{"writes to items wait while items_name_idx is built", "Concurrently()"},
		},
		"an index on a new table": {
			schema.CreateIndex{Table: items, Index: index, New: true}, nil,
		},
		"an online index": {schema.CreateIndex{Table: items, Index: &online}, nil},
		"a unique constraint": {
			schema.AddUnique{Table: items, Key: &schema.Key{Name: "items_name_key"}},
			[]string{"already holds duplicates", "Reads and writes of items wait", "Concurrently()"},
		},
		"a check": {
			schema.AddCheck{Table: items, Check: &schema.Check{Name: "items_qty"}},
			[]string{"NOT VALID", "VALIDATE CONSTRAINT items_qty"},
		},
		"a foreign key": {
			schema.AddForeignKey{Table: items, Key: key},
			[]string{
				"Writes to items and users wait",
				"NOT VALID",
				"VALIDATE CONSTRAINT items_user_fkey",
			},
		},
		"a foreign key of a new table": {
			schema.AddForeignKey{Table: items, Key: key, New: true}, nil,
		},
		"a type": {
			schema.AlterColumn{
				Table: items,
				From:  &schema.Column{Name: "qty", Type: "integer"},
				To:    &schema.Column{Name: "qty", Type: "bigint"},
			},
			[]string{"may fail or lose data", "rewrites the table"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := d.Warning(c.change)

			if c.want == nil {
				require.Empty(t, got)
			}

			for _, want := range c.want {
				require.Contains(t, got, want)
			}
		})
	}
}

func TestRewrites(t *testing.T) {
	for _, c := range []struct {
		from, to string
		want     bool
	}{
		{"integer", "bigint", true},
		{"varchar(10)", "varchar(20)", false},
		{"varchar(20)", "varchar(10)", true},
		{"varchar(20)", "text", false},
		{"text", "varchar(20)", true},
		{"text", "citext", false},
		{"char(4)", "char(8)", true},
		{"numeric(10,2)", "numeric(12,2)", false},
		{"numeric(10,2)", "numeric(12,4)", true},
		{"numeric(10,2)", "numeric", false},
		{"numeric", "numeric(10,2)", true},
		{"timestamp(3) with time zone", "timestamp with time zone", false},
		{"timestamptz(6)", "timestamptz(3)", true},
		{"varchar(10)[]", "varchar(20)[]", true},
	} {
		require.Equal(t, c.want, rewrites(c.from, c.to), "%s to %s", c.from, c.to)
	}
}
