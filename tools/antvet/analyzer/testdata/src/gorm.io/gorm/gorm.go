// Package gorm is a stub with the soft delete type GORM models carry.
package gorm

import "time"

// DeletedAt is GORM's soft delete field type.
type DeletedAt struct {
	Time  time.Time
	Valid bool
}
