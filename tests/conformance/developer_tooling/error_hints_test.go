package developer_tooling

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/qb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// hint is a probe mistake and what its error must say: the function called,
// the field or the type, the models, and the fix, in Go terms.
type hint struct {
	name string
	err  error
	want error
	says []string
	// not is what the text must leave out, as the example model of the
	// generic fix once the query's own model is known.
	not []string
}

func checkHints(t *testing.T, hints []hint) {
	t.Helper()

	for _, h := range hints {
		t.Run(h.name, func(t *testing.T) {
			require.ErrorIs(t, h.err, h.want)

			for _, piece := range h.says {
				require.Contains(t, h.err.Error(), piece)
			}

			for _, piece := range h.not {
				require.NotContains(t, h.err.Error(), piece)
			}
		})
	}
}

// A probe mistake found only at run time names the function that got it, what
// it got, the models involved, and how to fix it, while errors.Is still
// matches the sentinel and the sentinel's text leads the message. None of
// these needs a database: each fails before a statement is built.
func TestProbeErrorsNameTheCallAndTheFix(t *testing.T) {
	var (
		users ant.Table[fixture.User]
		posts ant.Table[fixture.Post]
		local fixture.User
		rel   []fixture.Post
		one   *fixture.User
		x     int
	)

	ctx := t.Context()

	//antvet:ignore a field of a local variable, on purpose: the test checks the error
	_, notProbeWhere := users.Where(ant.Gt(&local.Age, 18)).All(ctx)
	//antvet:ignore a field of a local variable, on purpose: the test checks the error
	_, notProbeOrder := users.OrderBy(&local.Name).All(ctx)
	//antvet:ignore not a probe, on purpose: the test checks the error
	_, notProbeSet := posts.Where().Update(ctx, ant.Set(&x, 1))
	//antvet:ignore not a probe, on purpose: the test checks the error
	_, notProbeSub := users.Where(ant.Exists(posts.Where(ant.Gt(&x, 3)))).All(ctx)
	//antvet:ignore not a probe, on purpose: the test checks the error
	notProbeAlone := users.LoadMissing(ctx, &rel)
	//antvet:ignore not a probe, on purpose: the test checks the error
	notProbeOne := posts.LoadMissingOne(ctx, &one)
	//antvet:ignore a relation as a column, on purpose: the test checks the error
	_, notColumn := users.Where(ant.IsNull(&fixture.Users.Posts)).All(ctx)
	//antvet:ignore a relation as a column, on purpose: the test checks the error
	_, notColumnOne := posts.Where(ant.IsNull(&fixture.Posts.User)).All(ctx)
	//antvet:ignore a column as a relation, on purpose: the test checks the error
	_, notRelation := users.IncludeOne(&fixture.Users.Bio).All(ctx)
	//antvet:ignore another model's field, on purpose: the test checks the error
	_, wrongWhere := users.Where(ant.Eq(&fixture.Posts.Published, true)).All(ctx)
	//antvet:ignore another model's field, on purpose: the test checks the error
	_, wrongOrder := posts.OrderBy(&fixture.Users.Name).All(ctx)
	//antvet:ignore another model's field, on purpose: the test checks the error
	_, wrongSet := posts.Where().Update(ctx, ant.Set(&fixture.Users.Age, 1))
	//antvet:ignore another model's relation, on purpose: the test checks the error
	_, wrongInclude := posts.Include(&fixture.Users.Posts).All(ctx)
	//antvet:ignore a key of the wrong type, on purpose: the test checks the error
	_, keyType := users.Query().Find(ctx, "7")
	into := ant.Into(&fixture.Posts.Title, &fixture.Posts.Title) //antvet:ignore on purpose
	//antvet:ignore a target of another model, on purpose: the test checks the error
	_, wrongInto := ant.Project[fixture.User](posts.Where(), into).All(ctx)

	// Without the change, the non-probe errors were the bare sentinel, the
	// others named no function and no fix, and a key error said only
	// "string for int64".
	checkHints(t, []hint{
		{
			name: "non-probe condition in Where",
			err:  notProbeWhere,
			want: ant.ErrNotProbe,
			says: []string{
				ant.ErrNotProbe.Error() + ": ant.Gt got a *int;",
				"pass a field of a probe from ant.Fields[User]()",
				"not a field of a local variable or a copy",
			},
			not: []string{"&Users.Age"},
		},
		{
			name: "non-probe field in OrderBy",
			err:  notProbeOrder,
			want: ant.ErrNotProbe,
			says: []string{
				"Table.OrderBy got a *string;",
				"from ant.Fields[User]()",
			},
		},
		{
			name: "non-probe field in a Set assignment",
			err:  notProbeSet,
			want: ant.ErrNotProbe,
			says: []string{
				"ant.Set got a *int;",
				"from ant.Fields[Post]()",
			},
		},
		{
			name: "non-probe condition in a subquery names the subquery's model",
			err:  notProbeSub,
			want: ant.ErrNotProbe,
			says: []string{
				"ant.Gt got a *int;",
				"from ant.Fields[Post]()",
			},
			not: []string{"ant.Fields[User]()"},
		},
		{
			name: "non-probe outside a query gets the general fix",
			err:  notProbeAlone,
			want: ant.ErrNotProbe,
			says: []string{
				"Table.LoadMissing got a *[]fixture.Post;",
				"as &Users.Age with var Users = ant.Fields[User]()",
			},
		},
		{
			name: "non-probe relation of one row",
			err:  notProbeOne,
			want: ant.ErrNotProbe,
			says: []string{"Table.LoadMissingOne got a **fixture.User;"},
		},
		{
			name: "relation used as a column",
			err:  notColumn,
			want: ant.ErrNotColumn,
			says: []string{
				ant.ErrNotColumn.Error() + ": User.Posts is a relation",
				"ant.IsNull needs a column; use a column of User",
				"ant.Has on User.Posts",
			},
		},
		{
			name: "to-one relation used as a column points to HasOne",
			err:  notColumnOne,
			want: ant.ErrNotColumn,
			says: []string{
				ant.ErrNotColumn.Error() + ": Post.User is a relation",
				"ant.HasOne on Post.User",
			},
			not: []string{"ant.Has on"},
		},
		{
			name: "column used as a relation",
			err:  notRelation,
			want: ant.ErrNotRelation,
			says: []string{
				ant.ErrNotRelation.Error() + ": User.Bio is a column",
				"Table.IncludeOne needs a relation",
				"pass a relation: a field that holds related rows",
			},
		},
		{
			name: "field of another model in Where",
			err:  wrongWhere,
			want: ant.ErrWrongModel,
			says: []string{
				ant.ErrWrongModel.Error() + ": Where uses Post.Published in a query of User;",
				"use a field of ant.Fields[User]()",
				"join Post (Join, JoinOn)",
			},
		},
		{
			name: "field of another model in OrderBy",
			err:  wrongOrder,
			want: ant.ErrWrongModel,
			says: []string{
				"OrderBy uses User.Name in a query of Post;",
				"use a field of ant.Fields[Post]()",
			},
		},
		{
			name: "field of another model in a Set assignment",
			err:  wrongSet,
			want: ant.ErrWrongModel,
			says: []string{
				"Set uses User.Age in a query of Post;",
				"set a field of ant.Fields[Post]()",
			},
		},
		{
			name: "relation of another model in Include",
			err:  wrongInclude,
			want: ant.ErrWrongModel,
			says: []string{
				"Include uses User.Posts in a query of Post;",
				"use a relation of ant.Fields[Post]()",
				"Posts belongs to User",
			},
		},
		{
			name: "projection target of another model",
			err:  wrongInto,
			want: ant.ErrWrongModel,
			says: []string{
				"Into needs a probe of User, and ant.Project got Post.Title;",
				"pass a field of ant.Fields[User]() as the first argument of ant.Into",
			},
		},
		{
			name: "key of the wrong type in Query.Find",
			err:  keyType,
			want: ant.ErrKeyType,
			says: []string{
				ant.ErrKeyType.Error() + ": Query.Find got a key of type string,",
				"User.ID is int64",
				"pass a key of type int64",
			},
		},
	})
}

