package ant

import (
	"context"
	"fmt"
	"slices"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
)

// A save takes the rows that relations hold when it plans, and its hooks run after
// that. What a hook puts into a relation is in no plan, and a slice it appends to or
// copies leaves the rows that are written behind, in memory the entity holds no longer:
// their keys would be lost, and the next save would insert them again. So a hook that
// changes what the save took is refused (#835).

// taken is what the relations of an entity held when the save was planned, other than
// those that were empty.
type taken []takenRelation

type takenRelation struct {
	relation *meta.Relation
	rows     []takenRow
}

// takenRow is an entity a relation held, where it was, with its key if it had one.
type takenRow struct {
	node   *node
	entity unsafe.Pointer
	key    any
}

// watch notes what the relations the unit follows hold, if anything of the
// application's will run before the unit is done.
func (u *unit) watch(ctx context.Context) {
	if !u.hooks(ctx) && !u.reports() {
		return
	}

	u.taken = map[*node]taken{}

	for _, n := range u.order {
		if !n.walked || n.remove || len(n.model.Relations) == 0 {
			continue
		}

		var held taken

		for _, r := range n.model.Relations {
			if !owned(r) || r.Empty(n.entity) {
				continue
			}

			target, related := meta.OfType(r.Target), r.Related(n.entity)
			rows := make([]takenRow, len(related))

			for i, entity := range related {
				rows[i] = takenRow{node: u.nodes[entity], entity: entity}

				if key, ok := target.KeyOf(entity); ok && !awaitsKey(target, entity) {
					rows[i].key = key
				}
			}

			held = append(held, takenRelation{r, rows})
		}

		u.taken[n] = held
	}
}

// reports reports whether the unit's changes are shown to the application before they
// are written.
func (u *unit) reports() bool {
	return u.s.settings.events.Saving != nil ||
		slices.ContainsFunc(u.s.settings.interceptors, func(in Interceptor) bool {
			_, ok := in.(SaveInterceptor)

			return ok
		})
}

// owned reports whether a save writes what r holds: one that picks a row of many is a
// view of them, and one through another table is read.
func owned(r *meta.Relation) bool {
	return r.Pick == nil && r.ThroughKey == nil && (r.Pivot == nil || !r.Pivot.ReadOnly)
}

// unchanged refuses what the Before hooks of n, which ran just now, changed in its
// relations, and in the slices of the parents it points to.
func (u *unit) unchanged(n *node) error {
	// A write that leaves relations alone, as InsertOnly does, took nothing.
	held, watched := u.taken[n]
	if !watched {
		return nil
	}

	// The one statement of a save with no transaction can't be taken back.
	if u.single {
		return u.allUnchanged(true)
	}

	if err := u.keeps(n, true); err != nil {
		return err
	}

	for _, r := range n.model.Relations {
		if r.Kind != meta.One || !owned(r) {
			continue
		}

		for _, row := range held.of(r) {
			if row.node == nil || u.taken[row.node].sameSlices(row.node) {
				continue
			}

			if err := u.keeps(row.node, true); err != nil {
				return err
			}
		}
	}

	return nil
}

// of returns the rows r held.
func (t taken) of(r *meta.Relation) []takenRow {
	for _, held := range t {
		if held.relation == r {
			return held.rows
		}
	}

	return nil
}

// sameSlices reports whether the relations of n still hold the slices they did. It
// doesn't look at the rows, so it is cheap enough for each child of a large slice: what
// changed in place is found once all is written.
func (t taken) sameSlices(n *node) bool {
	return !slices.ContainsFunc(n.model.Relations, func(r *meta.Relation) bool {
		if r.Kind != meta.Many || !owned(r) {
			return false
		}

		var first unsafe.Pointer

		rows := t.of(r)
		if len(rows) > 0 {
			first = rows[0].entity
		}

		return !r.HoldsAt(n.entity, first, len(rows))
	})
}

// allUnchanged refuses what hooks changed in any relation the save follows. With
// before set, no row was written yet.
func (u *unit) allUnchanged(before bool) error {
	for _, n := range u.order {
		if _, watched := u.taken[n]; !watched {
			continue
		}

		if err := u.keeps(n, before); err != nil {
			return err
		}
	}

	return nil
}

