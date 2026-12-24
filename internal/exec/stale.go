package exec

import "slices"

var stales []func(error) bool

// RegisterStale adds a function that recognizes a driver's error for a stale
// statement: see Stale. Call it from an init function.
func RegisterStale(is func(error) bool) { stales = append(stales, is) }

// Stale reports whether err is the database refusing a statement that the driver
// prepared before a migration changed its tables. The statement did nothing, and
// the driver has forgotten it, so the same connection takes it when it is run again.
func Stale(err error) bool {
	return err != nil && slices.ContainsFunc(stales, func(is func(error) bool) bool {
		return is(err)
	})
}

// reruns returns how often to run a statement again after err: not at all unless it
// was stale, and otherwise once for each open connection, since each can refuse it
// once and one opened after the migration does not.
func (e dbExecutor) reruns(err error) int {
	if !Stale(err) {
		return 0
	}

	return max(e.db.Stats().OpenConnections, 1)
}
