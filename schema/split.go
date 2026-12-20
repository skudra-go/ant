package schema

import "slices"

// Split returns p as the plans that go in files of their own, in the order they
// must run, so that a change that refuses a transaction does not take the
// transaction away from the rest (#382). A plan with no such change, or with
// nothing else in it, comes back alone.
//
// New enum values that the rest uses come first, as they must be committed
// before it runs, with what the plan does before them. Indexes that are built or
// dropped online come last, with a foreign key that needs one of them. The rest
// stays together between the two.
func (p *Plan) Split(d *Dialect) ([]*Plan, error) {
	if err := d.Need("writing SQL", PartNames, PartTypes, PartDDL); err != nil {
		return nil, err
	}

	prepared, err := d.DDL.Prepare(d, p)
	if err != nil {
		return nil, err
	}

	// A database that runs these changes in a transaction, as each does but
	// PostgreSQL, takes the mark off them in Prepare.
	if !slices.ContainsFunc(prepared, runsOnline) {
		return []*Plan{p}, nil
	}

	// Every value is added before anything uses it, and only enums, schemas and
	// sequences change before that, so this much of the plan stands alone.
	values := 0

	for i, c := range p.Changes {
		if add, ok := c.(AddEnumValue); ok && add.Used {
			values = i + 1
		}
	}

	first := slices.Clone(p.Changes[:values])

	// With the rest in another file, no file uses a value it adds.
	for i, c := range first {
		if add, ok := c.(AddEnumValue); ok {
			add.Used = false
			first[i] = add
		}
	}

	rest, last := splitOnline(p.Changes[values:])

	var out []*Plan

	for _, changes := range [][]Change{first, rest, last} {
		if len(changes) == 0 {
			continue
		}

		part := *p
		part.Changes, part.Hints = changes, nil
		out = append(out, &part)
	}

	// A hint says what to write in place of changes, so it goes with them.
	for _, h := range p.Hints {
		at := slices.IndexFunc(out, func(part *Plan) bool { return part.adds(h) })
		at = max(at, 0)
		out[at].Hints = append(out[at].Hints, h)
	}

	return out, nil
}

func runsOnline(c Change) bool {
	o, ok := c.(Online)

	return ok && o.RunsOnline()
}

// adds reports whether the plan adds what a hint says may be a rename.
func (p *Plan) adds(h Hint) bool {
	return slices.ContainsFunc(p.Changes, func(c Change) bool {
		switch c := c.(type) {
		case AddEnumValue:
			return h.Enum == c.Enum && h.To == c.Value
		case RebuildEnum:
			return h.Enum == c.Enum.Name
		case AddColumn:
			return h.Enum == "" && h.Column != "" && h.Table == c.Table && h.To == c.Column.Name
		case CreateTable:
			return h.Enum == "" && h.Column == "" && h.To == c.Table.Name
		}

		return false
	})
}

// splitOnline takes the changes of indexes that run online, and what needs
// them, out of changes.
//
// An index is dropped before the table changes, for a reason: the change may be
// one it stands in the way of. So the drop of an index on a table the rest
// changes stays with the rest, in its transaction. The change locks the table in
// any case, and dropping an index takes a moment. So does the drop of one whose
// name the rest gives to another.
func splitOnline(changes []Change) (rest, last []Change) {
	keys := map[Ref][]columns{}

	for _, c := range changes {
		if create, ok := c.(CreateIndex); ok && create.RunsOnline() && create.Index.Unique {
			var on columns

			for _, part := range create.Index.Parts {
				on = append(on, part.Column)
			}

			keys[create.Table] = append(keys[create.Table], on)
		}
	}

	stays := func(c Change) bool {
		if key, ok := c.(AddForeignKey); ok {
			target := Ref{Schema: key.Key.RefSchema, Name: key.Key.RefTable}

			return !slices.ContainsFunc(keys[target], func(on columns) bool {
				return sameNames(on, key.Key.RefColumns)
			})
		}

		return !runsOnline(c)
	}

	tables, names := map[Ref]bool{}, map[string]bool{}

	for _, c := range changes {
		if !stays(c) {
			continue
		}

		if table, ok := TableOf(c); ok {
			tables[table] = true
		}

		if enum, ok := c.(RebuildEnum); ok {
			for _, use := range enum.Columns {
				tables[use.Table] = true
			}
		}

		for _, name := range indexNames(c) {
			names[name] = true
		}
	}

	for _, c := range changes {
		if drop, ok := c.(DropIndex); ok && drop.RunsOnline() &&
			(tables[drop.Table] || names[drop.Index.Name]) {
			drop.Atomic = true
			c = drop
		}

		if stays(c) {
			rest = append(rest, c)
		} else {
			last = append(last, c)
		}
	}

	return rest, last
}

// sameNames reports whether a and b hold the same columns, in any order, as a
// foreign key may list those of the key it points at.
func sameNames(a, b []string) bool {
	return len(a) == len(b) &&
		!slices.ContainsFunc(a, func(c string) bool { return !slices.Contains(b, c) })
}

// indexNames returns the names that a change gives to indexes, which the
// constraints with an index of their own share.
func indexNames(c Change) []string {
	switch c := c.(type) {
	case CreateIndex:
		return []string{c.Index.Name}
	case RenameIndex:
		return []string{c.To}
	case RenameConstraint:
		return []string{c.To}
	case AddUnique:
		return []string{c.Key.Name}
	case AddPrimaryKey:
		return []string{c.Key.Name}
	case CreateTable:
		var out []string

		if c.Table.PrimaryKey != nil {
			out = append(out, c.Table.PrimaryKey.Name)
		}

		for _, k := range c.Table.Uniques {
			out = append(out, k.Name)
		}

		return out
	}

	return nil
}
