package schema

import "slices"

// Reconcile makes live use expected's text wherever the two mean the same, so
// that Diff, which compares text, sees no change. It is how drift compares a
// live schema, from Inspect, with the one the models or the snapshot expect,
// from Canonical. A dialect with no Inspector compares text alone.
func Reconcile(d *Dialect, live, expected *Schema) {
	// A type or sequence no model declares may be in use through a raw column
	// type, so only those the models know about are compared.
	live.Enums = slices.DeleteFunc(
		live.Enums,
		func(e *Enum) bool { return expected.Enum(e.Name) == nil },
	)

	live.Sequences = slices.DeleteFunc(
		live.Sequences,
		func(q *Sequence) bool { return expected.Sequence(q.Name) == nil },
	)

	same := func(have *string, want string) {
		if *have != want && d.Inspector != nil && d.Inspector.SameExpression(d, *have, want) {
			*have = want
		}
	}

	for _, t := range expected.Tables {
		other := live.Table(t.Ref())
		if other == nil {
			continue
		}

		for _, c := range t.Columns {
			if column := other.Column(c.Name); column != nil {
				same(&column.Default, c.Default)
				same(&column.Generated, c.Generated)
			}
		}

		for _, check := range t.Checks {
			for _, have := range other.Checks {
				if have.Name == check.Name {
					same(&have.Expr, check.Expr)
				}
			}
		}

		for _, index := range t.Indexes {
			for _, have := range other.Indexes {
				if have.Name != index.Name || len(have.Parts) != len(index.Parts) {
					continue
				}

				same(&have.Where, index.Where)

				for i := range index.Parts {
					same(&have.Parts[i].Expr, index.Parts[i].Expr)
				}
			}
		}
	}
}

