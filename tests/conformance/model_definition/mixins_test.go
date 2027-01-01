package model_definition

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Branched and Archived are mixins, each with a filter on its own column.
type Branched struct{ Branch int64 }

func (*Branched) ConfigureMixin(m *ant.Mixin) {
	m.Filter("branch", func(context.Context) ant.Cond { return m.Eq("branch", int64(1)) })
}

type Archived struct{ Archive bool }

func (*Archived) ConfigureMixin(m *ant.Mixin) {
	m.Filter("archive", func(context.Context) ant.Cond { return m.Eq("archive", false) })
}

// Filed embeds both, so Go promotes the ConfigureMixin of neither to it.
type Filed struct {
	Branched
	Archived
}

// Folder gets both from Filed.
type Folder struct {
	ID int64
	Filed
	Name string
}

// MixinsDB holds the folders.
type MixinsDB struct {
	ant.Context
	Folders ant.Table[Folder]
}

// A base struct that embeds two mixins configured neither, so a model with that base had
// no filter, and its queries read every tenant's rows (#843).
func TestConformanceTwoMixinsInABaseStruct(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[MixinsDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		folder := func(name string, branch int64, archive bool) *Folder {
			return &Folder{Name: name, Filed: Filed{Branched{branch}, Archived{archive}}}
		}

		require.NoError(t, db.Folders.Insert(
			ctx,
			folder("seen", 1, false),
			folder("other branch", 2, false),
			folder("archived", 1, true),
		))

		folders, err := db.Folders.All(ctx)
		require.NoError(t, err)
		require.Len(t, folders, 1)
		require.Equal(t, "seen", folders[0].Name)
	})
}
