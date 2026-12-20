package model_definition

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/internal/testdb"
)

// owned is unexported, as a helper type private to a package often is. Its
// exported fields are promoted to the model that embeds it, and so are those of
// stamped, which it embeds in turn (#388).
type owned struct {
	CreatedBy string
	note      string
	stamped
}

type stamped struct {
	UpdatedBy string
}

// Document embeds owned.
type Document struct {
	ID    int64
	Title string
	owned
}

func (Document) Configure(b *ant.ModelBuilder[Document]) { b.Key(&Documents.ID).NotGenerated() }

type DocumentDB struct {
	ant.Context
	Documents ant.Table[Document]
}

var Documents = ant.Fields[Document]()

func TestConformanceUnexportedEmbeddedStructIsMapped(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(
			ctx,
			`CREATE TABLE documents (id BIGINT PRIMARY KEY, title VARCHAR(40) NOT NULL, `+
				`created_by VARCHAR(40) NOT NULL, updated_by VARCHAR(40) NOT NULL)`,
		)
		require.NoError(t, err)

		t.Cleanup(func() {
			_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE documents")
		})

		db, err := ant.Open[DocumentDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		doc := &Document{ID: 1, Title: "Q3 plan"}
		doc.CreatedBy = "ann"
		doc.UpdatedBy = "bob"
		doc.note = "not a column"
		require.NoError(t, db.Documents.Insert(ctx, doc))

		got, err := db.Documents.Find(ctx, int64(1))
		require.NoError(t, err)
		require.Equal(t, "ann", got.CreatedBy)
		require.Equal(t, "bob", got.UpdatedBy)
		require.Empty(t, got.note)

		byAnn, err := db.Documents.Where(ant.Eq(&Documents.CreatedBy, "ann")).All(ctx)
		require.NoError(t, err)
		require.Len(t, byAnn, 1)

		s := ant.Session(db)
		tracked, err := s.Documents.Find(ctx, int64(1))
		require.NoError(t, err)

		tracked.CreatedBy = "cat"
		tracked.UpdatedBy = "dan"

		require.NoError(t, s.SaveChanges(ctx))

		got, err = db.Documents.Find(ctx, int64(1))
		require.NoError(t, err)
		require.Equal(t, "cat", got.CreatedBy)
		require.Equal(t, "dan", got.UpdatedBy)
	})
}

// An embedded pointer to an unexported struct is refused, as an embedded
// pointer to an exported one is, rather than left out of the model.
type Draft struct {
	ID int64
	*owned
}

type DraftDB struct {
	ant.Context
	Drafts ant.Table[Draft]
}

func TestUnexportedEmbeddedPointerIsRefused(t *testing.T) {
	_, err := ant.Wrap[DraftDB](postgres.Dialect, nil)
	require.ErrorIs(t, err, ant.ErrBadSchema)
	require.ErrorContains(t, err, "Draft.owned")
}
