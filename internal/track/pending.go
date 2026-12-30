package track

import (
	"math"
	"reflect"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
)

// Most rows a context reads are never written, and an entry, its snapshot and
// its places in the tracker's maps take more memory than the row. So a load that
// can only add entries is first kept as a batch: a packed copy of the rows as
// they were read, and where they are. wake makes the entries, in the order and
// with the values they would have had, as soon as anything asks for one, so that
// nothing but the time they are made at depends on it. Only a save with nothing
// to write can do without, which Clean tells.
//
// A batch never reads the entities after the load: the application may have
// changed them since, or moved the slices they are in.

// batch is the rows of one load that have no entries yet.
type batch struct {
	model *meta.Model
	// seq is the tracker's count before the first row, so the row at i is seq+i+1.
	seq uint64
	n   int
	// entities are the rows of a query, each held by a pointer of its own: two
	// that lie next to each other in memory may still be two allocations, and an
	// address worked out from the first keeps only the first alive. lists are the
	// rows of a relation: the slice of each parent, as it was loaded.
	entities []unsafe.Pointer
	lists    []run
	rows     unsafe.Pointer   // the packed copies
	zones    []*time.Location // of each of the layout's Times
	// relation is what the rows of lists were loaded into, and parents whose.
	relation *meta.Relation
	parents  *batch
	// included are the relations loaded into the rows of entities.
	included []*batch
}

// run is n values one after another in memory. It is laid out as a slice is, so
// that slices can be read as runs.
type run struct {
	base unsafe.Pointer
	n    int
	room int // a slice's capacity
}

// PostponeMin is the fewest rows worth a batch. Only tests change it, before they
// load anything, so that small loads are put off as well.
var PostponeMin = 8

// each calls f with the place and the address of each row until it returns false,
// and reports whether it got to the end.
func (b *batch) each(f func(i int, entity unsafe.Pointer) bool) bool {
	for i, entity := range b.entities {
		if !f(i, entity) {
			return false
		}
	}

	size, i := b.model.Type.Size(), 0

	for _, r := range b.lists {
		for j := range r.n {
			if !f(i, unsafe.Add(r.base, uintptr(j)*size)) {
				return false
			}

			i++
		}
	}

	return true
}

// postpone keeps the rows of a query as a batch, and reports whether it did. It
// does if no row can be tracked already, or be there twice, which would put
// another instance in its place.
func (t *Tracker) postpone(m *meta.Model, entities []unsafe.Pointer) bool {
	if len(entities) < PostponeMin || len(m.Keys) != 1 || t.OnTrack != nil || t.knows(m) {
		return false
	}

	// The caller's slice goes to the application, which may change it.
	b := &batch{model: m, n: len(entities), entities: slices.Clone(entities)}

	if !distinctKeys(m, entities) || !b.pack() {
		return false
	}

	t.keep(b)

	return true
}

// knows reports whether a row of m may be tracked.
func (t *Tracker) knows(m *meta.Model) bool {
	for _, b := range t.pending {
		if b.model == m {
			return true
		}
	}

	known := t.first.of(m, false)

	return known != nil && len(known.ints)+len(known.other) > 0
}

func (t *Tracker) keep(b *batch) {
	b.seq = t.seq
	t.seq += uint64(b.n)
	t.pending = append(t.pending, b)
}

// LoadRelated tracks the elements of a one-to-many relation r that was just
// loaded into parents, and records them as what each parent loaded, if it can put
// that off, and reports whether it did. lists are the parents' slices, in the
// same order. It can if the parents' own entries are put off, and no relation
// was loaded into them twice.
func (t *Tracker) LoadRelated(
	r *meta.Relation,
	target *meta.Model,
	parents []unsafe.Pointer,
	lists []Slice,
) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.OnTrack != nil || len(target.Keys) != 1 {
		return false
	}

	of := t.batchOf(parents)
	if of == nil || len(lists) != of.n {
		return false
	}

	for _, other := range of.included {
		if other.relation == r {
			return false
		}
	}

	b := &batch{
		model:    target,
		relation: r,
		parents:  of,
		lists:    lists,
	}

	for _, l := range lists {
		b.n += l.n
	}

	keyed := b.each(func(_ int, entity unsafe.Pointer) bool {
		_, ok := keyOf(target, entity)

		return ok
	})

	if !keyed || !b.pack() {
		return false
	}

	of.included = append(of.included, b)
	t.keep(b)

	return true
}

// Slice is a slice as LoadRelated takes it, of whatever type.
type Slice = run

// SliceAt returns the slice of the n values at base, with no room for more.
func SliceAt(base unsafe.Pointer, n int) Slice { return Slice{base: base, n: n, room: n} }

// Len returns how many values s has.
func (s *run) Len() int { return s.n }

// Base returns the address of the first value of s, or nil if s is a nil slice.
func (s *run) Base() unsafe.Pointer { return s.base }

