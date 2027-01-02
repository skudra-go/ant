package value_handling

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Kinded is embedded in Profile without a tag, so encoding/json writes its key at
// the document's root.
type Kinded struct {
	Kind string `json:"kind"`
}

// Place is a struct value inside the document.
type Place struct {
	City string  `json:"city"`
	Zip  *string `json:"zip,omitempty"`
}

// Person is behind a pointer inside the document, which the probe follows.
type Person struct {
	Name string  `json:"name"`
	Boss *Person `json:"boss,omitempty"`
}

// Code writes its own JSON, as a decimal or a uuid does, so a probe reads it as
// text.
type Code string

func (c Code) MarshalText() ([]byte, error) { return []byte(c), nil }

func (c *Code) UnmarshalText(b []byte) error {
	*c = Code(b)

	return nil
}

// Profile is the document of a JSON column, with a value of every type a probe
// reads.
type Profile struct {
	Kinded

	Address Place             `json:"address"`
	Age     int               `json:"age"`
	Score   float64           `json:"score"`
	Active  bool              `json:"active"`
	Joined  time.Time         `json:"joined"`
	Nick    *string           `json:"nick"`
	Tags    []string          `json:"tags"`
	Extra   map[string]string `json:"extra,omitempty"`
	Label   string            `json:"läbel. $x"`
	Lead    *Person           `json:"lead,omitempty"`
	Secret  string            `json:"-"`
	Hidden  string            `json:"Hidden,string"`
	Big     uint64            `json:"big"`
	Code    Code              `json:"code"`
	Zero    time.Time         `json:"zero"`
	Amp     string            `json:"a<b&c"`
	Dash    string            `json:"-x"`
}

// Member holds a Profile as JSON.
type Member struct {
	ID   int64
	Meta ant.JSON[Profile]
}

func (Member) Configure(b *ant.ModelBuilder[Member]) { b.Table("json_members") }

var Members = ant.Fields[Member]()

type MemberDB struct {
	ant.Context
	Members ant.Table[Member]
}

// MemberCity is a projection of a value inside the document.
type MemberCity struct {
	ID   int64
	City string
}

var MemberCities = ant.Fields[MemberCity]()

// KindCount counts members by a value inside the document.
type KindCount struct {
	Kind string
	N    int64
}

var KindCounts = ant.Fields[KindCount]()

func ptr[V any](v V) *V { return &v }

