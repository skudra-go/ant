package model_definition

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/schema"
)

// Keyed is a base struct that carries its key generator, so a model that
// embeds it needs no Configure of its own for its key.
type Keyed struct {
	ID string
}

var Keyeds = ant.Fields[Keyed]()

func (Keyed) Configure(b *ant.ModelBuilder[Keyed]) {
	ant.GenerateKey(b, &Keyeds.ID, func() string { return uuid.NewString() })
	b.Column(&Keyeds.ID).Length(36)
}

// Stamped embeds Keyed, and adds a rule of its own on a field of its own.
type Stamped struct {
	Keyed
	Note string
}

var Stampeds = ant.Fields[Stamped]()

func (Stamped) Configure(b *ant.ModelBuilder[Stamped]) {
	b.Column(&Stampeds.Note).Length(40)
}

// Gadget embeds Keyed and has no Configure: Keyed's runs for it.
type Gadget struct {
	Keyed
	Name string
}

// Widget embeds Keyed and has a Configure of its own, which hides Keyed's from
// Go's method set. Both run, Keyed's first.
type Widget struct {
	Keyed
	Name string
}

var Widgets = ant.Fields[Widget]()

func (Widget) Configure(b *ant.ModelBuilder[Widget]) { b.Index(&Widgets.Name) }

// Gizmo embeds a base that itself embeds Keyed: the innermost runs first.
type Gizmo struct {
	Stamped
	Name string
}

// hidden is an unexported base, whose exported fields are promoted all the same.
type hidden struct {
	Code string
}

var hiddens = ant.Fields[hidden]()

func (hidden) Configure(b *ant.ModelBuilder[hidden]) {
	ant.GenerateKey(b, &hiddens.Code, func() string { return "c-" + uuid.NewString() })
}

// Sprocket embeds the unexported base.
type Sprocket struct {
	hidden
	Name string
}

// BaseConfigureDB holds models whose key comes from an embedded base.
type BaseConfigureDB struct {
	ant.Context
	Gadgets   ant.Table[Gadget]
	Widgets   ant.Table[Widget]
	Gizmos    ant.Table[Gizmo]
	Sprockets ant.Table[Sprocket]
}

// A base struct's Configure runs on every model that embeds it, with its probe
// fields standing for the model's own, before the model's Configure. Before,
// Open failed for a model with no Configure ("field belongs to a model outside
// this query"), and a model with one never ran the base's, so its first insert
// was ErrZeroKey (#341).
func TestConformanceBaseStructConfigure(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[BaseConfigureDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		gadget := &Gadget{Name: "g"}
		require.NoError(t, db.Gadgets.Insert(ctx, gadget))
		require.Len(t, gadget.ID, 36)

		widget := &Widget{Name: "w"}
		require.NoError(t, db.Widgets.Insert(ctx, widget))
		require.Len(t, widget.ID, 36)

		gizmo := &Gizmo{Name: "z"}
		require.NoError(t, db.Gizmos.Insert(ctx, gizmo))
		require.Len(t, gizmo.ID, 36)

		sprocket := &Sprocket{Name: "s"}
		require.NoError(t, db.Sprockets.Insert(ctx, sprocket))
		require.True(t, strings.HasPrefix(sprocket.Code, "c-"), sprocket.Code)

		found, err := db.Gizmos.Find(ctx, gizmo.ID)
		require.NoError(t, err)
		require.Equal(t, "z", found.Name)

		s, err := ant.SchemaOf[BaseConfigureDB](target.Dialect)
		require.NoError(t, err)

		gizmos := s.Table(schema.Ref{Name: "gizmos"})
		require.NotNil(t, gizmos)
		require.Contains(t, gizmos.Column("id").Type, "36", "Keyed's Configure ran on Gizmo")
		require.Contains(t, gizmos.Column("note").Type, "40", "and Stamped's")
		require.Len(t, s.Table(schema.Ref{Name: "widgets"}).Indexes, 1, "and the model's own")
	})
}