// batchOf returns the batch whose rows are exactly parents, or nil.
func (t *Tracker) batchOf(parents []unsafe.Pointer) *batch {
	for _, b := range t.pending {
		if b.relation == nil && b.n == len(parents) &&
			b.each(func(i int, entity unsafe.Pointer) bool { return parents[i] == entity }) {
			return b
		}
	}

	return nil
}

// wake makes the entries of the loads put off, in the order they were made. It
// runs with the tracker locked.
func (t *Tracker) wake() {
	if len(t.pending) == 0 {
		return
	}

	pending, seq := t.pending, t.seq
	t.pending = nil

	for _, b := range pending {
		t.seq = b.seq
		t.replay(b)
	}

	t.seq = seq
}

// replay does what LoadAll, or a load of a relation, does with the rows of b.
func (t *Tracker) replay(b *batch) {
	known := t.first.of(b.model, true)

	if len(t.entries) == 0 {
		t.entries = make(map[unsafe.Pointer]*Entry, b.n)
	}

	if len(known.ints) == 0 && b.model.IntegerKey() {
		known.ints = make(map[int64]*Entry, b.n)
	}

	var (
		from    block
		entries []*Entry // of a relation, in the order of lists
		layout  = b.model.SnapshotLayout()
		key     = b.model.Keys[0]
	)

	if b.relation != nil {
		entries = make([]*Entry, 0, b.n)
	}

	b.each(func(i int, entity unsafe.Pointer) bool {
		e, snapshot := from.next(b.model, b.n-i)
		b.unpack(i, snapshot)

		// The entity may hold another row by now, so the key is the snapshot's.
		var id identity

		if n, _, fast := key.IntKeyAt(layout.At(snapshot, key)); fast {
			id = identity{model: b.model, rowKey: rowKey{n: n}}
		} else {
			value, _ := key.KeyAt(layout.At(snapshot, key))
			id = identityOf(b.model, value)
		}

		t.start(e, b.model, entity, Unchanged, snapshot, id, true, known)

		if b.relation != nil {
			e.element = true
			entries = append(entries, e)
		}

		return true
	})

	// A relation through another model is read, never written.
	if r := b.relation; r != nil && (r.Pivot == nil || !r.Pivot.ReadOnly) {
		b.parents.each(func(i int, parent unsafe.Pointer) bool {
			n := b.lists[i].n
			members := make(map[any]*Entry, n)

			for _, e := range entries[:n] {
				members[e.key.value()] = e
			}

			entries = entries[n:]

			t.entries[parent].SetMembers(r, members)

			return true
		})
	}
}

// Clean reports whether a save has nothing to look at: everything tracked was
// loaded, and holds what it held then, relations as well. It says false when it
// would take entries to tell.
func (t *Tracker) Clean() bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.entries) > 0 {
		return false
	}

	for _, b := range t.pending {
		if !b.clean() {
			return false
		}
	}

	return true
}

func (b *batch) clean() bool {
	layout := b.model.SnapshotLayout()

	// The parent of the row at hand, for what points back to it.
	var parents []unsafe.Pointer

	inverse := (*meta.Relation)(nil)

	if b.relation != nil && b.relation.Inverse != nil {
		inverse = b.relation.Inverse
		parents = make([]unsafe.Pointer, 0, len(b.lists))

		b.parents.each(func(_ int, parent unsafe.Pointer) bool {
			parents = append(parents, parent)

			return true
		})
	}

	list, left, plain := -1, 0, make([]bool, len(layout.Fields))

	for j, f := range layout.Fields {
		plain[j] = f.Type != timeType
	}

	return b.each(func(i int, entity unsafe.Pointer) bool {
		if b.relation != nil {
			for left == 0 {
				list++
				left = b.lists[list].n
			}

			left--
		}

		row, times := b.at(i), 0

		for j, f := range layout.Fields {
			now, was := unsafe.Add(entity, f.Offset), unsafe.Add(row, layout.PackedOffsets[j])

			if plain[j] {
				if !equalAt(f, now, was) {
					return false
				}

				continue
			}

			then := unpackTime(*(*int64)(was), b.zones[times])
			times++

			if f.Equal == nil && !(*time.Time)(now).Equal(then) ||
				f.Equal != nil && !equalTime(f, now, then) {
				return false
			}
		}

		for _, r := range b.model.Relations {
			switch {
			case r.Empty(entity):
				// Emptied, if it was loaded with rows.
				if loaded := b.includedList(r, i); loaded != nil && loaded.n > 0 {
					return false
				}
			case r == inverse:
				if *(*unsafe.Pointer)(r.Slot(entity)) != parents[list] {
					return false
				}
			default:
				loaded, now := b.includedList(r, i), (*run)(r.Slot(entity))
				if loaded == nil || loaded.base != now.base || loaded.n != now.n {
					return false
				}
			}
		}

		return true
	})
}

// equalTime compares the time at now with then as f does. It is apart from clean
// because then goes to the heap here.
func equalTime(f *meta.Field, now unsafe.Pointer, then time.Time) bool {
	return f.Equal(now, unsafe.Pointer(&then))
}