// openMembers creates the table with two members, and returns them.
func openMembers(t *testing.T, target testdb.Target) (*MemberDB, *Member, *Member) {
	t.Helper()

	ctx := t.Context()

	db, err := ant.Open[MemberDB](ctx, target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	require.NoError(t, db.EnsureCreated(ctx))
	t.Cleanup(func() { _ = db.EnsureDeleted(context.Background()) })

	east := time.FixedZone("UTC+3", 3*60*60)

	riga := &Member{
		Meta: ant.JSON[Profile]{
			V: Profile{
				Kinded:  Kinded{Kind: "staff"},
				Address: Place{City: "Riga", Zip: ptr("LV-1010")},
				Age:     30,
				Score:   1.5,
				Active:  true,
				// 12:04:05.123 in UTC: before the other's 13:00, though its text in
				// its own zone sorts after.
				Joined: time.Date(2026, 1, 2, 15, 4, 5, 123000000, east),
				Nick:   ptr("al"),
				Tags:   []string{"go", "sql"},
				Extra: map[string]string{
					`we'ird "k"`: "quoted",
					"a.b":        "dot",
					`back\slash`: "slashed",
					"nullstr":    "null",
				},
				Label: "ü",
				Lead:  &Person{Name: "Ann", Boss: &Person{Name: "Bo"}},
				Big:   1 << 63,
				Code:  "b",
			},
		},
	}

	tallinn := &Member{
		Meta: ant.JSON[Profile]{
			V: Profile{
				Kinded:  Kinded{Kind: "guest"},
				Address: Place{City: "Tallinn"},
				Age:     9,
				Score:   10.25,
				Joined:  time.Date(2026, 1, 2, 13, 0, 0, 0, time.UTC),
				Tags:    []string{"rust"},
				Big:     5,
				Code:    "a",
			},
		},
	}

	require.NoError(t, db.Members.Insert(ctx, riga, tallinn))
	require.Equal(t, []int64{1, 2}, []int64{riga.ID, tallinn.ID})

	return db, riga, tallinn
}

// A probe into a JSON column's value reads the value at its json path, as its
// Go type: numbers and times compare and sort as numbers and times, not as
// text, on every database (#521).
func TestJSONProbes(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, _, tallinn := openMembers(t, target)
		ctx := t.Context()

		ids := func(t *testing.T, conds ...ant.Cond) []int64 {
			t.Helper()

			got, err := ant.Pluck(ctx, db.Members.Where(conds...).OrderBy(&Members.ID), &Members.ID)
			require.NoError(t, err)

			return got
		}

		t.Run("text", func(t *testing.T) {
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Address.City, "Riga")))
			require.Equal(t, []int64{2}, ids(t, ant.Ne(&Members.Meta.V.Address.City, "Riga")))

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.In(&Members.Meta.V.Address.City, "Riga", "Vilnius")),
			)

			require.Equal(t, []int64{2}, ids(t, ant.NotIn(&Members.Meta.V.Address.City, "Riga")))
			require.Equal(t, []int64{2}, ids(t, ant.Like(&Members.Meta.V.Address.City, "Tal%")))
		})

		t.Run("numbers compare as numbers", func(t *testing.T) {
			require.Equal(t, []int64{1}, ids(t, ant.Gt(&Members.Meta.V.Age, 10)))
			require.Equal(t, []int64{2}, ids(t, ant.Lt(&Members.Meta.V.Age, 10)))
			require.Equal(t, []int64{2}, ids(t, ant.Gte(&Members.Meta.V.Score, 2.0)))
			require.Equal(t, []int64{1}, ids(t, ant.Between(&Members.Meta.V.Score, 1.0, 2.0)))

			got, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.Meta.V.Age), &Members.ID)
			require.NoError(t, err)
			require.Equal(t, []int64{2, 1}, got, "9 sorts before 30")

			ages, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.ID), &Members.Meta.V.Age)
			require.NoError(t, err)
			require.Equal(t, []int{30, 9}, ages)

			scores, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.ID), &Members.Meta.V.Score)
			require.NoError(t, err)
			require.Equal(t, []float64{1.5, 10.25}, scores)

			sum, err := ant.SumOf(ctx, db.Members.Query(), &Members.Meta.V.Age)
			require.NoError(t, err)
			require.Equal(t, 39, sum)
		})

		t.Run("bools", func(t *testing.T) {
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Active, true)))
			require.Equal(t, []int64{2}, ids(t, ant.Eq(&Members.Meta.V.Active, false)))

			got, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.ID), &Members.Meta.V.Active)
			require.NoError(t, err)
			require.Equal(t, []bool{true, false}, got)
		})

		t.Run("times compare as instants in UTC", func(t *testing.T) {
			at := time.Date(2026, 1, 2, 12, 30, 0, 0, time.UTC)

			require.Equal(t, []int64{2}, ids(t, ant.Gt(&Members.Meta.V.Joined, at)))
			require.Equal(t, []int64{1}, ids(t, ant.Lt(&Members.Meta.V.Joined, at)))

			require.Equal(
				t,
				[]int64{2},
				ids(t, ant.Eq(&Members.Meta.V.Joined, tallinn.Meta.V.Joined)),
			)

			require.Equal(
				t,
				[]int64{2},
				ids(t, ant.In(&Members.Meta.V.Joined, tallinn.Meta.V.Joined, at)),
			)

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.Between(&Members.Meta.V.Joined, at.Add(-time.Hour), at)),
			)

			got, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.Meta.V.Joined), &Members.ID)
			require.NoError(t, err)
			require.Equal(t, []int64{1, 2}, got)

			times, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.ID), &Members.Meta.V.Joined)
			require.NoError(t, err)
			require.Len(t, times, 2)
			// SQLite reads a time to the millisecond, as it formats one.
			require.WithinDuration(
				t,
				time.Date(2026, 1, 2, 12, 4, 5, 123000000, time.UTC),
				times[0],
				0,
			)

			require.True(t, tallinn.Meta.V.Joined.Equal(times[1]), "%v", times[1])
		})

		t.Run("null and missing keys", func(t *testing.T) {
			// nick is null in the second; zip is left out of it by omitempty.
			require.Equal(t, []int64{2}, ids(t, ant.IsNull(&Members.Meta.V.Nick)))
			require.Equal(t, []int64{2}, ids(t, ant.IsNull(&Members.Meta.V.Address.Zip)))
			require.Equal(t, []int64{1}, ids(t, ant.IsNotNull(&Members.Meta.V.Nick)))
			require.Equal(t, []int64{1, 2}, ids(t, ant.JSONHas(&Members.Meta.V.Nick)))
			require.Equal(t, []int64{1}, ids(t, ant.JSONHas(&Members.Meta.V.Address.Zip)))
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Nick, ptr("al"))))
			require.Equal(t, []int64{2}, ids(t, ant.Eq(&Members.Meta.V.Nick, nil)))
			// Ne matches a missing value, as Go's != does with a nil pointer.
			require.Equal(
				t,
				[]int64{2},
				ids(t, ant.Ne(&Members.Meta.V.Address.Zip, ptr("LV-1010"))),
			)

			nicks, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.ID), &Members.Meta.V.Nick)
			require.NoError(t, err)
			require.Equal(t, []*string{ptr("al"), nil}, nicks)
		})

		t.Run("embedded structs, pointers and odd keys", func(t *testing.T) {
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Kind, "staff")))
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Label, "ü")))
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Lead.Name, "Ann")))
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Lead.Boss.Name, "Bo")))
			require.Equal(t, []int64{2}, ids(t, ant.IsNull(&Members.Meta.V.Lead.Name)))
		})

		t.Run("projections and grouping", func(t *testing.T) {
			got, err := ant.Project[MemberCity](
				db.Members.OrderBy(&Members.Meta.V.Address.City),
				ant.Into(&MemberCities.ID, &Members.ID),
				ant.Into(&MemberCities.City, &Members.Meta.V.Address.City),
			).All(ctx)
			require.NoError(t, err)
			require.Equal(t, []MemberCity{{1, "Riga"}, {2, "Tallinn"}}, got)

			kinds, err := ant.Pluck(
				ctx,
				db.Members.Where(ant.Gt(&Members.Meta.V.Score, 0.0)).OrderBy(&Members.Meta.V.Kind),
				&Members.Meta.V.Kind,
			)
			require.NoError(t, err)
			require.Equal(t, []string{"guest", "staff"}, kinds)

			counts, err := ant.Project[KindCount](
				db.Members.GroupBy(&Members.Meta.V.Kind),
				ant.Into(&KindCounts.Kind, &Members.Meta.V.Kind),
				ant.IntoExpr(&KindCounts.N, ant.Count()),
			).All(ctx)
			require.NoError(t, err)
			require.ElementsMatch(t, []KindCount{{"guest", 1}, {"staff", 1}}, counts)

			require.Equal(
				t,
				[]int64{1, 2},
				ids(t, ant.EqCol(&Members.Meta.V.Age, &Members.Meta.V.Age)),
			)
		})

		// A uint64 past the largest int64 compares as the number it is, where a
		// cast to a signed integer overflowed or read it wrong (#521).
		t.Run("unsigned integers", func(t *testing.T) {
			require.Equal(t, []int64{1}, ids(t, ant.Gt(&Members.Meta.V.Big, uint64(10))))
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Big, uint64(1<<63))))
			require.Equal(t, []int64{2}, ids(t, ant.Lt(&Members.Meta.V.Big, uint64(1<<63))))

			got, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.Meta.V.Big), &Members.ID)
			require.NoError(t, err)
			require.Equal(t, []int64{2, 1}, got)

			bigs, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.ID), &Members.Meta.V.Big)

			if target.Name == "sqlite" {
				// SQLite reads an integer past the largest int64 as a real,
				// which compares as one but reads into no uint64.
				require.Error(t, err)

				return
			}

			require.NoError(t, err)
			require.Equal(t, []uint64{1 << 63, 5}, bigs)
		})

		// A zero time, which a document holds for a field never set, matches
		// time.Time{} on every database (#521).
		t.Run("zero time", func(t *testing.T) {
			require.Equal(t, []int64{1, 2}, ids(t, ant.Eq(&Members.Meta.V.Zero, time.Time{})))
			require.Equal(t, []int64{1, 2}, ids(t, ant.In(&Members.Meta.V.Zero, time.Time{})))
			require.Empty(t, ids(t, ant.Gt(&Members.Meta.V.Zero, time.Time{})))
		})

		// A type that writes its own JSON is read as text: equal or not, but
		// not ordered by its value, which text would get wrong (#521).
		t.Run("a type that writes its own JSON", func(t *testing.T) {
			require.Equal(t, []int64{1}, ids(t, ant.Eq(&Members.Meta.V.Code, Code("b"))))
			require.Equal(t, []int64{2}, ids(t, ant.In(&Members.Meta.V.Code, Code("a"), Code("c"))))

			for name, cond := range map[string]ant.Cond{
				"Gt":      ant.Gt(&Members.Meta.V.Code, Code("a")),
				"Gte":     ant.Gte(&Members.Meta.V.Code, Code("a")),
				"Lt":      ant.Lt(&Members.Meta.V.Code, Code("a")),
				"Lte":     ant.Lte(&Members.Meta.V.Code, Code("a")),
				"Between": ant.Between(&Members.Meta.V.Code, Code("a"), Code("b")),
			} {
				_, _, err := db.Members.Where(cond).ToSQL(ctx)
				require.ErrorIs(t, err, ant.ErrJSONPath, name)
				require.ErrorContains(t, err, "as text", name)
			}

			got, err := ant.Pluck(ctx, db.Members.OrderBy(&Members.Meta.V.Code), &Members.ID)
			require.NoError(t, err)
			require.Equal(t, []int64{2, 1}, got, "ordered as text")
		})

		// Keyset paging seeks by columns; Chunk pages by offset, so it orders
		// by a value inside the document (#521).
		t.Run("paging", func(t *testing.T) {
			_, err := db.Members.OrderBy(&Members.Meta.V.Age).After(ctx, "", 1)
			require.ErrorIs(t, err, ant.ErrJSONPath)
			require.ErrorContains(t, err, "JSON")
			require.NotErrorIs(t, err, ant.ErrCursor)

			var chunked []int64

			err = db.Members.OrderBy(&Members.Meta.V.Age).Chunk(ctx, 1, func(page []*Member) error {
				for _, m := range page {
					chunked = append(chunked, m.ID)
				}

				return nil
			})
			require.NoError(t, err)
			require.Equal(t, []int64{2, 1}, chunked)
		})

		// A probe into the value is read, never written or configured, and one
		// that names nothing encoding/json writes is refused, naming it.
		t.Run("refusals", func(t *testing.T) {
			_, err := db.Members.Where(ant.Eq(&Members.ID, 1)).
				Update(ctx, ant.Set(&Members.Meta.V.Address.City, "x"))
			require.ErrorIs(t, err, ant.ErrJSONPath)

			_, err = db.Members.Where(ant.Eq(&Members.ID, 1)).
				Update(ctx, ant.Inc(&Members.Meta.V.Age, 1))
			require.ErrorIs(t, err, ant.ErrJSONPath)

			_, _, err = db.Members.Order(ant.F(&Members.Meta.V.Age).Asc()).ToSQL(ctx)
			require.ErrorIs(t, err, ant.ErrJSONPath)

			for name, cond := range map[string]ant.Cond{
				`json:"-"`:            ant.Eq(&Members.Meta.V.Secret, "x"),
				`json:",string"`:      ant.Eq(&Members.Meta.V.Hidden, "x"),
				"an object":           ant.Eq(&Members.Meta.V.Address, Place{}),
				"an array":            ant.Col(&Members.Meta.V.Tags).IsNotNull(),
				"JSONHas of a column": ant.JSONHas(&Members.Meta),
				"EqCol of objects":    ant.EqCol(&Members.Meta.V.Address, &Members.Meta.V.Address),
				"Between objects":     ant.Between(&Members.Meta.V.Address, Place{}, Place{}),
				"Like of an object":   ant.Like(&Members.Meta.V.Address, "x%"),
				"InSub of an array": ant.InSub(
					&Members.Meta.V.Tags,
					ant.SubOf(db.Members.Query(), &Members.Meta.V.Tags),
				),
			} {
				_, _, err := db.Members.Where(cond).ToSQL(ctx)
				require.ErrorIs(t, err, ant.ErrJSONPath, name)
			}

			_, _, err = db.Members.Where(ant.Eq(&Members.Meta.V.Secret, "x")).ToSQL(ctx)
			require.ErrorContains(t, err, "Member.Meta.V.Secret")

			_, err = ant.Pluck(ctx, db.Members.Query(), &Members.Meta.V.Address)
			require.ErrorIs(t, err, ant.ErrJSONPath)

			// A key encoding/json escapes (<, >, &, U+2028, U+2029), or one
			// that starts with -, reads differently on each database, so it is
			// refused on all of them, naming the field and the key (#521).
			for key, field := range map[string]*string{
				"a<b&c": &Members.Meta.V.Amp,
				"-x":    &Members.Meta.V.Dash,
			} {
				_, _, err := db.Members.Where(ant.Eq(field, "x")).ToSQL(ctx)
				require.ErrorIs(t, err, ant.ErrJSONPath, key)
				require.ErrorContains(t, err, key)
				require.ErrorContains(t, err, "json tag")
			}

			// An object or an array is there or not, which IsNull asks.
			require.Equal(t, []int64{1, 2}, ids(t, ant.IsNotNull(&Members.Meta.V.Address)))
			require.Equal(t, []int64{1}, ids(t, ant.IsNotNull(&Members.Meta.V.Lead)))
		})

		t.Run("an update and a delete filter by a value inside", func(t *testing.T) {
			n, err := db.Members.Where(ant.Eq(&Members.Meta.V.Address.City, "Nowhere")).
				Update(ctx, ant.Set(&Members.Meta, ant.JSON[Profile]{}))
			require.NoError(t, err)
			require.Zero(t, n)

			n, err = db.Members.Where(ant.Eq(&Members.Meta.V.Address.City, "Nowhere")).Delete(ctx)
			require.NoError(t, err)
			require.Zero(t, n)
		})
	})
}

