package migrations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// LabelV1 keeps its tags as text[].
type LabelV1 struct {
	ID   int64
	Tags []string
}

func (LabelV1) Configure(b *ant.ModelBuilder[LabelV1]) { b.Table("labels") }

// LabelV2 keeps them as an array of an enum.
type LabelV2 struct {
	ID   int64
	Tags LabelTags
}

type LabelTags []string

func (LabelV2) Configure(b *ant.ModelBuilder[LabelV2]) {
	b.Table("labels")
	b.Column(&LabelV2s.Tags).Enum("tag_kind", "red", "blue")
}

// LabelV3 has an enum without blue, and a second array of it that is required.
type LabelV3 struct {
	ID    int64
	Tags  []string
	Extra []string
}

func (LabelV3) Configure(b *ant.ModelBuilder[LabelV3]) {
	b.Table("labels")
	b.Column(&LabelV3s.Tags).Enum("tag_kind", "green", "red")
	b.Column(&LabelV3s.Extra).Enum("tag_kind", "green", "red").NotNull()
}

type LabelV1DB struct {
	ant.Context
	Labels ant.Table[LabelV1]
}

type LabelV2DB struct {
	ant.Context
	Labels ant.Table[LabelV2]
}

type LabelV3DB struct {
	ant.Context
	Labels ant.Table[LabelV3]
}

var (
	LabelV2s = ant.Fields[LabelV2]()
	LabelV3s = ant.Fields[LabelV3]()
)

func labelTags(t *testing.T, p *project, columnType string) {
	t.Helper()

	require.Equal(t, columnType, scalar[string](
		p,
		"SELECT format_type(atttypid, NULL) FROM pg_attribute WHERE attrelid = 'labels'::regclass AND attname = 'tags'",
	))
}

// An enum on a slice is an array of the enum (#781).
func TestEnumOnASliceIsAnArray(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[LabelV2DB](p, "diff", "start")
		must[LabelV2DB](p, "up")
		require.Contains(t, must[LabelV2DB](p, "drift"), "No drift")
		labelTags(t, p, "tag_kind[]")

		db, err := ant.Open[LabelV2DB](t.Context(), p.target.Dialect, p.target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		label := LabelV2{Tags: []string{"red", "blue"}}
		require.NoError(t, db.Labels.Insert(t.Context(), &label))

		found, err := db.Labels.Find(t.Context(), label.ID)
		require.NoError(t, err)
		require.Equal(t, LabelTags{"red", "blue"}, found.Tags)

		_, err = p.target.DB.ExecContext(
			t.Context(),
			"INSERT INTO labels (tags) VALUES ('{green}')",
		)
		require.ErrorContains(t, err, "tag_kind")
	})
}

func TestTextArrayBecomesAnEnumArrayAndBack(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[LabelV1DB](p, "diff", "start")
		must[LabelV1DB](p, "up")
		p.sql("INSERT INTO labels (tags) VALUES ('{red,blue}'), ('{}')")

		kept := func(t *testing.T) {
			t.Helper()

			require.Equal(t, "{red,blue} {}", scalar[string](
				p,
				"SELECT string_agg(tags::text, ' ' ORDER BY id) FROM labels",
			))
		}

		must[LabelV2DB](p, "diff", "toenum")
		must[LabelV2DB](p, "up")
		require.Contains(t, must[LabelV2DB](p, "drift"), "No drift")
		labelTags(t, p, "tag_kind[]")
		kept(t)

		db, err := ant.Wrap[LabelV2DB](p.target.Dialect, p.target.DB)
		require.NoError(t, err)
		labels, err := db.Labels.OrderBy(&LabelV2s.ID).All(t.Context())
		require.NoError(t, err)
		require.Len(t, labels, 2)
		require.Equal(t, LabelTags{"red", "blue"}, labels[0].Tags)
		require.Equal(t, LabelTags{}, labels[1].Tags)

		must[LabelV1DB](p, "diff", "totext")
		must[LabelV1DB](p, "up")
		require.Contains(t, must[LabelV1DB](p, "drift"), "No drift")
		labelTags(t, p, "text[]")
		kept(t)
	})
}

type RenamedLabel struct {
	ID   int64
	Tags []string
}

var RenamedLabels = ant.Fields[RenamedLabel]()

func (RenamedLabel) Configure(b *ant.ModelBuilder[RenamedLabel]) {
	b.Table("labels")
	b.Column(&RenamedLabels.Tags).Enum("TAG_KIND", "red")
}

type RenamedLabelDB struct {
	ant.Context
	Labels ant.Table[RenamedLabel]
}

