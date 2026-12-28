package value_handling

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Shout has an enum column whose type name needs quotes.
type Shout struct {
	ID     int64
	Status string
}

func (Shout) Configure(b *ant.ModelBuilder[Shout]) {
	b.Column(&Shouts.Status).Enum("Shout Status", "loud", "quiet")
}

var Shouts = ant.Fields[Shout]()

type ShoutDB struct {
	ant.Context
	Shouts ant.Table[Shout]
}

// A CASE set into an enum column runs on every database: PostgreSQL casts its
// values to the enum's type, quoted, and the others, which hold an enum in a
// plain column, cast nothing.
func TestConformanceSetCaseOnAnEnum(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[ShoutDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(ctx) })

		require.NoError(t, db.Shouts.Insert(ctx, &Shout{Status: "loud"}))
		require.NoError(t, db.Shouts.Insert(ctx, &Shout{Status: "quiet"}))

		flip := ant.Case[string]().
			When(ant.Eq(&Shouts.Status, "loud"), "quiet").
			Else("loud")

		n, err := db.Shouts.Where(ant.Gt(&Shouts.ID, int64(0))).
			Update(ctx, ant.SetExpr(&Shouts.Status, flip))
		require.NoError(t, err)
		require.EqualValues(t, 2, n)

		all, err := db.Shouts.OrderBy(&Shouts.ID).All(ctx)
		require.NoError(t, err)
		require.Equal(t, "quiet", all[0].Status)
		require.Equal(t, "loud", all[1].Status)
	})
}

// A VALUES source with an enum column runs on every database: PostgreSQL casts
// its values to the enum's type, quoted, and the others cast nothing.
func TestConformanceValuesOfAnEnum(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[ShoutDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(ctx) })

		all, err := ant.Values(db, Shout{ID: 1, Status: "loud"}, Shout{ID: 2, Status: "quiet"}).
			OrderBy(&Shouts.ID).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, all, 2)
		require.Equal(t, "quiet", all[1].Status)
	})
}

// Banner has a list of enum values, whose type name needs quotes.
type Banner struct {
	ID    int64
	Tones []string
}

func (Banner) Configure(b *ant.ModelBuilder[Banner]) {
	b.Column(&Banners.Tones).Enum("Banner Tone", "loud", "quiet")
}

var Banners = ant.Fields[Banner]()

type BannerDB struct {
	ant.Context
	Banners ant.Table[Banner]
}

type Tone string

type ToneList []string

type TextTones []string

func (t *TextTones) ScanText(text pgtype.Text) error {
	*t = TextTones{"decoded", text.String}

	return nil
}

type ToneScanCount int

func (c *ToneScanCount) Scan(any) error {
	*c++

	return nil
}

func TestConformanceEnumArrayTextScanner(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[PennantDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		got, err := ant.Raw[TextTones](db, `SELECT '{quiet}'::"Pennant Tone"[]`).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []TextTones{{"decoded", "{quiet}"}}, got)

		nullable, err := ant.Raw[*TextTones](db, `SELECT '{quiet}'::"Pennant Tone"[]`).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []*TextTones{{"decoded", "{quiet}"}}, nullable)

		type Result struct {
			Calls ToneScanCount
			Left  []Tone
			Right ToneList
		}

		rows, err := ant.Raw[Result](db, `
			SELECT 1 AS calls, a AS "left", b AS "right"
			FROM (VALUES
				(1, NULL::"Pennant Tone"[], '{quiet}'::"Pennant Tone"[]),
				(2, '{loud}', '{loud}'),
				(3, '{quiet}', NULL)
			) AS tones(id, a, b) ORDER BY id`).All(ctx)
		require.NoError(t, err)

		require.Equal(
			t,
			[]Result{
				{Calls: 1, Right: ToneList{"quiet"}},
				{Calls: 1, Left: []Tone{"loud"}, Right: ToneList{"loud"}},
				{Calls: 1, Left: []Tone{"quiet"}},
			},
			rows,
		)
	})
}

type TonePointer *ToneList

type ToneRef *Tone

type NullablePennant struct {
	ID    int64
	Tones []*Tone
}

var NullablePennants = ant.Fields[NullablePennant]()

func (NullablePennant) Configure(b *ant.ModelBuilder[NullablePennant]) {
	b.Column(&NullablePennants.Tones).Enum("nullable_tone", "quiet", "NULL")
}