// Table.Find, DeleteByID and FindKey name themselves, the model, its key and
// what to pass. They need an open context, so they run on each database,
// though none of them reaches it.
func TestKeyTypeErrorsNameTheCallAndTheKey(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[NotFoundDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		//antvet:ignore a key of the wrong type, on purpose: the test checks the error
		_, find := db.Plans.Find(ctx, "7")
		//antvet:ignore a key of the wrong type, on purpose: the test checks the error
		deleteByID := db.Plans.DeleteByID(ctx, 7.5)
		_, findKey := db.Seats.FindKey(ctx, 3)

		checkHints(t, []hint{
			{
				name: "Table.Find",
				err:  find,
				want: ant.ErrKeyType,
				says: []string{
					"Table.Find got a key of type string, and Plan.ID is int64;",
					"pass a key of type int64",
				},
			},
			{
				name: "Table.DeleteByID",
				err:  deleteByID,
				want: ant.ErrKeyType,
				says: []string{
					"Table.DeleteByID got a key of type float64, and Plan.ID is int64",
				},
			},
			{
				name: "Table.FindKey",
				err:  findKey,
				want: ant.ErrKeyType,
				says: []string{
					"Table.FindKey got 1 part, and Seat has 2 key columns;",
					"pass one part per key column, in key order: Row, Num",
				},
			},
		})
	})
}

