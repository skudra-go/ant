package postgres

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/skudra-go/ant/schema"
)

// LockWarning says which changes keep others from a table for as long as they
// read or write all of it, and what to do on a large one (#184). A change that
// takes a lock for a moment has none.
func (parts) LockWarning(d *schema.Dialect, change schema.Change) string {
	switch c := change.(type) {
	case schema.CreateIndex:
		// One that asks to be concurrent has a warning of its own when it is not.
		if c.New || c.Index.Concurrent {
			return ""
		}

		return fmt.Sprintf(
			"writes to %s wait while %s is built. On a large table, give the index Concurrently() in the model.",
			c.Table,
			c.Index.Name,
		)
	case schema.AddUnique:
		return fmt.Sprintf(
			"reads and writes of %s wait while the index of %s is built. On a large table, use a unique index with Concurrently() in place of the constraint.",
			c.Table,
			c.Key.Name,
		)
	case schema.AddCheck:
		return fmt.Sprintf(
			"reads and writes of %s wait while every row is checked. %s",
			c.Table,
			notValid(c.Check.Name),
		)
	case schema.AddForeignKey:
		if c.New {
			return ""
		}

		return fmt.Sprintf(
			"writes to %s and %s wait while every row is checked. %s",
			c.Table,
			schema.Ref{Schema: c.Key.RefSchema, Name: c.Key.RefTable},
			notValid(c.Key.Name),
		)
	case schema.RebuildEnum:
		if len(c.Columns) == 0 {
			return ""
		}

		return "it rewrites each table with such a column, and reads and writes of it wait until that is done."
	case schema.AlterColumn:
		// Replacing a column has a warning of its own, which says as much.
		if c.Replaces() || c.From.Type == c.To.Type || !rewrites(c.From.Type, c.To.Type) {
			return ""
		}

		return fmt.Sprintf(
			"changing the type of %s.%s rewrites the table, and reads and writes of it wait until that is done.",
			c.Table,
			c.To.Name,
		)
	}

	return ""
}

// notValid says how to add a constraint to a large table.
func notValid(name string) string {
	return fmt.Sprintf(
		"On a large table, end the statement with NOT VALID, and run VALIDATE CONSTRAINT %s in a migration after this one.",
		name,
	)
}

// rewrites reports whether changing a column's type makes PostgreSQL write every
// row again. It does not when each stored value is the new type's already: a
// string into a longer or unlimited one, and a number or a time with more
// precision.
func rewrites(from, to string) bool {
	a, b := baseType(from), baseType(to)
	was, now := typeArguments(from), typeArguments(to)

	text := func(name string) bool {
		switch name {
		case "text", "varchar", "character varying", "citext":
			return true
		}

		return false
	}

	wider := len(now) == 0 || len(was) > 0 && now[0] >= was[0]

	switch {
	case text(a) && text(b):
		return !wider
	case a != b:
		return true
	}

	switch a {
	case "numeric", "decimal":
		// The scale is how each value is stored, so it has to stay.
		return !wider || len(now) > 0 && scale(was) != scale(now)
	case "varbit", "bit varying", "time", "timetz", "timestamp", "timestamptz", "interval",
		"time without time zone", "time with time zone",
		"timestamp without time zone", "timestamp with time zone":
		return !wider
	}

	return true
}

// scale returns the scale of a numeric's arguments, which is 0 if none is given.
func scale(arguments []int) int {
	if len(arguments) < 2 {
		return 0
	}

	return arguments[1]
}

// typeArguments returns the numbers in a type's parentheses, as 10 and 2 for
// numeric(10,2).
func typeArguments(name string) []int {
	_, inside, found := strings.Cut(name, "(")
	if !found {
		return nil
	}

	inside, _, _ = strings.Cut(inside, ")")

	var out []int

	for part := range strings.SplitSeq(inside, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil
		}

		out = append(out, n)
	}

	return out
}

// LockTimeout sets lock_timeout. In a transaction it lasts as long as that does,
// so it reaches nothing else on a connection that a pooler shares.
func (parts) LockTimeout(
	d *schema.Dialect,
	timeout time.Duration,
	inTx bool,
) (set, restore string) {
	value := strconv.FormatInt(max(timeout.Milliseconds(), 1), 10)

	if inTx {
		return "SET LOCAL lock_timeout = " + value, ""
	}

	return "SET lock_timeout = " + value, "RESET lock_timeout"
}