// The portable JSON conditions read the same on every database (#523).
func TestJSONConditions(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, _, _ := openMembers(t, target)
		ctx := t.Context()

		ids := func(t *testing.T, conds ...ant.Cond) []int64 {
			t.Helper()

			got, err := ant.Pluck(ctx, db.Members.Where(conds...).OrderBy(&Members.ID), &Members.ID)
			require.NoError(t, err)

			return got
		}

		t.Run("contains", func(t *testing.T) {
			cases := []struct {
				name  string
				cond  ant.Cond
				match []int64
			}{
				{"an element", ant.JSONContains(&Members.Meta.V.Tags, []string{"go"}), []int64{1}},
				{
					"elements",
					ant.JSONContains(&Members.Meta.V.Tags, []string{"sql", "go"}),
					[]int64{1},
				},
				{
					"a missing element",
					ant.JSONContains(&Members.Meta.V.Tags, []string{"go", "rust"}),
					nil,
				},
				{"no elements", ant.JSONContains(&Members.Meta.V.Tags, []string{}), []int64{1, 2}},
				{
					"a scalar in the array",
					ant.JSONContains(&Members.Meta.V.Tags, "rust"),
					[]int64{2},
				},
				{
					"a nested object",
					ant.JSONContains(
						&Members.Meta,
						map[string]any{"address": map[string]any{"city": "Tallinn"}},
					),
					[]int64{2},
				},
				{
					"a number",
					ant.JSONContains(&Members.Meta, map[string]any{"age": 30}),
					[]int64{1},
				},
				{
					"a number as text",
					ant.JSONContains(&Members.Meta, map[string]any{"age": "30"}),
					nil,
				},
				{
					"a fraction",
					ant.JSONContains(&Members.Meta, map[string]any{"score": 10.25}),
					[]int64{2},
				},
				{
					"true",
					ant.JSONContains(&Members.Meta, map[string]any{"active": true}),
					[]int64{1},
				},
				{
					"false",
					ant.JSONContains(&Members.Meta, map[string]any{"active": false}),
					[]int64{2},
				},
				{"null", ant.JSONContains(&Members.Meta, map[string]any{"nick": nil}), []int64{2}},
				{
					"an object at a probe",
					ant.JSONContains(
						&Members.Meta.V.Address,
						Place{City: "Riga", Zip: ptr("LV-1010")},
					),
					[]int64{1},
				},
				{
					"an odd key",
					ant.JSONContains(
						&Members.Meta.V.Extra,
						map[string]string{`we'ird "k"`: "quoted"},
					),
					[]int64{1},
				},
				{
					"an object in an array",
					ant.JSONContains(
						&Members.Meta,
						map[string]any{
							"lead": map[string]any{"boss": map[string]any{"name": "Bo"}},
						},
					),
					[]int64{1},
				},
			}

			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					got := ids(t, c.cond)

					if c.match == nil {
						require.Empty(t, got)

						return
					}

					require.Equal(t, c.match, got)
				})
			}
		})

		t.Run("a value that cannot be JSON is an error", func(t *testing.T) {
			_, err := db.Members.Where(ant.JSONContains(&Members.Meta, make(chan int))).Count(ctx)
			require.Error(t, err)
		})

		t.Run("has key", func(t *testing.T) {
			require.Equal(t, []int64{1, 2}, ids(t, ant.JSONHasKey(&Members.Meta, "address")))
			require.Equal(t, []int64{1}, ids(t, ant.JSONHasKey(&Members.Meta.V.Address, "zip")))

			require.Equal(
				t,
				[]int64{1, 2},
				ids(t, ant.JSONHasKey(&Members.Meta, "nick")),
				"a null is there",
			)

			require.Equal(t, []int64{1}, ids(t, ant.JSONHasKey(&Members.Meta.V.Extra, "a.b")))

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONHasKey(&Members.Meta.V.Extra, `we'ird "k"`)),
			)

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONHasKey(&Members.Meta.V.Extra, `back\slash`)),
			)

			require.Empty(
				t,
				ids(t, ant.JSONHasKey(&Members.Meta.V.Tags, "go")),
				"an array has no keys",
			)

			require.Empty(
				t,
				ids(t, ant.JSONHasKey(&Members.Meta.V.Tags, "0")),
				"an array has no keys",
			)

			require.Empty(t, ids(t, ant.JSONHasKey(&Members.Meta, "missing")))
		})

		// A JSON null is NULL, a string "null" is not: MariaDB's NULLIF read both
		// alike.
		t.Run("a string null is not a JSON null", func(t *testing.T) {
			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONText(&Members.Meta.V.Extra, "nullstr").Eq("null")),
			)

			require.Equal(
				t,
				[]int64{2},
				ids(t, ant.JSONText(&Members.Meta.V.Extra, "nullstr").IsNull()),
				"a missing key is NULL",
			)

			require.Equal(
				t,
				[]int64{2},
				ids(t, ant.JSONText(&Members.Meta, "nick").IsNull()),
				"a JSON null is NULL",
			)

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONText(&Members.Meta, "nick").IsNotNull()),
			)
		})

		// The keys a probe refuses are refused as strings too (#521, #523).
		t.Run("keys read differently on each database", func(t *testing.T) {
			for _, key := range []string{"a<b", "a>b", "a&b", "a\u2028b", "a\u2029b", "-", "-1", "a\tb", "a\nb", "a\x00b", "a\x7fb"} {
				for name, cond := range map[string]ant.Cond{
					"JSONHasKey": ant.JSONHasKey(&Members.Meta, key),
					"JSONText":   ant.JSONText(&Members.Meta, "address", key).IsNull(),
				} {
					_, _, err := db.Members.Where(cond).ToSQL(ctx)
					require.ErrorIs(t, err, ant.ErrJSONPath, "%s %q", name, key)
				}
			}

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONHasKey(&Members.Meta.V.Extra, "a.b")),
				"a dot is no dash",
			)
		})

		t.Run("length", func(t *testing.T) {
			require.Equal(t, []int64{1}, ids(t, ant.JSONLength(&Members.Meta.V.Tags).Gt(1)))
			require.Equal(t, []int64{2}, ids(t, ant.JSONLength(&Members.Meta.V.Tags).Eq(1)))

			require.Equal(
				t,
				[]int64{1, 2},
				ids(t, ant.JSONLength(&Members.Meta.V.Address).IsNull()),
				"an object is no array",
			)

			require.Equal(
				t,
				[]int64{1, 2},
				ids(t, ant.JSONLength(&Members.Meta.V.Age).IsNull()),
				"a number is no array",
			)

			got, err := ant.Pluck(
				ctx,
				db.Members.Order(ant.JSONLength(&Members.Meta.V.Tags).Asc()),
				&Members.ID,
			)
			require.NoError(t, err)
			require.Equal(t, []int64{2, 1}, got)
		})

		t.Run("text", func(t *testing.T) {
			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONText(&Members.Meta, "address", "city").Eq("Riga")),
			)

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONText(&Members.Meta.V.Extra, "a.b").Eq("dot")),
			)

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONText(&Members.Meta.V.Extra, `we'ird "k"`).Eq("quoted")),
			)

			require.Equal(
				t,
				[]int64{1},
				ids(t, ant.JSONText(&Members.Meta.V.Extra, `back\slash`).Eq("slashed")),
			)

			require.Equal(t, []int64{1}, ids(t, ant.JSONText(&Members.Meta, "age").Eq("30")))
			require.Equal(t, []int64{2}, ids(t, ant.JSONText(&Members.Meta, "nick").IsNull()))
			require.Equal(t, []int64{1, 2}, ids(t, ant.JSONText(&Members.Meta, "nothing").IsNull()))
		})
	})
}

