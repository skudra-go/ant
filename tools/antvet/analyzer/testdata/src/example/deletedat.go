package example

import (
	"database/sql"
	"time"

	"github.com/skudra-go/ant"

	"models"

	"gorm.io/gorm"
)

// A DeletedAt that is not ant.DeletedAt is a plain column, so a delete of the
// model removes the row for good. Each of these is a model, named by a Table
// below, so antvet reports the field.
type SubPtr struct {
	ID        int64
	DeletedAt *time.Time // want `SubPtr\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubValue struct {
	ID        int64
	DeletedAt time.Time // want `SubValue\.DeletedAt is time\.Time.*ant\.DeletedAt`
}

type SubNull struct {
	ID        int64
	DeletedAt sql.NullTime // want `SubNull\.DeletedAt is sql\.NullTime.*ant\.DeletedAt`
}

type SubNullGeneric struct {
	ID        int64
	DeletedAt sql.Null[time.Time] // want `SubNullGeneric\.DeletedAt is sql\.Null\[time\.Time\].*ant\.DeletedAt`
}

type SubGorm struct {
	ID        int64
	DeletedAt gorm.DeletedAt // want `SubGorm\.DeletedAt is gorm\.DeletedAt.*ant\.DeletedAt`
}

// The mark may sit in a struct the model embeds.
type stampBase struct {
	DeletedAt *time.Time // want `SubEmbedded\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubEmbedded struct {
	stampBase

	ID int64
}

// Configure alone makes it a model ant reads, even with no Table in sight.
type SubConfigured struct {
	ID        int64
	DeletedAt *time.Time // want `SubConfigured\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

func (SubConfigured) Configure(b *ant.ModelBuilder[SubConfigured]) {}

// ant.DeletedAt is the soft delete field, and a struct no Table or Configure
// names is not known to be a model, so neither is reported.
type SubSoft struct {
	ID        int64
	DeletedAt ant.DeletedAt
}

type PlainRow struct {
	ID        int64
	DeletedAt *time.Time
}

func deletedAtModels(
	a *ant.Table[SubPtr],
	b *ant.Table[SubValue],
	c *ant.Table[SubNull],
	d *ant.Table[SubNullGeneric],
	e *ant.Table[SubGorm],
	f *ant.Table[SubEmbedded],
	g *ant.Table[SubSoft],
) {
}

// A DeletedAt ant does not map is no column at all, so it is not reported,
// on the field itself or on an embedded struct holding it.
type SubIgnored struct {
	ID        int64
	DeletedAt *time.Time `ant:"-"`
}

type ignoredBase struct {
	DeletedAt *time.Time
}

type SubIgnoredEmbed struct {
	ignoredBase `ant:"-"`

	ID int64
}

// A projection is not a model: Fields and Query alone do not make one, so a
// DTO carrying a DeletedAt is left alone.
type SubDTO struct {
	ID        int64
	DeletedAt *time.Time
}

func deletedAtDTO(q *ant.Query[SubDTO]) {
	_ = ant.Fields[SubDTO]()
}

// A model in another package is reported where this package names it, at
// the Table's type argument, since the models run does not know it is one.
func deletedAtCrossPackage(a *ant.Table[models.Sub]) { // want `models\.Sub\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

// An embedded base from another package, gorm.Model above all, is reported
// at the embedding field.
type SubGormModel struct {
	gorm.Model // want `SubGormModel\.DeletedAt is gorm\.DeletedAt.*ant\.DeletedAt`

	ID int64
}

type SubCrossEmbed struct {
	models.Base // want `SubCrossEmbed\.DeletedAt is \*time\.Time.*ant\.DeletedAt`

	ID int64
}

// The mark may sit in a struct an ant:"embedded" field holds.
type namedBase struct {
	DeletedAt *time.Time // want `SubNamedEmbedded\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubNamedEmbedded struct {
	ID    int64
	Stamp namedBase `ant:"embedded"`
}

// A model reached only through a relation is a model all the same.
type SubRelationChild struct {
	ID        int64
	DeletedAt *time.Time // want `SubRelationChild\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubRelationOne struct {
	ID        int64
	DeletedAt *time.Time // want `SubRelationOne\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubRelationParent struct {
	ID       int64
	Children []SubRelationChild
	Main     *SubRelationOne
}

func deletedAtMoreModels(
	a *ant.Table[SubIgnored],
	b *ant.Table[SubIgnoredEmbed],
	c *ant.Table[models.SubIgnored],
	d *ant.Table[SubGormModel],
	e *ant.Table[SubCrossEmbed],
	f *ant.Table[SubNamedEmbedded],
	g *ant.Table[SubRelationParent],
) {
}

// A DeletedAt behind a pointer to ant.DeletedAt is not the soft delete
// field either: ant reads the field itself, not what it points to.
type SubPtrAnt struct {
	ID        int64
	DeletedAt *ant.DeletedAt // want `SubPtrAnt\.DeletedAt is \*ant\.DeletedAt.*ant\.DeletedAt`
}

// A field that is not exported and not embedded is not mapped, so a model
// cached in one is not followed to its DeletedAt.
type SubCached struct {
	ID        int64
	DeletedAt *time.Time
}

type SubCacheHolder struct {
	ID    int64
	cache *SubCached
}

// A relation written as a named slice of models is a relation all the same.
type SubNamedSliceChild struct {
	ID        int64
	DeletedAt *time.Time // want `SubNamedSliceChild\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubKids []SubNamedSliceChild

type SubNamedSliceParent struct {
	ID   int64
	Kids SubKids
}

func deletedAtReviewModels(
	a *ant.Table[SubPtrAnt],
	b *ant.Table[SubCacheHolder],
	c *ant.Table[SubNamedSliceParent],
) {
}

// Models in another package, each with its own Table here and each reaching
// the next: the plain DeletedAt at the end of the chain is reported once,
// at its own Table, naming whose field it is, not once per Table above it.
func deletedAtChain(
	a *ant.Table[models.ChainAuthor],
	b *ant.Table[models.ChainPost],
	c *ant.Table[models.ChainDraft], // want `models\.ChainDraft\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
) {
}

// Several Tables reach a model with no Table of its own: the first as written is
// always the one reported, so an ignore comment there holds.
func deletedAtShared(
	d *ant.Table[models.SharedD], // want `models\.SharedNote\.DeletedAt is \*time\.Time.*ant\.DeletedAt`
	c *ant.Table[models.SharedC],
	b *ant.Table[models.SharedB],
	a *ant.Table[models.SharedA],
) {
}
