package track

import "github.com/skudra-go/ant/internal/meta"

// Parents holds the key of each loaded many-to-one relation of an entity. A page of
// rows with their parents sets one for each row, and few models have more than a
// handful, so it is a slice: a map took a tenth of what such a page allocates. It is
// replaced, never changed, so an undo keeps the one it saw.
type Parents []parent

type parent struct {
	relation *meta.Relation
	key      any
}

// Of returns the key r holds, and whether r was loaded.
func (p Parents) Of(r *meta.Relation) (any, bool) {
	for i := range p {
		if p[i].relation == r {
			return p[i].key, true
		}
	}

	return nil, false
}

// With returns p with key for r.
func (p Parents) With(r *meta.Relation, key any) Parents {
	out := make(Parents, 0, len(p)+1)

	for _, held := range p {
		if held.relation != r {
			out = append(out, held)
		}
	}

	return append(out, parent{r, key})
}

// reverted returns p with the change from before to saved taken back, as revert does.
func (p Parents) reverted(saved, before Parents) Parents {
	keys := func(p Parents) map[*meta.Relation]any {
		out := make(map[*meta.Relation]any, len(p))

		for _, held := range p {
			out[held.relation] = held.key
		}

		return out
	}

	var out Parents

	for r, key := range revert(keys(p), keys(saved), keys(before)) {
		out = append(out, parent{r, key})
	}

	return out
}
