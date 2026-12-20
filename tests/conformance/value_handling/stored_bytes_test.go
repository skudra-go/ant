package value_handling

import (
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Item is a document in a JSON column.
type Item struct {
	Name string `json:"name"`
	Tags [2]int `json:"tags"`
}

// Blob holds JSON and bytes in each shape a field of them has.
type Blob struct {
	ID       int64
	Doc      ant.JSON[Item]
	Maybe    *ant.JSON[Item]
	Raw      json.RawMessage
	RawMaybe *json.RawMessage
	RawNull  sql.Null[json.RawMessage]
	Data     []byte
	DataPtr  *[]byte
	DataNull sql.Null[[]byte]
	Packed   *ant.Gob[Item]
	Hidden   *[]byte
}

func (Blob) Configure(b *ant.ModelBuilder[Blob]) {
	b.Table("conf_blobs")
	b.Column(&Blobs.Hidden).Sensitive()
}

// Blobs is Blob's probe.
var Blobs = ant.Fields[Blob]()

type blobDB struct {
	ant.Context
	Blobs ant.Table[Blob]
}

// each opens a context with an empty table of Blobs on every database.
func eachBlobs(t *testing.T, fn func(t *testing.T, db *blobDB)) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, err := ant.Open[blobDB](t.Context(), target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		require.NoError(t, db.EnsureCreated(t.Context()))
		fn(t, db)
	})
}

func fullBlob() *Blob {
	item := Item{Name: "løg", Tags: [2]int{1, 2}}

	return &Blob{
		Doc:      ant.JSON[Item]{V: item},
		Maybe:    &ant.JSON[Item]{V: item},
		Raw:      json.RawMessage(`{"a": ["é", 1]}`),
		RawMaybe: new(json.RawMessage(`[1, 2]`)),
		RawNull:  sql.Null[json.RawMessage]{V: json.RawMessage(`"x"`), Valid: true},
		Data:     []byte{0, 255},
		DataPtr:  new([]byte{1}),
		DataNull: sql.Null[[]byte]{V: []byte{2}, Valid: true},
		Packed:   &ant.Gob[Item]{V: item},
		Hidden:   new([]byte{3}),
	}
}

// SQL Server read the bytes of a json.RawMessage as UTF-16, so it came back as
// other characters, and refused a NULL of no type in a binary column (#546).
func TestConformanceBytesAndNullsRoundTrip(t *testing.T) {
	eachBlobs(t, func(t *testing.T, db *blobDB) {
		ctx := t.Context()

		full := fullBlob()
		require.NoError(t, db.Blobs.Insert(ctx, full))

		empty := &Blob{}
		require.NoError(t, db.Blobs.Insert(ctx, empty))

		check := func(t *testing.T, id int64, want *Blob) {
			got, err := db.Blobs.Find(ctx, id)
			require.NoError(t, err)
			require.Equal(t, want.Doc, got.Doc)
			require.Equal(t, want.Maybe, got.Maybe)
			require.Equal(t, want.Data, got.Data)
			require.Equal(t, want.DataPtr, got.DataPtr)
			require.Equal(t, want.DataNull, got.DataNull)
			require.Equal(t, want.Packed, got.Packed)
			require.Equal(t, want.Hidden, got.Hidden)
			require.Equal(t, want.RawNull.Valid, got.RawNull.Valid)

			if want.Raw == nil {
				require.Nil(t, got.Raw)
				require.Nil(t, got.RawMaybe)

				return
			}

			require.JSONEq(t, string(want.Raw), string(got.Raw))
			require.JSONEq(t, string(*want.RawMaybe), string(*got.RawMaybe))
			require.JSONEq(t, string(want.RawNull.V), string(got.RawNull.V))
		}

		check(t, full.ID, full)
		check(t, empty.ID, empty)

		t.Run("many at once, values and NULLs mixed", func(t *testing.T) {
			rows := []*Blob{{}, fullBlob(), {}}
			_, err := db.Blobs.InsertMany(ctx, rows)
			require.NoError(t, err)

			for _, row := range rows {
				check(t, row.ID, row)
			}
		})

		t.Run("set to NULL and back", func(t *testing.T) {
			session := ant.Session(db)

			row, err := session.Blobs.Find(ctx, full.ID)
			require.NoError(t, err)

			id := row.ID
			*row = Blob{ID: id}
			err = session.SaveChanges(ctx)
			require.NoError(t, err)
			check(t, id, &Blob{})

			*row = *fullBlob()
			row.ID = id
			err = session.SaveChanges(ctx)
			require.NoError(t, err)
			check(t, id, fullBlob())
		})
	})
}

// MySQL took the value for a JSON string, which equals no object or array, so a
// condition on a JSON column matched no row (#545).
func TestConformanceConditionsOnAJSONColumn(t *testing.T) {
	eachBlobs(t, func(t *testing.T, db *blobDB) {
		ctx := t.Context()

		one := fullBlob()
		two := fullBlob()
		two.Doc.V.Name = "two"
		two.Maybe, two.Raw = nil, json.RawMessage(`{"b": 2}`)

		require.NoError(t, db.Blobs.Insert(ctx, one, two))

		none := ant.JSON[Item]{V: Item{Name: "none"}}

		for name, c := range map[string]struct {
			cond ant.Cond
			want []int64
		}{
			"eq":            {ant.Eq(&Blobs.Doc, one.Doc), []int64{one.ID}},
			"eq, no match":  {ant.Eq(&Blobs.Doc, none), nil},
			"ne":            {ant.Ne(&Blobs.Doc, one.Doc), []int64{two.ID}},
			"not eq":        {ant.Not(ant.Eq(&Blobs.Doc, one.Doc)), []int64{two.ID}},
			"in":            {ant.In(&Blobs.Doc, one.Doc, two.Doc, none), []int64{one.ID, two.ID}},
			"not in":        {ant.NotIn(&Blobs.Doc, one.Doc, none), []int64{two.ID}},
			"pointer":       {ant.Eq(&Blobs.Maybe, one.Maybe), []int64{one.ID}},
			"pointer, ne":   {ant.Ne(&Blobs.Maybe, one.Maybe), []int64{two.ID}},
			"pointer, NULL": {ant.Eq(&Blobs.Maybe, nil), []int64{two.ID}},
			"raw":           {ant.Col(&Blobs.Raw).Eq(two.Raw), []int64{two.ID}},
			"raw, pointer":  {ant.Eq(&Blobs.RawMaybe, one.RawMaybe), []int64{one.ID, two.ID}},
			"raw, sql.Null": {ant.Col(&Blobs.RawNull).Eq(one.RawNull), []int64{one.ID, two.ID}},
			"expression":    {ant.Col(&Blobs.Doc).Eq(two.Doc), []int64{two.ID}},
		} {
			t.Run(name, func(t *testing.T) {
				rows, err := db.Blobs.Where(c.cond).OrderBy(&Blobs.ID).All(ctx)
				require.NoError(t, err)

				var got []int64

				for _, row := range rows {
					got = append(got, row.ID)
				}

				require.Equal(t, c.want, got)
			})
		}

		t.Run("update and delete", func(t *testing.T) {
			n, err := db.Blobs.Where(ant.Eq(&Blobs.Doc, one.Doc)).
				Update(ctx, ant.Set(&Blobs.Doc, none))
			require.NoError(t, err)
			require.EqualValues(t, 1, n)

			n, err = db.Blobs.Where(ant.Eq(&Blobs.Doc, none)).Delete(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})
	})
}
