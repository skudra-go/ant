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
	Tags []string
}

func (LabelV2) Configure(b *ant.ModelBuilder[LabelV2]) {
	b.Table("labels")
	b.Column(&LabelV2s.Tags).Enum("tag_kind", "red", "blue")
}

type LabelV1DB struct {
	ant.Context
	Labels ant.Table[LabelV1]
}

type LabelV2DB struct {
	ant.Context
	Labels ant.Table[LabelV2]
}

var (
	LabelV1s = ant.Fields[LabelV1]()
	LabelV2s = ant.Fields[LabelV2]()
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
		require.Equal(t, []string{"red", "blue"}, found.Tags)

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

		must[LabelV1DB](p, "diff", "totext")
		must[LabelV1DB](p, "up")
		require.Contains(t, must[LabelV1DB](p, "drift"), "No drift")
		labelTags(t, p, "text[]")
		kept(t)
	})
}