// Vault keeps a secret inside a sensitive JSON column.
type Vault struct {
	ID   int64
	Data ant.JSON[VaultData]
}

// VaultData is the document.
type VaultData struct {
	Pin string `json:"pin"`
}

func (Vault) Configure(b *ant.ModelBuilder[Vault]) {
	b.Table("json_vaults")
	b.Column(&Vaults.Data).Sensitive()
}

var Vaults = ant.Fields[Vault]()

type VaultDB struct {
	ant.Context
	Vaults ant.Table[Vault]
}

// A value compared with one inside a sensitive JSON column is as secret as the
// column, through a probe, JSONContains, and an expression of raw SQL (#521).
func TestJSONProbesHideSensitiveValues(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var logs bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

		db, err := ant.Open[VaultDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithLogger(logger, ant.LogValues()),
		)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(context.Background()) })

		require.NoError(
			t,
			db.Vaults.Insert(ctx, &Vault{Data: ant.JSON[VaultData]{V: VaultData{Pin: "open"}}}),
		)

		logs.Reset()

		for _, cond := range []ant.Cond{
			ant.Eq(&Vaults.Data.V.Pin, "hunter1"),
			ant.In(&Vaults.Data.V.Pin, "hunter2", "open"),
			ant.JSONContains(&Vaults.Data, map[string]string{"pin": "hunter3"}),
			ant.SQLCond("? = ?", ant.Col(&Vaults.Data.V.Pin), "hunter4"),
		} {
			_, err := db.Vaults.Where(cond).Count(ctx)
			require.NoError(t, err)
		}

		require.NotEmpty(t, logs.String())
		require.NotContains(t, logs.String(), "hunter")
		require.Contains(t, logs.String(), "[redacted]")
	})
}

