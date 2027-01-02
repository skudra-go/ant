package ant

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/valuer"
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

type mockExecResult int64

func (r mockExecResult) LastInsertId() (int64, error) { return 0, nil }
func (r mockExecResult) RowsAffected() (int64, error) { return int64(r), nil }

type mockStringRows struct {
	values []string
	index  int
}

func (r *mockStringRows) Next() bool {
	if r.index >= len(r.values) {
		return false
	}

	r.index++

	return true
}

func (r *mockStringRows) Scan(dest ...any) error {
	ptr, ok := dest[0].(*string)
	if !ok {
		return fmt.Errorf("unexpected scan dest %T", dest[0])
	}

	*ptr = r.values[r.index-1]

	return nil
}

func (*mockStringRows) Close() error { return nil }
func (*mockStringRows) Err() error   { return nil }
func (*mockStringRows) Columns() ([]string, error) {
	return []string{"member_code"}, nil
}
func (*mockStringRows) ColumnTypes() ([]*sql.ColumnType, error) { return nil, nil }

type recordingPivotExec struct {
	maxArgs int
	queries int
	execs   int
	deleted []string
	stored  []string
}

func (e *recordingPivotExec) record(args []any) {
	if len(args) > e.maxArgs {
		e.maxArgs = len(args)
	}
}

func (e *recordingPivotExec) ExecContext(
	_ context.Context,
	_ string,
	args ...any,
) (sql.Result, error) {
	e.record(args)
	e.execs++

	for _, a := range args {
		if s, ok := a.(string); ok {
			e.deleted = append(e.deleted, s)
		}
	}

	return mockExecResult(1), nil
}

func (e *recordingPivotExec) QueryContext(
	_ context.Context,
	query string,
	args ...any,
) (exec.Rows, error) {
	e.record(args)
	e.queries++

	if !strings.Contains(query, "[member_code] IN") &&
		!strings.Contains(query, "`member_code` IN") {
		return &mockStringRows{values: slices.Clone(e.stored)}, nil
	}

	// Simulate a case-insensitive column matching args against stored keys.
	var matched []string

	for _, stored := range e.stored {
		for _, a := range args {
			if candidate, ok := a.(string); ok && strings.EqualFold(stored, candidate) {
				matched = append(matched, stored)

				break
			}
		}
	}

	return &mockStringRows{values: matched}, nil
}

