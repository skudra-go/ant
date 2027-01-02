package valuer

import "time"

// TimeType is what a column is declared as, where that says how a time for it is
// bound.
type TimeType uint8

const (
	// AnyTime is a column that says nothing of how its times are bound.
	AnyTime TimeType = iota
	// Date is a column declared date. A dialect that binds times in UTC binds the
	// day a time for it shows in its own zone, not the one it is in UTC.
	Date
	// DateTime is a column declared datetime, which SQL Server keeps in steps of a
	// 300th of a second.
	DateTime
)

// Typed marks V, a time, as the value of a column declared as Type. Binding takes
// the mark off again, so no driver sees one.
type Typed struct {
	Type TimeType
	V    any
}

// DayOf returns the day t shows, as midnight in UTC, which is how a date is read.
// The zero time stays the zero time in every zone.
func DayOf(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}

	year, month, day := t.Date()

	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
