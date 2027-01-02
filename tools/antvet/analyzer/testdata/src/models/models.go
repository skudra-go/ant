// Package models defines models in another package, whose keys reach the
// analyzer as facts.
package models

import (
	"time"

	"github.com/skudra-go/ant"
)

// Country's key is its code, not its ID.
type Country struct { // want Country:"key Code"
	ID   int64
	Code string
}

func (Country) Configure(b *ant.ModelBuilder[Country]) {
	b.Key(&Co.Code)
}

var Co = ant.Fields[Country]() // want Co:"probe of models.Country"

// Code is a type of this package that another package's model takes as a type
// argument.
type Code string

// Sub is a model another package names with its Table. Its DeletedAt is a
// plain column, reported where that Table is written, not here.
type Sub struct {
	ID        int64
	DeletedAt *time.Time
}

// Base is embedded by a model in another package, which is where its plain
// DeletedAt is reported.
type Base struct {
	DeletedAt *time.Time
}

// SubIgnored is named by another package's Table too, but its DeletedAt is
// not mapped, so nothing is reported.
type SubIgnored struct {
	ID        int64
	DeletedAt *time.Time `ant:"-"`
}

// ChainAuthor, ChainPost and ChainDraft are models in this package whose
// Tables another package writes, each reaching the next through a relation.
// Only ChainDraft's DeletedAt is plain, and it is reported once, at its own
// Table, not at each Table that can reach it.
type ChainAuthor struct {
	ID    int64
	Posts []ChainPost
}

type ChainPost struct {
	ID     int64
	Drafts []ChainDraft
}

type ChainDraft struct {
	ID        int64
	DeletedAt *time.Time
}

// SharedNote has no Table of its own here or in the package that reaches it
// from several models.
type SharedNote struct {
	ID        int64
	DeletedAt *time.Time
}

type SharedA struct {
	ID    int64
	Notes []SharedNote
}

type SharedB struct {
	ID    int64
	Notes []SharedNote
}

type SharedC struct {
	ID    int64
	Notes []SharedNote
}

type SharedD struct {
	ID    int64
	Notes []SharedNote
}
