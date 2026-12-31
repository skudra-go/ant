package ant

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/skudra-go/ant/qb"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite" // driver "sqlite"
)

var errRefused = errors.New("refused")

// refusing is a value whose Scan always fails with errRefused.
type refusing struct{}

func (*refusing) Scan(any) error { return errRefused }

// An error met while rows are read comes back as it was, not joined to the
// nil that closing the rows returned, so errors.Unwrap and a comparison with
// the driver's error still work (#426, #445).
func TestReadErrorIsNotJoinedToASucceededClose(t *testing.T) {
	pool, err := sql.Open("sqlite", "file:close-error?mode=memory")
	require.NoError(t, err)

	t.Cleanup(func() { _ = pool.Close() })

	rows, err := pool.Query("SELECT 1")
	require.NoError(t, err)

	_, err = collect[refusing](rows, nil)
	require.ErrorIs(t, err, errRefused)

	require.Equal(
		t,
		errRefused,
		errors.Unwrap(err),
		"got %T; the scan error should come back unjoined",
		err,
	)
}

// A statement names its table only when it reads or writes one (#433).
func TestTableOf(t *testing.T) {
	users := &qb.TableRef{Name: "users"}
	posts := qb.Source{Table: &qb.TableRef{Name: "posts"}}

	cases := []struct {
		name string
		stmt qb.Statement
		want *qb.TableRef
	}{
		{"select", &qb.Select{From: qb.Source{Table: users}}, users},
		{"insert", &qb.Insert{Table: users}, users},
		{"update", &qb.Update{Table: users}, users},
		{"delete", &qb.Delete{Table: users}, users},
		{"merge", &qb.Merge{Table: users}, users},
		{"join", &qb.Select{From: qb.Source{Table: users}, Joins: []qb.Join{{Source: posts}}}, nil},
		{"set operation", &qb.Select{From: qb.Source{Table: users}, Sets: []qb.SetOp{{}}}, nil},
		{
			"common table expression",
			&qb.Select{From: qb.Source{Table: users}, With: []qb.CTE{{}}},
			nil,
		},
		{"subquery source", &qb.Select{From: qb.Source{Sub: &qb.Select{}}}, nil},
		{
			"exists",
			&qb.Select{
				Columns: []qb.Selected{{
					Value: qb.Exists{
						Select: &qb.Select{From: qb.Source{Table: users}},
					},
				}},
			},
			users,
		},
		{
			"exists over a derived table",
			&qb.Select{
				Columns: []qb.Selected{{
					Value: qb.Exists{
						Select: &qb.Select{
							From: qb.Source{
								Sub: &qb.Select{
									From: qb.Source{Table: users},
								},
							},
						},
					},
				}},
			},
			users,
		},
		{
			"exists over a join",
			&qb.Select{
				Columns: []qb.Selected{{
					Value: qb.Exists{
						Select: &qb.Select{
							From:  qb.Source{Table: users},
							Joins: []qb.Join{{Source: posts}},
						},
					},
				}},
			},
			nil,
		},
		{
			"exists over a join of a derived table",
			&qb.Select{
				Columns: []qb.Selected{{
					Value: qb.Exists{
						Select: &qb.Select{
							From: qb.Source{
								Sub: &qb.Select{
									From: qb.Source{Table: users},
								},
							},
							Joins: []qb.Join{{Source: posts}},
						},
					},
				}},
			},
			nil,
		},
	}

	for _, c := range cases {
		require.Same(t, c.want, tableOf(c.stmt), c.name)
	}
}