// Note keeps its document in PostgreSQL's json type, not jsonb.
type Note struct {
	ID   int64
	Body ant.JSON[Place]
}

func (Note) Configure(b *ant.ModelBuilder[Note]) {
	b.Table("json_notes")
	b.Column(&Notes.Body).Type("json")
}

var Notes = ant.Fields[Note]()

type NoteDB struct {
	ant.Context
	Notes ant.Table[Note]
}

// On a json column, not jsonb, PostgreSQL reads values through a probe and
// JSONText, and refuses the conditions that need jsonb's operators and
// functions with its own error: ant cannot tell the column's type from the
// model alone, as a json column on MySQL takes them all (#523).
func TestJSONConditionsOnPostgresJSON(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[NoteDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(context.Background()) })

		require.NoError(
			t,
			db.Notes.Insert(ctx, &Note{Body: ant.JSON[Place]{V: Place{City: "Riga"}}}),
		)

		n, err := db.Notes.Where(ant.Eq(&Notes.Body.V.City, "Riga")).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		n, err = db.Notes.Where(ant.JSONText(&Notes.Body, "city").Eq("Riga")).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)

		for name, cond := range map[string]ant.Cond{
			"JSONHas":      ant.JSONHas(&Notes.Body.V.City),
			"JSONHasKey":   ant.JSONHasKey(&Notes.Body, "city"),
			"JSONLength":   ant.JSONLength(&Notes.Body).Gt(0),
			"JSONContains": ant.JSONContains(&Notes.Body, map[string]string{"city": "Riga"}),
		} {
			_, err := db.Notes.Where(cond).Count(ctx)
			require.ErrorContains(t, err, "does not exist", name)
		}
	})
}

