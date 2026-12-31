package example

import (
	"database/sql"
	"time"

	"github.com/skudra-go/ant"

	"gorm.io/gorm"
)

// A DeletedAt that is not ant.DeletedAt is a plain column, so a delete of the
// model removes the row for good. Each of these is a model, named by a Table
// below, so antvet reports the field.
type SubPtr struct {
	ID        int64
	DeletedAt *time.Time // want `DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubValue struct {
	ID        int64
	DeletedAt time.Time // want `DeletedAt is time\.Time.*ant\.DeletedAt`
}

type SubNull struct {
	ID        int64
	DeletedAt sql.NullTime // want `DeletedAt is sql\.NullTime.*ant\.DeletedAt`
}

type SubNullGeneric struct {
	ID        int64
	DeletedAt sql.Null[time.Time] // want `DeletedAt is sql\.Null\[time\.Time\].*ant\.DeletedAt`
}

type SubGorm struct {
	ID        int64
	DeletedAt gorm.DeletedAt // want `DeletedAt is gorm\.DeletedAt.*ant\.DeletedAt`
}

// The mark may sit in a struct the model embeds.
type stampBase struct {
	DeletedAt *time.Time // want `DeletedAt is \*time\.Time.*ant\.DeletedAt`
}

type SubEmbedded struct {
	stampBase

	ID int64
}

// Configure alone makes it a model ant reads, even with no Table in sight.
type SubConfigured struct {
	ID        int64
	DeletedAt *time.Time // want `DeletedAt is \*time\.Time.*ant\.DeletedAt`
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