// A probe error is built once: the query that a condition reaches first
// names its models, and a later query does not add its own or repeat it.
func TestProbeErrorIsNamedOnce(t *testing.T) {
	var (
		users ant.Table[fixture.User]
		posts ant.Table[fixture.Post]
		x     int
	)

	//antvet:ignore not a probe, on purpose: the test checks the error
	_, err := users.Where(ant.Exists(posts.Where(ant.Gt(&x, 3)))).All(t.Context())
	require.ErrorIs(t, err, ant.ErrNotProbe)
	require.Equal(t, 1, strings.Count(err.Error(), ant.ErrNotProbe.Error()), err.Error())
	require.Equal(t, 1, strings.Count(err.Error(), "ant.Fields["), err.Error())
	require.True(t, errors.Is(err, ant.ErrNotOpen), err.Error())
}

func TestBulkWriteAndUpsertErrorsNameTheFix(t *testing.T) {
	var users ant.Table[fixture.User]

	ctx := t.Context()

	_, updateErr := users.Query().Update(ctx, ant.Set(&fixture.Users.Name, "x"))
	_, deleteErr := users.Query().Delete(ctx)

	_, _, upsertErr := dialect.Render(sqlserver.Dialect, &qb.Insert{
		Table:   &qb.TableRef{Name: "plans"},
		Columns: []string{"code"},
		Rows:    [][]qb.Expr{{qb.Param{Value: "pro"}}},
		Conflict: &qb.Conflict{
			Columns: []string{"code"},
		},
	})

	checkHints(t, []hint{
		{
			name: "Update without Where",
			err:  updateErr,
			want: ant.ErrNoCondition,
			says: []string{
				ant.ErrNoCondition.Error(),
				"Where",
				"AllRows()",
			},
		},
		{
			name: "Delete without Where",
			err:  deleteErr,
			want: ant.ErrNoCondition,
			says: []string{
				ant.ErrNoCondition.Error(),
				"Where",
				"AllRows()",
			},
		},
		{
			name: "Upsert ON CONFLICT on SQL Server",
			err:  upsertErr,
			want: ant.ErrUnsupported,
			says: []string{
				ant.ErrUnsupported.Error(),
				"ON CONFLICT on sqlserver",
				"ant.Merge",
			},
		},
	})
}