// Sparse keeps documents that are the JSON null when left empty: a pointer, a
// map and a slice.
type Sparse struct {
	ID     int64
	Place  ant.JSON[*Place]
	Labels ant.JSON[map[string]string]
	Tags   ant.JSON[[]string]
}

func (Sparse) Configure(b *ant.ModelBuilder[Sparse]) { b.Table("json_sparse") }

var Sparses = ant.Fields[Sparse]()

type SparseDB struct {
	ant.Context
	Sparses ant.Table[Sparse]
}

// A row whose document is the JSON null does not fail a condition on the table,
// which SQL Server's JSON functions did (#635).
func TestJSONNullDocument(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[SparseDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(context.Background()) })

		full := &Sparse{
			Place:  ant.JSON[*Place]{V: &Place{City: "Riga"}},
			Labels: ant.JSON[map[string]string]{V: map[string]string{"a": "b"}},
			Tags:   ant.JSON[[]string]{V: []string{"go"}},
		}

		empty := &Sparse{}
		require.NoError(t, db.Sparses.Insert(ctx, full, empty))

		for name, tc := range map[string]struct {
			cond ant.Cond
			want []int64
		}{
			"field":             {ant.Eq(&Sparses.Place.V.City, "Riga"), []int64{full.ID}},
			"field is null":     {ant.IsNull(&Sparses.Place.V.City), []int64{empty.ID}},
			"text":              {ant.JSONText(&Sparses.Labels, "a").Eq("b"), []int64{full.ID}},
			"text of the whole": {ant.JSONText(&Sparses.Place, "city").IsNull(), []int64{empty.ID}},
			"has":               {ant.JSONHas(&Sparses.Place.V.City), []int64{full.ID}},
			"has key":           {ant.JSONHasKey(&Sparses.Labels, "a"), []int64{full.ID}},
			"no key":            {ant.Not(ant.JSONHasKey(&Sparses.Labels, "a")), []int64{empty.ID}},
			"length":            {ant.JSONLength(&Sparses.Tags).Eq(1), []int64{full.ID}},
			"no length":         {ant.JSONLength(&Sparses.Tags).IsNull(), []int64{empty.ID}},
			"contains object": {
				ant.JSONContains(&Sparses.Place, map[string]any{"city": "Riga"}),
				[]int64{full.ID},
			},
			"does not contain": {
				ant.Not(ant.JSONContains(&Sparses.Place, map[string]any{"city": "Riga"})),
				[]int64{empty.ID},
			},
			"contains element": {ant.JSONContains(&Sparses.Tags, []string{"go"}), []int64{full.ID}},
			"contains scalar":  {ant.JSONContains(&Sparses.Tags, "go"), []int64{full.ID}},
			"contains null":    {ant.JSONContains(&Sparses.Tags, nil), []int64{empty.ID}},
		} {
			t.Run(name, func(t *testing.T) {
				rows, err := db.Sparses.Where(tc.cond).All(ctx)
				require.NoError(t, err)

				ids := []int64{}

				for _, row := range rows {
					ids = append(ids, row.ID)
				}

				require.Equal(t, tc.want, ids)
			})
		}
	})
}