func TestEnumArrayChangesTypeName(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[LabelV2DB](p, "diff", "start")
		must[LabelV2DB](p, "up")
		p.sql(`INSERT INTO labels (tags) VALUES ('{red}'), ('{}'), (NULL), ('{blue}')`)

		must[RenamedLabelDB](p, "diff", "rename_kind")
		_, err := run[RenamedLabelDB](p, "up")
		require.ErrorContains(t, err, `invalid input value for enum "TAG_KIND": "blue"`)
		labelTags(t, p, "tag_kind[]")

		p.sql(`DELETE FROM labels WHERE tags = '{blue}'`)
		must[RenamedLabelDB](p, "up")
		require.Contains(t, must[RenamedLabelDB](p, "drift"), "No drift")
		labelTags(t, p, `"TAG_KIND"[]`)

		require.Equal(t, "{red} {} NULL", scalar[string](
			p,
			"SELECT string_agg(coalesce(tags::text, 'NULL'), ' ' ORDER BY id) FROM labels",
		))
	})
}

type ScalarLabel struct {
	ID   int64
	Tags *string
}

var ScalarLabels = ant.Fields[ScalarLabel]()

func (ScalarLabel) Configure(b *ant.ModelBuilder[ScalarLabel]) {
	b.Table("labels")
	b.Column(&ScalarLabels.Tags).Enum("tag_kind", "red", "blue")
}

type ScalarLabelDB struct {
	ant.Context
	Labels ant.Table[ScalarLabel]
}

func TestScalarEnumBecomesAnEnumArray(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[ScalarLabelDB](p, "diff", "start")
		must[ScalarLabelDB](p, "up")
		labelTags(t, p, "tag_kind")
		p.sql("INSERT INTO labels (tags) VALUES ('red'), (NULL)")

		must[LabelV2DB](p, "diff", "toarray")
		must[LabelV2DB](p, "up")
		require.Contains(t, must[LabelV2DB](p, "drift"), "No drift")
		labelTags(t, p, "tag_kind[]")

		require.Equal(t, "{red} NULL", scalar[string](
			p,
			"SELECT string_agg(coalesce(tags::text, 'NULL'), ' ' ORDER BY id) FROM labels",
		))
	})
}

// An enum that loses a value is made again under its arrays too, and a new array
// that is required is empty in the rows that are there.
func TestEnumOfAnArrayLosesAValue(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[LabelV2DB](p, "diff", "start")
		must[LabelV2DB](p, "up")
		p.sql("INSERT INTO labels (tags) VALUES ('{red,red}'), ('{}')")

		must[LabelV3DB](p, "diff", "fewer")
		must[LabelV3DB](p, "up")
		require.Contains(t, must[LabelV3DB](p, "drift"), "No drift")
		labelTags(t, p, "tag_kind[]")

		require.Equal(t, "{red,red}{} {}{}", scalar[string](
			p,
			"SELECT string_agg(tags::text || extra::text, ' ' ORDER BY id) FROM labels",
		))
	})
}

// PosterV1 has an array of an enum whose name needs quotes, and a code that a
// check compares.
type PosterV1 struct {
	ID    int64
	Tones []string
	Code  string
}

func (PosterV1) Configure(b *ant.ModelBuilder[PosterV1]) {
	b.Table("posters")
	b.Column(&PosterV1s.Tones).Enum("Poster Tone", "loud", "quiet")
	b.Check("posters_code", "code <> '0'")
}

// PosterV2 loses a value of the enum, and its code becomes a number.
type PosterV2 struct {
	ID    int64
	Tones []string
	Code  int64
}

func (PosterV2) Configure(b *ant.ModelBuilder[PosterV2]) {
	b.Table("posters")
	b.Column(&PosterV2s.Tones).Enum("Poster Tone", "loud")
	b.Check("posters_code", "code <> '0'")
}

type PosterV1DB struct {
	ant.Context
	Posters ant.Table[PosterV1]
}

type PosterV2DB struct {
	ant.Context
	Posters ant.Table[PosterV2]
}

var (
	PosterV1s = ant.Fields[PosterV1]()
	PosterV2s = ant.Fields[PosterV2]()
)

// One plan makes an enum again under an array of it and gives another column of
// the table a new type.
func TestEnumArrayAndAnotherColumnChangeTogether(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[PosterV1DB](p, "diff", "start")
		must[PosterV1DB](p, "up")
		require.Contains(t, must[PosterV1DB](p, "drift"), "No drift")
		p.sql("INSERT INTO posters (tones, code) VALUES ('{loud}', '7')")

		must[PosterV2DB](p, "diff", "both")
		must[PosterV2DB](p, "up")
		require.Contains(t, must[PosterV2DB](p, "drift"), "No drift")

		require.Equal(t, `{loud} 7 "Poster Tone"[] bigint`, scalar[string](
			p,
			"SELECT concat_ws(' ', tones, code, pg_typeof(tones), pg_typeof(code)) FROM posters",
		))

		_, err := p.target.DB.ExecContext(t.Context(), "INSERT INTO posters (code) VALUES (0)")
		require.ErrorContains(t, err, "posters_code", "the check is back")
	})
}