type NullablePennantDB struct {
	ant.Context
	Pennants ant.Table[NullablePennant]
}

func TestConformanceNullableEnumElements(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[NullablePennantDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		row := NullablePennant{Tones: []*Tone{new(Tone("quiet")), nil, new(Tone("NULL"))}}
		require.NoError(t, db.Pennants.Insert(ctx, &row))

		found, err := db.Pennants.Find(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, row, *found)

		refs := []ToneRef{new(Tone("quiet")), nil}
		got, err := ant.Raw[[]ToneRef](db, "SELECT ?::nullable_tone[]", refs).All(ctx)
		require.NoError(t, err)
		require.Equal(t, [][]ToneRef{refs}, got)

		_, err = ant.Raw[[]Tone](db, `SELECT '{NULL}'::nullable_tone[]`).All(ctx)
		require.Error(t, err)
	})
}

type ScannedTone string

func (t *ScannedTone) Scan(src any) error {
	*t = ScannedTone("scanned " + src.(string))

	return nil
}

type Pennant struct {
	ID    int64
	Tones []Tone
	List  ToneList
}

var Pennants = ant.Fields[Pennant]()

func (Pennant) Configure(b *ant.ModelBuilder[Pennant]) {
	b.Column(&Pennants.Tones).Enum("Pennant Tone", "loud", "quiet", `a,"b"\c`, "NULL")
	b.Column(&Pennants.List).Enum("Pennant Tone", "loud", "quiet", `a,"b"\c`, "NULL")
}

type PennantDB struct {
	ant.Context
	Pennants ant.Table[Pennant]
}

func TestConformanceNamedEnumArrays(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[PennantDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		first := Pennant{Tones: []Tone{"loud", `a,"b"\c`}, List: ToneList{"quiet", "NULL"}}
		require.NoError(t, db.Pennants.Insert(ctx, &first))
		require.NoError(t, db.Pennants.Insert(ctx, &Pennant{Tones: []Tone{}, List: ToneList{}}))

		_, err = target.DB.ExecContext(
			ctx,
			"INSERT INTO pennants (tones, list) VALUES (NULL, NULL)",
		)
		require.NoError(t, err)

		found, err := db.Pennants.Find(ctx, first.ID)
		require.NoError(t, err)
		require.Equal(t, first, *found)

		session := ant.Session(db)
		all, err := session.Pennants.OrderBy(&Pennants.ID).All(ctx)
		require.NoError(t, err)
		require.Len(t, all, 3)
		require.Equal(t, []Tone{}, all[1].Tones)
		require.Equal(t, ToneList{}, all[1].List)
		require.Nil(t, all[2].Tones)
		require.Nil(t, all[2].List)

		all[0].Tones = []Tone{"quiet"}
		all[0].List = ToneList{"loud"}

		require.NoError(t, session.SaveChanges(ctx))

		reloaded, err := db.Pennants.Find(ctx, first.ID)
		require.NoError(t, err)
		require.Equal(t, *all[0], *reloaded)

		values, err := ant.Values(db, first).All(ctx)
		require.NoError(t, err)
		require.Len(t, values, 1)
		require.Equal(t, first, *values[0])

		tones, err := ant.Pluck(ctx, db.Pennants.OrderBy(&Pennants.ID), &Pennants.Tones)
		require.NoError(t, err)
		require.Equal(t, [][]Tone{{"quiet"}, {}, nil}, tones)

		scanned, err := ant.Raw[[]ScannedTone](
			db,
			"SELECT tones FROM pennants WHERE id = ?",
			first.ID,
		).
			All(ctx)
		require.NoError(t, err)
		require.Equal(t, [][]ScannedTone{{"scanned quiet"}}, scanned)

		pointers, err := ant.Raw[*TonePointer](
			db,
			"SELECT list FROM pennants WHERE id = ?",
			first.ID,
		).
			All(ctx)
		require.NoError(t, err)
		require.Len(t, pointers, 1)
		require.Equal(t, ToneList{"loud"}, **pointers[0])
	})
}