// includedList returns the slice that was loaded into relation r of the row at i,
// or nil if none was.
func (b *batch) includedList(r *meta.Relation, i int) *run {
	for _, in := range b.included {
		if in.relation == r {
			return &in.lists[i]
		}
	}

	return nil
}

// at returns the packed copy of the row at i.
func (b *batch) at(i int) unsafe.Pointer {
	return unsafe.Add(b.rows, uintptr(i)*b.model.SnapshotLayout().Packed.Elem().Size())
}

// pack copies the rows, or reports false if a value does not fit: a time past
// what an int64 of nanoseconds holds, or in another zone than the row before's.
func (b *batch) pack() bool {
	layout := b.model.SnapshotLayout()

	b.rows = reflect.MakeSlice(layout.Packed, b.n, b.n).UnsafePointer()
	b.zones = make([]*time.Location, len(layout.Times))

	return b.each(func(i int, entity unsafe.Pointer) bool {
		row, times := b.at(i), 0

		for j, f := range layout.Fields {
			from, to := unsafe.Add(entity, f.Offset), unsafe.Add(row, layout.PackedOffsets[j])

			if f.Type != timeType {
				f.CopyAt(to, from)

				if f.Indirect {
					v := reflect.NewAt(f.Type, to).Elem()
					v.Set(deepCopy(v))
				}

				continue
			}

			at := *(*time.Time)(from)
			n, ok := packTime(at)

			if zone := at.Location(); b.zones[times] == nil {
				b.zones[times] = zone
			} else if b.zones[times] != zone {
				ok = false
			}

			if !ok {
				return false
			}

			*(*int64)(to) = n
			times++
		}

		return true
	})
}

// unpack writes the snapshot of the row at i into out. What a value points to is
// the snapshot's from then on, so each row is unpacked once.
func (b *batch) unpack(i int, out unsafe.Pointer) {
	layout := b.model.SnapshotLayout()
	row, times := b.at(i), 0

	for j, f := range layout.Fields {
		from, to := unsafe.Add(row, layout.PackedOffsets[j]), layout.At(out, f)

		if f.Type != timeType {
			f.CopyAt(to, from)

			continue
		}

		*(*time.Time)(to) = unpackTime(*(*int64)(from), b.zones[times])
		times++
	}
}

// zeroTime stands for the zero time, which many rows hold and which is long before
// the first time an int64 of nanoseconds can say.
const zeroTime = math.MinInt64

// packTime returns t in nanoseconds since 1970, or false if it does not fit, or
// holds more than an instant and a zone.
func packTime(t time.Time) (int64, bool) {
	if t.IsZero() {
		return zeroTime, true
	}

	// A little inside what fits, which ends in 1677 and in 2262.
	const most = math.MaxInt64/int64(time.Second) - 1

	if s := t.Unix(); s < -most || s > most {
		return 0, false
	}

	// A reading of the monotonic clock, which no database gives.
	if t != t.Round(0) {
		return 0, false
	}

	return t.UnixNano(), true
}

func unpackTime(n int64, zone *time.Location) time.Time {
	if n == zeroTime {
		return time.Time{}.In(zone)
	}

	return time.Unix(0, n).In(zone)
}

// The sets distinctKeys looks rows up in, kept from one load to the next.
var (
	intSets = sync.Pool{New: func() any { return map[int64]struct{}{} }}
	anySets = sync.Pool{New: func() any { return map[any]struct{}{} }}
)

// maxSet is the largest set worth keeping: clearing one takes as long as it is
// large, however few keys the next load has.
const maxSet = 1 << 14

// distinctKeys reports whether every one of entities has a key, and no two the
// same.
func distinctKeys(m *meta.Model, entities []unsafe.Pointer) bool {
	first, ok, fast := m.IntKey(entities[0])
	if !fast {
		return distinctBy(&anySets, entities, func(p unsafe.Pointer) (any, bool) {
			return m.KeyOf(p)
		})
	}

	if !ok {
		return false
	}

	// In the order of their keys, up or down, as most queries read them.
	up, down, last := true, true, first

	for _, p := range entities[1:] {
		n, ok, fast := m.IntKey(p)
		if !ok || !fast {
			return false
		}

		up, down, last = up && n > last, down && n < last, n
	}

	if up || down {
		return true
	}

	return distinctBy(&intSets, entities, func(p unsafe.Pointer) (int64, bool) {
		n, ok, fast := m.IntKey(p)

		return n, ok && fast
	})
}

func distinctBy[K comparable](
	sets *sync.Pool,
	entities []unsafe.Pointer,
	key func(unsafe.Pointer) (K, bool),
) bool {
	set := sets.Get().(map[K]struct{})

	defer func() {
		if len(set) <= maxSet {
			clear(set)
			sets.Put(set)
		}
	}()

	for _, p := range entities {
		k, ok := key(p)
		if !ok {
			return false
		}

		set[k] = struct{}{}
	}

	return len(set) == len(entities)
}
