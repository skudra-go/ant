package valuer

import "time"

// Day marks V, a time, as the value of a column declared date. A dialect that binds
// times in UTC binds the day such a time shows in its own zone, not the one it is
// in UTC. Binding takes the mark off again, so no driver sees one.
type Day struct{ V any }

// DayOf returns the day t shows, as midnight in UTC, which is how a date is read.
// The zero time stays the zero time in every zone.
func DayOf(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}

	year, month, day := t.Date()

	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