func TestConformanceNamedEnumArraysWithDefaultDriverType(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		config, err := pgx.ParseConfig(target.DSN)
		require.NoError(t, err)

		pool := stdlib.OpenDB(
			*config,
			stdlib.OptionAfterConnect(func(_ context.Context, conn *pgx.Conn) error {
				conn.TypeMap().RegisterDefaultPgType((*ToneList)(nil), "_text")
				conn.TypeMap().RegisterDefaultPgType((*ObjectTones)(nil), "jsonb")

				return nil
			}),
		)

		t.Cleanup(func() { _ = pool.Close() })

		db, err := ant.Wrap[PennantDB](target.Dialect, pool)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))

		_, err = pool.ExecContext(
			ctx,
			`INSERT INTO pennants (list) VALUES ('{{loud,quiet},{quiet,loud}}')`,
		)
		require.NoError(t, err)

		found, err := db.Pennants.Query().Single(ctx)
		require.NoError(t, err)
		require.Equal(t, ToneList{"loud", "quiet", "quiet", "loud"}, found.List)

		decoded, err := ant.Raw[ObjectTones](db, `SELECT '{}'::"Pennant Tone"[]`).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []ObjectTones{{"decoded object"}}, decoded)
	})
}

type ObjectTones []string

func (t *ObjectTones) UnmarshalJSON([]byte) error {
	*t = ObjectTones{"decoded object"}

	return nil
}

type ToneProjection struct {
	Object ObjectTones
	Absent *ToneList
	Flat   pgtype.FlatArray[string]
}

var ToneProjections = ant.Fields[ToneProjection]()

func TestConformanceNamedArraysKeepNativeDecoders(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Wrap[PennantDB](target.Dialect, target.DB)
		require.NoError(t, err)
		require.NoError(t, db.EnsureCreated(ctx))
		require.NoError(t, db.Pennants.Insert(ctx, &Pennant{}))

		view, err := ant.Project[ToneProjection](
			db.Pennants.Query(),
			ant.IntoExpr(&ToneProjections.Object, ant.SQL[ObjectTones](`'{}'::jsonb`)),
			ant.IntoExpr(&ToneProjections.Absent, ant.SQL[*ToneList](`'null'::jsonb`)),
			ant.IntoExpr(
				&ToneProjections.Flat,
				ant.SQL[pgtype.FlatArray[string]](`'{{a,b},{c,d}}'::text[]`),
			),
		).First(ctx)
		require.NoError(t, err)
		require.Equal(t, ObjectTones{"decoded object"}, view.Object)
		require.Nil(t, view.Absent)
		require.Equal(t, pgtype.FlatArray[string]{"a", "b", "c", "d"}, view.Flat)
	})
}

// An enum on a slice is an array of the enum on PostgreSQL, which inserts,
// SaveChanges and a VALUES source write (#781).
func TestConformanceArrayOfAnEnum(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[BannerDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))
		t.Cleanup(func() { _ = db.EnsureDeleted(ctx) })

		tones := func(t *testing.T, want ...[]string) {
			t.Helper()

			all, err := db.Banners.OrderBy(&Banners.ID).All(ctx)
			require.NoError(t, err)
			require.Len(t, all, len(want))

			for i, banner := range all {
				require.Equal(t, want[i], banner.Tones)
			}
		}

		_, err = db.Banners.InsertMany(ctx, []*Banner{
			{Tones: []string{"loud"}},
			{Tones: []string{"quiet", "loud"}},
		})
		require.NoError(t, err)
		tones(t, []string{"loud"}, []string{"quiet", "loud"})

		session := ant.Session(db)
		tracked, err := session.Banners.OrderBy(&Banners.ID).All(ctx)
		require.NoError(t, err)

		tracked[0].Tones = []string{"quiet"}
		tracked[1].Tones = []string{}

		require.NoError(t, session.SaveChanges(ctx))
		tones(t, []string{"quiet"}, []string{})

		values, err := ant.Values(db, Banner{ID: 1, Tones: []string{"quiet", "loud"}}).All(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"quiet", "loud"}, values[0].Tones)

		_, err = db.Banners.InsertFrom(
			ctx,
			ant.Project[Banner](
				ant.Values(db, Banner{ID: 1, Tones: []string{"loud", "loud"}}),
				ant.Into(&Banners.Tones, &Banners.Tones),
			),
		)
		require.NoError(t, err)
		tones(t, []string{"quiet"}, []string{}, []string{"loud", "loud"})
	})
}