// keeps returns an error if a relation of n holds something else than the save took, in
// a way that would lose a row or its key. With before set, rows that wait for a key are
// refused as well. Put there by an After hook, they are left for the next save, as the
// fields it sets are (decision 123).
func (u *unit) keeps(n *node, before bool) error {
	held := u.taken[n]

	for _, r := range n.model.Relations {
		if !owned(r) {
			continue
		}

		rows := held.of(r)
		if len(rows) == 0 && r.Empty(n.entity) {
			continue
		}

		link, err := linkFor(r)
		if err != nil {
			return err
		}

		now := r.Related(n.entity)

		if !holdsTaken(link, rows, now) || !u.addsNone(n, r, link, rows, now, before) {
			return fmt.Errorf(
				"ant: a hook or interceptor changed %s.%s during the save, which had taken the rows it held: "+
					"change a relation before the save, or write the other row in the hook, with its ctx",
				n.model.Type.Name(),
				r.Name,
			)
		}
	}

	return nil
}

// holdsTaken reports whether now still holds the rows the save took. One that is not
// written may be held by another copy, as after a hook loaded the relation.
func holdsTaken(link meta.Link, rows []takenRow, now []unsafe.Pointer) bool {
	// The foreign key says which parent a row has, whatever its pointer holds.
	if link.BelongsTo {
		return true
	}

	var (
		at   map[unsafe.Pointer]bool
		keys map[any]bool
	)

	for i, row := range rows {
		inserted := row.node != nil && row.node.insert
		written := inserted || row.node != nil && row.node.wrote

		// A row that moved within the slice is not where the save reads it.
		if row.key != nil && !inserted {
			if key, ok := link.Target.KeyOf(row.entity); !ok || key != row.key {
				return false
			}
		}

		if i < len(now) && now[i] == row.entity {
			continue
		}

		if at == nil {
			at, keys = map[unsafe.Pointer]bool{}, map[any]bool{}

			for _, entity := range now {
				at[entity] = true

				if key, ok := link.Target.KeyOf(entity); ok {
					keys[key] = true
				}
			}
		}

		if !at[row.entity] && (written || row.key == nil || !keys[row.key]) {
			return false
		}
	}

	return true
}

// addsNone reports whether r of n holds no row the save didn't take, other than one
// that is stored as the relation has it, as one the hook loaded or wrote.
func (u *unit) addsNone(
	n *node,
	r *meta.Relation,
	link meta.Link,
	rows []takenRow,
	now []unsafe.Pointer,
	before bool,
) bool {
	var (
		at   map[unsafe.Pointer]bool
		keys map[any]bool
	)

	for i, entity := range now {
		if i < len(rows) && rows[i].entity == entity {
			continue
		}

		if at == nil {
			at, keys = map[unsafe.Pointer]bool{}, map[any]bool{}

			for _, row := range rows {
				at[row.entity] = true

				if row.key != nil {
					keys[row.key] = true
				}
			}

			if n.entry != nil {
				for key := range n.entry.Members[r] {
					keys[key] = true
				}
			}
		}

		if at[entity] {
			continue
		}

		key, keyed := link.Target.KeyOf(entity)

		if !keyed || awaitsKey(link.Target, entity) {
			if before {
				return false
			}

			continue
		}

		if !keys[key] && !u.stores(n, r, link, entity, before) {
			return false
		}
	}

	return true
}

// stores reports whether the row that a hook put into r of n can be taken for one that
// is stored there.
func (u *unit) stores(
	n *node,
	r *meta.Relation,
	link meta.Link,
	entity unsafe.Pointer,
	before bool,
) bool {
	// What a relation that was not loaded holds is left to the next save, which the
	// tracker tells nothing of it.
	known := u.tracksRelation(n, r) || n.entry != nil && n.entry.Complete

	switch {
	case r.Pivot != nil:
		// Nothing but the join table says whether it is linked.
		return !n.insert && !known
	case link.BelongsTo:
	case n.insert && before:
		return false
	case known && (link.Foreign.Primary || isNew(link.Target, entity)):
		// Its key is the application's to give, and says nothing of a row.
		return false
	}

	local, had := link.Local.Key(n.entity)
	foreign, has := link.Foreign.Key(entity)

	return had && has && local == foreign
}