// On SQL Server (ParameterLimit 2000, no array parameters, no DELETE RETURNING),
// a join model filter with 401 values and 2,200 targets must split both
// unlinkOthers and removeLinked so no statement passes the parameter limit, and
// unlinkOthers must keep a case-different stored key (#787).
func TestPivotBatchingOnSQLServerWithWideFilter(t *testing.T) {
	type member struct {
		Code string
	}

	type joinRow struct {
		TeamID     int64
		MemberCode string
		Kind       int
	}

	memberModel := meta.Of[member]()
	joinModel := meta.Of[joinRow]()

	kindCol := joinModel.Column("kind")
	require.NotNil(t, kindCol)

	kinds := make([]qb.Expr, 401)
	for i := range kinds {
		kinds[i] = qb.Param{Value: i}
	}

	joinModel.Filters = []meta.Filter{{
		Name: "kinds",
		Build: func(context.Context) (qb.Cond, error) {
			return qb.In{Left: joinModel.ColumnOf(kindCol), Values: kinds}, nil
		},
	}}

	pivot := &meta.Pivot{
		Table:   joinModel.Table,
		Local:   "team_id",
		Foreign: "member_code",
		Middle:  joinModel,
	}

	s := &state{
		dialect: sqlserver.Dialect,
	}

	targets := make([]any, 2200)
	for i := range targets {
		targets[i] = fmt.Sprintf("M%d", i)
	}

	limit := dialect.SyntaxOf(sqlserver.Dialect).ParameterLimit()
	keyField := memberModel.Column("code")
	require.NotNil(t, keyField)

	t.Run(
		"unlinkOthers splits by real parameter count and keeps case-different keys",
		func(t *testing.T) {
			rec := &recordingPivotExec{stored: []string{"m0", "stale"}}

			err := s.unlinkOthers(t.Context(), rec, pivot, joinModel, keyField, int64(1), targets)
			require.NoError(t, err)
			require.LessOrEqual(t, rec.maxArgs, limit)
			require.Equal(t, 3, rec.queries, "1 read of linked keys + 2 batched IN queries")
			require.Equal(t, 1, rec.execs)
			require.Equal(t, []string{"stale"}, rec.deleted)
		})

	t.Run("removeLinked splits DELETE OUTPUT under the SQL Server limit", func(t *testing.T) {
		rec := &recordingPivotExec{stored: []string{"M0", "M2199"}}

		removed, err := removeLinked(t.Context(), s, rec, pivot, keyField, int64(1), targets)
		require.NoError(t, err)
		require.LessOrEqual(t, rec.maxArgs, limit)
		require.Equal(t, 2, rec.queries, "2 batched DELETE ... OUTPUT queries")
		require.Equal(t, []any{"M0", "M2199"}, removed)
	})

	t.Run(
		"removeLinked splits SELECT and DELETE under the limit without RETURNING",
		func(t *testing.T) {
			type mysqlJoinRow struct {
				TeamID     int64
				MemberCode string
				Kind       int
			}

			myLimit := dialect.SyntaxOf(mysql.Dialect).ParameterLimit()

			wideKinds := make([]qb.Expr, myLimit-500)
			for i := range wideKinds {
				wideKinds[i] = qb.Param{Value: i}
			}

			myJoin := meta.Of[mysqlJoinRow]()
			myKindCol := myJoin.Column("kind")
			myJoin.Filters = []meta.Filter{{
				Name: "kinds",
				Build: func(context.Context) (qb.Cond, error) {
					return qb.In{Left: myJoin.ColumnOf(myKindCol), Values: wideKinds}, nil
				},
			}}

			myPivot := &meta.Pivot{
				Table:   myJoin.Table,
				Local:   "team_id",
				Foreign: "member_code",
				Middle:  myJoin,
			}

			ms := &state{dialect: mysql.Dialect}

			myTargets := targets[:1000]
			rec := &recordingPivotExec{stored: []string{"M0", "M999"}}

			removed, err := removeLinked(
				t.Context(),
				ms,
				rec,
				myPivot,
				keyField,
				int64(1),
				myTargets,
			)
			require.NoError(t, err)
			require.LessOrEqual(t, rec.maxArgs, myLimit)
			require.Equal(t, 3, rec.queries, "3 batched SELECT ... FOR UPDATE queries")
			require.Equal(t, 2, rec.execs, "1 DELETE for each batch that matched a row")
			require.Equal(t, []any{"M0", "M999"}, removed)
		})
}

type (
	timedPass struct {
		ID      int64
		ShowAt  time.Time
		GuestAt time.Time
	}

	dayPass struct {
		ID      int64
		ShowAt  time.Time
		GuestAt time.Time
	}

	otherPass struct {
		ID     int64
		ShowAt time.Time
	}
)

var (
	timedPasses = Fields[timedPass]()
	dayPasses   = Fields[dayPass]()
)

func (timedPass) Configure(b *ModelBuilder[timedPass]) {
	b.Table("passes")
	b.Column(&timedPasses.ShowAt).Type("datetime")
}

func (dayPass) Configure(b *ModelBuilder[dayPass]) {
	b.Table("passes")
	b.Column(&dayPasses.ShowAt).Type("date")
}

func (otherPass) Configure(b *ModelBuilder[otherPass]) { b.Table("passes") }

// The model of a join table says what its columns are declared as, and the keys they
// refer to say so only where no model does (#842).
func TestPivotTimesComeFromTheModelOfTheJoinTable(t *testing.T) {
	timed, day, other := configure[timedPass](), configure[dayPass](), configure[otherPass]()
	keys := pivotTimes{local: valuer.DateTime, foreign: valuer.DateTime}

	for name, tt := range map[string]struct {
		models []*meta.Model
		middle *meta.Model
		want   pivotTimes
	}{
		"no model":                     {want: keys},
		"a model without the columns":  {models: []*meta.Model{other}, want: keys},
		"a model":                      {models: []*meta.Model{other, day}, want: pivotTimes{local: valuer.Date}},
		"models that agree":            {models: []*meta.Model{timed, timed}, want: pivotTimes{local: valuer.DateTime}},
		"models that differ":           {models: []*meta.Model{timed, day}},
		"a relation through the model": {middle: day, want: pivotTimes{local: valuer.Date}},
	} {
		s := &state{models: tt.models}

		require.Equal(
			t,
			tt.want,
			s.pivotTimes(&meta.Pivot{
				Table:       &qb.TableRef{Name: "passes"},
				Middle:      tt.middle,
				Local:       "show_at",
				Foreign:     "guest_at",
				LocalTime:   valuer.DateTime,
				ForeignTime: valuer.DateTime,
			}),
			name,
		)
	}
}