// SQL Server 2025's json type, on a column made by hand or with Type("json"),
// reads the same as the nvarchar(max) ant makes: JSON_QUERY gives json there,
// which LTRIM does not take (#680).
func TestJSONConditionsOnSQLServerJSONType(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlserver"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		var typeID sql.NullInt64

		require.NoError(t, target.DB.QueryRowContext(ctx, "SELECT TYPE_ID(N'json')").Scan(&typeID))

		if !typeID.Valid {
			t.Skip("this server has no json type, which SQL Server has from 2025")
		}

		_, err := target.DB.ExecContext(
			ctx,
			"CREATE TABLE json_members (id bigint IDENTITY PRIMARY KEY, meta json NOT NULL)",
		)
		require.NoError(t, err)

		db, _, _ := openMembers(t, target)

		for name, c := range map[string]struct {
			cond  ant.Cond
			match []int64
		}{
			"JSONHas":    {ant.JSONHas(&Members.Meta.V.Address.Zip), []int64{1}},
			"JSONHasKey": {ant.JSONHasKey(&Members.Meta, "nick"), []int64{1, 2}},
			"JSONLength": {ant.JSONLength(&Members.Meta.V.Tags).Eq(2), []int64{1}},
			"contains elements": {
				ant.JSONContains(&Members.Meta.V.Tags, []string{"go"}),
				[]int64{1},
			},
			"contains a scalar": {ant.JSONContains(&Members.Meta.V.Tags, "rust"), []int64{2}},
			"contains an object": {
				ant.JSONContains(
					&Members.Meta,
					map[string]any{"address": map[string]any{"city": "Tallinn"}},
				),
				[]int64{2},
			},
		} {
			got, err := ant.Pluck(ctx, db.Members.Where(c.cond).OrderBy(&Members.ID), &Members.ID)
			require.NoError(t, err, name)
			require.Equal(t, c.match, got, name)
		}
	})
}
