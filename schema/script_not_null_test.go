package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUniqueSingleColumnDetection pins the matching behind the deferred
// NOT NULL shape: only a unique constraint or index whose sole column is the
// new column qualifies (#304). Composite keys, non-unique indexes and other
// tables/columns keep the zero-value backfill path.
func TestUniqueSingleColumnDetection(t *testing.T) {
	column := &Column{Name: "nick"}
	table := Ref{Name: "users"}

	tests := []struct {
		name string
		add  AddColumn
		plan *Plan
		want bool
	}{
		{
			name: "single column AddUnique",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					AddColumn{Table: table, Column: column},
					AddUnique{Table: table, Key: &Key{Columns: []string{"nick"}}},
				},
			},
			want: true,
		},
		{
			name: "single column unique CreateIndex",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					AddColumn{Table: table, Column: column},
					CreateIndex{
						Table: table,
						Index: &Index{Unique: true, Parts: []IndexPart{{Column: "nick"}}},
					},
				},
			},
			want: true,
		},
		{
			name: "partial unique index keeps zero fill",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					AddColumn{Table: table, Column: column},
					CreateIndex{
						Table: table,
						Index: &Index{
							Unique: true,
							Where:  "nick IS NOT NULL",
							Parts:  []IndexPart{{Column: "nick"}},
						},
					},
				},
			},
			want: false,
		},
		{
			name: "composite AddUnique keeps zero fill",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					AddUnique{Table: table, Key: &Key{Columns: []string{"nick", "name"}}},
				},
			},
			want: false,
		},
		{
			name: "composite unique index keeps zero fill",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					CreateIndex{
						Table: table,
						Index: &Index{
							Unique: true,
							Parts:  []IndexPart{{Column: "nick"}, {Column: "name"}},
						},
					},
				},
			},
			want: false,
		},
		{
			name: "non-unique index does not qualify",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					CreateIndex{
						Table: table,
						Index: &Index{Unique: false, Parts: []IndexPart{{Column: "nick"}}},
					},
				},
			},
			want: false,
		},
		{
			name: "unique on another table",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					AddUnique{Table: Ref{Name: "other"}, Key: &Key{Columns: []string{"nick"}}},
				},
			},
			want: false,
		},
		{
			name: "unique on another column",
			add:  AddColumn{Table: table, Column: column},
			plan: &Plan{
				Changes: []Change{
					AddUnique{Table: table, Key: &Key{Columns: []string{"other"}}},
				},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, uniqueSingleColumn(tt.plan, tt.add))
		})
	}
}

// TestConstantZeroFill pins the #369 review boundary: every zero fill is shared
// by the rows and needs the deferred unique shape except the uuid generator,
// whose values are per-row. The decision is type-based, so parenthesised
// statement-time fills (now(), CURRENT_TIMESTAMP(6), SYSUTCDATETIME()) are
// still constant.
func TestConstantZeroFill(t *testing.T) {
	tests := []struct {
		columnType string
		want       bool
	}{
		{"", true},
		{"text", true},
		{"varchar(255)", true},
		{"integer", true},
		{"bigint", true},
		{"boolean", true},
		{"jsonb", true},
		{"bytea", true},
		// time.Time maps to these types; their zeros are now() /
		// CURRENT_TIMESTAMP(6) / SYSUTCDATETIME(), all evaluated once.
		{"timestamptz", true},
		{"timestamp", true},
		{"datetime(6)", true},
		{"datetime2", true},
		{"date", true},
		{"time", true},
		// SQL Server's native guid zero is a constant literal, not a generator.
		{"uniqueidentifier", true},
		// The sole per-row zero: postgres uuid -> gen_random_uuid().
		{"uuid", false},
	}

	for _, tt := range tests {
		t.Run(tt.columnType, func(t *testing.T) {
			require.Equal(t, tt.want, constantZeroFill(tt.columnType))
		})
	}
}

// TestConstantTimeFunctionFillsAreConstant is the #369 second-review regression:
// the types whose Zero is a parenthesised statement-time function must still be
// classified constant, so a two-row time.Time unique column is deferred on
// PostgreSQL/MySQL/SQL Server instead of duplicating one timestamp.
func TestConstantTimeFunctionFillsAreConstant(t *testing.T) {
	timeTypes := map[string]string{
		"timestamptz": "now()",
		"datetime(6)": "CURRENT_TIMESTAMP(6)",
		"datetime2":   "SYSUTCDATETIME()",
		"datetime":    "CURRENT_TIMESTAMP",
	}

	for columnType, fill := range timeTypes {
		require.True(
			t,
			constantZeroFill(columnType),
			"%s zero %q is evaluated once and must be constant",
			columnType,
			fill,
		)
	}
}
