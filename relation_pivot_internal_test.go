package ant

import (
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
	"github.com/skudra-go/ant/schema"
)

// A reverse-ordered primary key or unique constraint covers the same pivot
// pair: the relation may be configured from both sides, with the local and
// foreign column names swapped (#296).
func TestPivotPairKeyExistsOrderIndependent(t *testing.T) {
	reversePK := &schema.Table{
		Name: "author_fans",
		PrimaryKey: &schema.Key{
			Name:    "author_fans_pkey",
			Columns: []string{"reader_id", "author_id"},
		},
	}
	require.True(t, pivotPairKeyExists(reversePK, "author_id", "reader_id"))

	forwardUnique := &schema.Table{
		Name: "grades",
		Uniques: []*schema.Key{
			{Name: "grades_student_course_key", Columns: []string{"student_id", "course_id"}},
		},
	}
	require.True(t, pivotPairKeyExists(forwardUnique, "student_id", "course_id"))

	reverseUniqueIndex := &schema.Table{
		Name: "grades",
		Indexes: []*schema.Index{{
			Name:   "grades_course_student_uidx",
			Unique: true,
			Parts:  []schema.IndexPart{{Column: "course_id"}, {Column: "student_id"}},
		}},
	}
	require.True(t, pivotPairKeyExists(reverseUniqueIndex, "student_id", "course_id"))

	onlyID := &schema.Table{
		Name:       "grades",
		PrimaryKey: &schema.Key{Columns: []string{"id"}},
	}
	require.False(t, pivotPairKeyExists(onlyID, "student_id", "course_id"))
}

// Default-tagged columns are dropped from the pivot column list before any
// dialect renders the statement, so neither SQLite's refusal of DEFAULT in
// VALUES nor SQL Server's ban on DEFAULT in a MERGE USING table-value
// constructor can trigger: the target column defaults apply instead (#296).
func TestPivotDropDefaultColumnsAndMergeRender(t *testing.T) {
	columns := []*meta.Field{
		{Column: "created_at"},
		{Column: "student_id"},
		{Column: "course_id"},
		{Column: "role", Default: true},
	}

	kept := pivotDropDefaultColumns(columns)
	require.Len(t, kept, 3)
	require.Equal(t, "role", columns[3].Column, "the input metadata slice must not be modified")

	names := make([]string, len(kept))

	for i, f := range kept {
		names[i] = f.Column
	}

	// Rows the row builder would produce for the kept columns (all params).
	rows := [][]qb.Expr{{
		&qb.Param{Value: int64(1)},
		&qb.Param{Value: int64(2)},
		&qb.Param{Value: "now"},
	}}

	p := &meta.Pivot{
		Table:   &qb.TableRef{Name: "enrollments"},
		Local:   "student_id",
		Foreign: "course_id",
	}

	stmt := pivotMergeStatement(p, names, rows)

	text, _, err := sqlserver.Dialect.Render(stmt)
	require.NoError(t, err)
	require.Contains(t, text, "MERGE INTO")
	require.Contains(t, text, "WHEN NOT MATCHED")
	require.Contains(t, text, "[student_id]")
	require.Contains(t, text, "[course_id]")

	require.False(
		t,
		strings.Contains(text, "DEFAULT"),
		"MERGE source must not contain DEFAULT: %s",
		text,
	)

	require.NotContains(t, text, "role")
}

// A nullable pointer pair column accepts the non-pointer relation key, and an
// incompatible value still errors instead of panicking (#296).
func TestSetPivotFieldPointerPair(t *testing.T) {
	type ptrJoin struct {
		StudentID *int64
	}

	f := &meta.Field{
		Column: "student_id",
		Type:   reflect.TypeFor[*int64](),
		Offset: unsafe.Offsetof(ptrJoin{}.StudentID),
	}

	entity := &ptrJoin{}
	require.NoError(t, setPivotField(f, unsafe.Pointer(entity), int64(42)))
	require.NotNil(t, entity.StudentID)
	require.Equal(t, int64(42), *entity.StudentID)

	require.Error(t, setPivotField(f, unsafe.Pointer(entity), "not-a-key"))
}
