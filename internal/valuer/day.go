package valuer

// Day marks V, a time, as the value of a column declared date, for a dialect
// that binds times in UTC and keeps the day such a time shows in its own zone.
// Binding takes the mark off again, so no driver sees one.
type Day struct{ V any }
