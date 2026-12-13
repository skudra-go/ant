package fixture

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// JrEssay owns notes through a polymorphic key, as JrVideo does.
type JrEssay struct {
	ID       int64
	Title    string
	LastNote *JrNote
	Heavy    *JrNote
	Top      *JrNote
	LastTag  *JrTag
}

func (JrEssay) Configure(b *ant.ModelBuilder[JrEssay]) {
	b.Table("jr_essays")

	b.HasOne(&JrEssays.LastNote).
		ForeignKey(&JrNotes.OwnerID).
		Morph(&JrNotes.OwnerType, "essay").
		Latest(&JrNotes.ID)

	b.HasOne(&JrEssays.Heavy).
		ForeignKey(&JrNotes.OwnerID).
		Morph(&JrNotes.OwnerType, "essay").
		Where(ant.Gt(&JrNotes.Weight, int64(5)))

	b.HasOne(&JrEssays.Top).
		ForeignKey(&JrNotes.OwnerID).
		Morph(&JrNotes.OwnerType, "essay").
		Latest(&JrNotes.Weight)

	b.HasOne(&JrEssays.LastTag).ForeignKey(&JrTags.EssayID).Latest(&JrTags.Name)
}

// JrTag has a composite key, so a picked has-one of it can't name one row.
type JrTag struct {
	EssayID int64
	Name    string
}

func (JrTag) Configure(b *ant.ModelBuilder[JrTag]) {
	b.Table("jr_tags")
	b.CompositeKey(ant.F(&JrTags.EssayID), ant.F(&JrTags.Name))
}

// JrVideo is the other kind of owner.
type JrVideo struct {
	ID    int64
	Title string
}

func (JrVideo) Configure(b *ant.ModelBuilder[JrVideo]) { b.Table("jr_videos") }

// JrNote belongs to an essay or a video, which OwnerType says.
type JrNote struct {
	ID         int64
	OwnerType  string
	OwnerID    int64
	Weight     int64
	ParentType string
	ParentID   *int64
	Essay      *JrEssay
	Video      *JrVideo
	Parent     *JrNote
}

func (JrNote) Configure(b *ant.ModelBuilder[JrNote]) {
	b.Table("jr_notes")
	b.BelongsTo(&JrNotes.Essay).ForeignKey(&JrNotes.OwnerID).Morph(&JrNotes.OwnerType, "essay")
	b.BelongsTo(&JrNotes.Video).ForeignKey(&JrNotes.OwnerID).Morph(&JrNotes.OwnerType, "video")
	b.BelongsTo(&JrNotes.Parent).ForeignKey(&JrNotes.ParentID).Morph(&JrNotes.ParentType, "note")
}

// JrDB holds the models of the joined relation tests.
type JrDB struct {
	ant.Context
	JrEssays ant.Table[JrEssay]
	JrVideos ant.Table[JrVideo]
	JrNotes  ant.Table[JrNote]
	JrTags   ant.Table[JrTag]
}

var (
	JrEssays = ant.Fields[JrEssay]()
	JrVideos = ant.Fields[JrVideo]()
	JrNotes  = ant.Fields[JrNote]()
	JrTags   = ant.Fields[JrTag]()
)

// JrTables creates the tables of the Jr models, and drops them after the test.
func JrTables(t *testing.T, target testdb.Target) {
	t.Helper()

	ctx := t.Context()

	for _, ddl := range []string{
		`CREATE TABLE jr_essays (id BIGINT PRIMARY KEY, title VARCHAR(50) NOT NULL)`,
		`CREATE TABLE jr_videos (id BIGINT PRIMARY KEY, title VARCHAR(50) NOT NULL)`,
		`CREATE TABLE jr_notes (id BIGINT PRIMARY KEY, owner_type VARCHAR(20) NOT NULL, owner_id BIGINT NOT NULL, weight BIGINT NOT NULL, parent_type VARCHAR(20) NOT NULL, parent_id BIGINT NULL)`,
	} {
		_, err := target.DB.ExecContext(ctx, ddl)
		require.NoError(t, err)
	}

	t.Cleanup(func() {
		for _, table := range []string{"jr_notes", "jr_videos", "jr_essays"} {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE "+table)
		}
	})
}
