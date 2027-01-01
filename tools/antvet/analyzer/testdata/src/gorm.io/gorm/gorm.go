// Package gorm is a stub with the soft delete type GORM models carry.
package gorm

import "time"

// DeletedAt is GORM's soft delete field type.
type DeletedAt struct {
	Time  time.Time
	Valid bool
}

// Model is the base struct GORM models embed, DeletedAt and all.
type Model struct {
	ID        uint
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt DeletedAt
}
