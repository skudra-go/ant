package value_handling

import (
	"database/sql/driver"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Labels is a named slice that stores itself as text, with a Value method that only a
// pointer to it has.
type Labels []string

func (l *Labels) Value() (driver.Value, error) { return strings.Join(*l, "|"), nil }

func (l *Labels) Scan(src any) error {
	switch v := src.(type) {
	case string:
		*l = strings.Split(v, "|")
	case []byte:
		*l = strings.Split(string(v), "|")
	default:
		return fmt.Errorf("labels from %T", src)
	}

	return nil
}

type Labelled struct {
	ID     int64
	Labels Labels
}

func (Labelled) Configure(b *ant.ModelBuilder[Labelled]) {
	b.Column(&LabelledFields.Labels).Type("varchar(100)")
}

type LabelledDB struct {
	ant.Context

	Rows ant.Table[Labelled]
}

var LabelledFields = ant.Fields[Labelled]()

// A named slice whose Value method has a pointer receiver is written and compared as
// what that method returns, not as the list it is made of.
func TestConformancePointerValuerOnASlice(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[LabelledDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		row := &Labelled{Labels: Labels{"a", "b"}}
		require.NoError(t, db.Rows.Insert(ctx, row))

		_, err = db.Rows.InsertMany(
			ctx,
			[]*Labelled{{Labels: Labels{"c"}}, {Labels: Labels{"d", "e"}}},
		)
		require.NoError(t, err)

		count := func(where ant.Cond) int64 {
			t.Helper()

			n, err := db.Rows.Where(where).Count(ctx)
			require.NoError(t, err)

			return n
		}

		require.EqualValues(t, 1, count(ant.SQLCond("labels = ?", "a|b")), "Insert")
		require.EqualValues(t, 1, count(ant.SQLCond("labels = ?", "d|e")), "InsertMany")

		require.EqualValues(
			t,
			1,
			count(ant.SQLCond("labels = ?", Labels{"a", "b"})),
			"raw argument",
		)

		require.EqualValues(t, 1, count(ant.SQLCond("labels IN (?)", Labels{"a", "b"})), "raw IN")

		raw, err := ant.Raw[int64](
			db,
			"SELECT id FROM labelleds WHERE labels IN (?)",
			Labels{"a", "b"},
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, raw, 1, "Raw IN")

		require.EqualValues(t, 2, count(ant.Gt(&LabelledFields.Labels, Labels{"a", "b"})), "Gt")

		_, err = db.Rows.Where(ant.SQLCond("labels = ?", "a|b")).
			Update(ctx, ant.Set(&LabelledFields.Labels, Labels{"x", "y"}))
		require.NoError(t, err)
		require.EqualValues(t, 1, count(ant.SQLCond("labels = ?", "x|y")), "Set")

		read, err := db.Rows.Find(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, Labels{"x", "y"}, read.Labels)
	})
}
