package developer_tooling

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

type SweepParent struct {
	ID int64
}

// SweepItem's columns are narrower than its Go fields, as an existing table's
// often are, so a client's value can break each of them.
type SweepItem struct {
	ID       int64
	Code     string
	Small    int
	Ref      *string
	ParentID *int64
	Qty      int
	Label    *string
}

var SweepItems = ant.Fields[SweepItem]()

type SweepDB struct {
	ant.Context
	Parents ant.Table[SweepParent]
	Items   ant.Table[SweepItem]
}

// sweepUUID is each database's column for a UUID, which checks the text.
var sweepUUID = map[string]string{
	"postgres":  "UUID",
	"sqlserver": "UNIQUEIDENTIFIER",
}

// Every mistake a client's values can make is placed by KindOf on every
// database, never KindInternal, which a handler answers with a 500 and logs as
// a bug. Where a database accepts the value, there is no error to place.
func TestConformanceKindOfClientMistakes(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		uuidType := sweepUUID[target.Name]
		if uuidType == "" {
			uuidType = "VARCHAR(36)"
		}

		for _, stmt := range []string{
			"CREATE TABLE sweep_parents (id " + fixture.Serials[target.Name] + ")",
			"CREATE TABLE sweep_items (id " + fixture.Serials[target.Name] +
				", code VARCHAR(3) NOT NULL UNIQUE, small SMALLINT NOT NULL, ref " + uuidType + " NULL" +
				", parent_id BIGINT NULL, qty INT NOT NULL CHECK (qty >= 0), label VARCHAR(20) NOT NULL" +
				", FOREIGN KEY (parent_id) REFERENCES sweep_parents (id))",
		} {
			_, err := target.DB.ExecContext(ctx, stmt)
			require.NoError(t, err)
		}

		db, err := ant.Open[SweepDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		label := "ok"
		good := func() *SweepItem {
			return &SweepItem{
				Code:  "a",
				Small: 1,
				Qty:   1,
				Label: &label,
			}
		}

		require.NoError(t, db.Items.Insert(ctx, good()))

		missing, bad := int64(999999), "not-a-uuid"

		for _, c := range []struct {
			name string
			edit func(*SweepItem)
			want ant.ErrorKind
		}{
			{"a duplicate unique value", func(*SweepItem) {}, ant.KindConflict},
			{
				"text too long for its column",
				func(i *SweepItem) {
					i.Code = "abcdef"
				},
				ant.KindInvalid,
			},
			{
				"a number too big for its column",
				func(i *SweepItem) {
					i.Code, i.Small = "b", 100000
				},
				ant.KindInvalid,
			},
			{
				"a key that points at nothing",
				func(i *SweepItem) {
					i.Code, i.ParentID = "c", &missing
				},
				ant.KindConflict,
			},
			{
				"a value a check refuses",
				func(i *SweepItem) {
					i.Code, i.Qty = "d", -1
				},
				ant.KindInvalid,
			},
			{
				"NULL in a required column",
				func(i *SweepItem) {
					i.Code, i.Label = "e", nil
				},
				ant.KindInvalid,
			},
			{
				"text that is not a UUID",
				func(i *SweepItem) {
					i.Code, i.Ref = "f", &bad
				},
				ant.KindInvalid,
			},
		} {
			item := good()
			c.edit(item)

			err := db.Items.Insert(ctx, item)
			if err == nil {
				t.Logf("%s: %s is accepted", target.Name, c.name)

				continue
			}

			require.Equal(
				t,
				c.want,
				ant.KindOf(err),
				"%s: %s: %v (SQLSTATE %q)",
				target.Name,
				c.name,
				err,
				ant.SQLState(err),
			)
		}

		// The same values reach the database through an update.
		_, err = db.Items.Where(ant.Eq(&SweepItems.Code, "a")).
			Update(ctx, ant.Set(&SweepItems.Small, 100000))
		if err != nil {
			require.Equal(t, ant.KindInvalid, ant.KindOf(err), "%s: update: %v", target.Name, err)
		}
	})
}
