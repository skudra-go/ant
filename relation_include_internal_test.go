package ant

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

type mockPairRows struct {
	pairs [][2]int64
	index int
}

func (r *mockPairRows) Next() bool {
	if r.index >= len(r.pairs) {
		return false
	}

	r.index++

	return true
}

func (r *mockPairRows) Scan(dest ...any) error {
	p := r.pairs[r.index-1]
	*dest[0].(*int64) = p[0]
	*dest[1].(*int64) = p[1]

	return nil
}

func (*mockPairRows) Close() error                            { return nil }
func (*mockPairRows) Err() error                              { return nil }
func (*mockPairRows) Columns() ([]string, error)              { return []string{"a", "b"}, nil }
func (*mockPairRows) ColumnTypes() ([]*sql.ColumnType, error) { return nil, nil }

type recordingIncludeExec struct {
	maxArgs int
	queries []string
	pairs   [][2]int64
}

func (e *recordingIncludeExec) ExecContext(
	context.Context,
	string,
	...any,
) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected ExecContext")
}

func (e *recordingIncludeExec) QueryContext(
	_ context.Context,
	query string,
	args ...any,
) (exec.Rows, error) {
	if len(args) > e.maxArgs {
		e.maxArgs = len(args)
	}

	e.queries = append(e.queries, query)

	if len(e.pairs) > 0 && strings.Contains(query, "[parent_id]") &&
		strings.Contains(query, "[child_id]") && !strings.Contains(query, "IN (SELECT") &&
		!strings.Contains(query, "[kind]") {
		return &mockPairRows{pairs: e.pairs}, nil
	}

	return &mockStringRows{}, nil
}

// On SQL Server (ParameterLimit 2000, no array parameters), Include queries
// must split by the real rendered parameter count when their own condition or
// join-model filter binds many values (#811).
func TestIncludeBatchingOnSQLServerWithWideFilter(t *testing.T) {
	type parent struct {
		ID int64
	}

	type child struct {
		ID       int64
		ParentID int64
		Code     string
		Name     string
		Kind     int
	}

	type joinRow struct {
		ParentID int64
		ChildID  int64
		Kind     int
	}

	parentModel := meta.Of[parent]()
	childModel := meta.Of[child]()
	joinModel := meta.Of[joinRow]()

	parentID := parentModel.Column("id")
	childID := childModel.Column("id")
	childParentID := childModel.Column("parent_id")
	childCode := childModel.Column("code")
	childName := childModel.Column("name")
	childKind := childModel.Column("kind")
	joinKind := joinModel.Column("kind")

	require.NotNil(t, parentID)
	require.NotNil(t, childID)
	require.NotNil(t, childParentID)
	require.NotNil(t, childCode)
	require.NotNil(t, childName)
	require.NotNil(t, childKind)
	require.NotNil(t, joinKind)

	kinds := make([]qb.Expr, 401)
	for i := range kinds {
		kinds[i] = qb.Param{Value: i}
	}

	limit := dialect.SyntaxOf(sqlserver.Dialect).ParameterLimit()

	intKeys := make([]any, 2000)
	groups := &parentKeys{
		keys:    intKeys,
		parents: make([][]int32, len(intKeys)),
	}

	for i := range intKeys {
		intKeys[i] = int64(i + 1)
		groups.parents[i] = []int32{int32(i)}
	}

	t.Run("fetchChildren splits one-to-many Include by real parameter count", func(t *testing.T) {
		rec := &recordingIncludeExec{}
		s := &state{dialect: sqlserver.Dialect, exec: rec}

		sub := newQuery[child](s)
		sub.core.where = append(
			sub.core.where,
			qb.In{Left: sub.core.sources[0].col(childKind), Values: kinds},
		)

		r := &meta.Relation{Name: "Children", Owner: parentModel}
		link := meta.Link{Target: childModel, Local: parentID, Foreign: childParentID}

		_, _, err := fetchChildren(t.Context(), r, link, &sub.core, groups)
		require.NoError(t, err)
		require.LessOrEqual(t, rec.maxArgs, limit)
		require.Len(t, rec.queries, 2)
	})

	t.Run(
		"fetchChildren ordered pivot switches to fetchOrdered when condition splits keys",
		func(t *testing.T) {
			const count = 1700

			pairs := make([][2]int64, count)
			orderedKeys := make([]any, count)
			orderedGroups := &parentKeys{
				keys:    orderedKeys,
				parents: make([][]int32, count),
			}

			for i := range count {
				id := int64(i + 1)
				pairs[i] = [2]int64{id, id}
				orderedKeys[i] = id
				orderedGroups.parents[i] = []int32{int32(i)}
			}

			rec := &recordingIncludeExec{pairs: pairs}
			s := &state{dialect: sqlserver.Dialect, exec: rec}

			pivot := &meta.Pivot{
				Table:   joinModel.Table,
				Local:   "parent_id",
				Foreign: "child_id",
			}

			sub := newQuery[child](s)
			sub.core.where = append(
				sub.core.where,
				qb.In{Left: sub.core.sources[0].col(childKind), Values: kinds},
			)

			sub.core.order = []qb.Order{{Value: sub.core.sources[0].col(childName)}}

			r := &meta.Relation{Name: "Children", Owner: parentModel, Pivot: pivot}
			link := meta.Link{Target: childModel, Local: parentID, Foreign: childID}

			_, _, err := fetchChildren(t.Context(), r, link, &sub.core, orderedGroups)
			require.NoError(t, err)
			require.LessOrEqual(t, rec.maxArgs, limit)
			require.Len(t, rec.queries, 3, "loadPivot + 2 batched fetchOrdered queries")
			require.Contains(t, rec.queries[1], "IN (SELECT")
			require.Contains(t, rec.queries[2], "IN (SELECT")
		},
	)

	t.Run("loadPivot splits by real parameter count with wide join filter", func(t *testing.T) {
		rec := &recordingIncludeExec{}
		s := &state{dialect: sqlserver.Dialect, exec: rec}

		joinModel.Filters = []meta.Filter{{
			Name: "kinds",
			Build: func(context.Context) (qb.Cond, error) {
				return qb.In{Left: joinModel.ColumnOf(joinKind), Values: kinds}, nil
			},
		}}

		pivot := &meta.Pivot{
			Table:   joinModel.Table,
			Local:   "parent_id",
			Foreign: "child_id",
			Middle:  joinModel,
		}

		sub := newQuery[child](s)
		r := &meta.Relation{Name: "Children", Owner: parentModel, Pivot: pivot}
		link := meta.Link{Target: childModel, Local: parentID, Foreign: childID}

		_, err := loadPivot(t.Context(), &sub.core, r, link, groups)
		require.NoError(t, err)
		require.LessOrEqual(t, rec.maxArgs, limit)
		require.Len(t, rec.queries, 2)
	})

	t.Run("looseKeys splits by real parameter count", func(t *testing.T) {
		rec := &recordingIncludeExec{}
		s := &state{dialect: sqlserver.Dialect, exec: rec}

		sub := newQuery[child](s)
		sub.core.where = append(
			sub.core.where,
			qb.In{Left: sub.core.sources[0].col(childKind), Values: kinds},
		)

		textKeys := make([]any, 1800)
		for i := range textKeys {
			textKeys[i] = fmt.Sprintf("K%d", i)
		}

		_, err := looseKeys(t.Context(), &sub.core, childCode, textKeys, false)
		require.NoError(t, err)
		require.LessOrEqual(t, rec.maxArgs, limit)
		require.Len(t, rec.queries, 2)
	})
}

// overLimit is a dialect whose every statement binds one value more than the
// database takes, however few keys it has, as one with its keys in an array can.
type overLimit struct {
	dialect.Dialect
	renders *int
}

func (d overLimit) Syntax() *dialect.Syntax { return dialect.SyntaxOf(d.Dialect) }

func (d overLimit) Render(qb.Statement) (string, []any, error) {
	*d.renders++

	return "SELECT 1", make([]any, dialect.SyntaxOf(d.Dialect).ParameterLimit()+1), nil
}

// A read that fewer keys do not make fit is not rendered again for each number of
// them (#811).
func TestRenderKeysStopsWhereFewerKeysMakeNoRoom(t *testing.T) {
	renders := 0
	s := &state{dialect: overLimit{sqlserver.Dialect, &renders}}

	read, err := s.renderKeys(t.Context(), make([]any, 100), func([]any) *qb.Select {
		return &qb.Select{}
	})
	require.NoError(t, err)
	require.NotEmpty(t, read.args)
	require.Equal(t, 2, renders)
}

type countedSelects struct {
	dialect.Dialect
	args    []int
	queries []string
}

func (d *countedSelects) Syntax() *dialect.Syntax { return dialect.SyntaxOf(d.Dialect) }

func (d *countedSelects) Render(stmt qb.Statement) (string, []any, error) {
	text, args, err := d.Dialect.Render(stmt)
	d.args = append(d.args, len(args))
	d.queries = append(d.queries, text)

	return text, args, err
}

func TestOrderedRelatedSkipsPartialReads(t *testing.T) {
	type child struct {
		ID int64
	}

	d := &countedSelects{Dialect: sqlserver.Dialect}
	q := newQuery[child](&state{dialect: d})
	field := meta.Of[child]().Key()
	q.core.where = []qb.Cond{
		qb.Compare{Left: q.core.sources[0].col(field), Op: qb.OpGt, Right: qb.Param{Value: 0}},
	}

	limit := d.Syntax().ParameterLimit()

	keys := make([]any, limit+1)
	for i := range keys {
		keys[i] = int64(i + 1)
	}

	_, fits, err := fetchRelated(t.Context(), &q.core, field, keys[:limit], false, true)
	require.NoError(t, err)
	require.False(t, fits)
	require.Equal(t, []int{limit + 1}, d.args)

	d.args = nil
	_, fits, err = fetchRelated(t.Context(), &q.core, field, keys, false, true)
	require.NoError(t, err)
	require.False(t, fits)
	require.Empty(t, d.args)
}
