package ant

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/internal/track"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// node is one entity in a unit of work. Its entity pointer may be a private copy
// of the snapshot, for a row whose memory no longer belongs to it.
//
// A save makes a node for every tracked entity, and most of them write nothing,
// so what only some nodes fill is kept apart, in writing, and the flags come
// last, packed into one word.
type node struct {
	model  *meta.Model
	entity unsafe.Pointer
	entry  *track.Entry // nil if the entity is not tracked
	// writing holds the links and relation values of a node that has any, nil
	// until the unit gives it some. Read them through links, linked and
	// scoped, and add to them through the unit's writing.
	writing *nodeWrite
	changed []*meta.Field // fields written by UPDATE
	restore []prior       // values the unit replaced, put back if it fails

	generated []*meta.Field // filled by the database in this unit
	stamped   []*meta.Field // filled in Go in this unit

	// written is what the row was given, taken before an After hook ran.
	written track.Copy

	insert bool
	remove bool
	forced bool // write every field, from MarkModified
	// scratch says entity is a private copy of the entry's row, as orphan and
	// vacate make, which the unit may write into as into the entity itself.
	scratch bool
	walked  bool // its relations were followed, as InsertOnly's are not
	// place says how far the matching of its relations with what they held got.
	place place
	// dropped says the unit let go of the node, as when its entry moved to
	// another address, so it is no longer the node of its entity.
	dropped bool

	// wrote says the node's own statement ran. Outside a transaction it stays
	// when a later statement of the unit fails.
	wrote bool
}

// place is how far a save got with a tracked entity: its relations are matched once,
// and those of an element where the parent that holds it says it is by now. What it
// held before is no guide, as memory that an append or a Delete left can hold the row
// still, with the relations it had then, or another row.
type place uint8

const (
	unseen  place = iota
	inSlice       // in a relation of an entity that was matched
	matched       // with its relations matched
)

// nodeWrite is the part of a node that only a node with a link to fill or a
// relation's values to write has.
type nodeWrite struct {
	links []fkLink // foreign keys to fill before writing
	// linked holds the foreign keys of an untracked row put into a loaded
	// relation, written even if they hold the parent's key already, so a row
	// that is gone, as one this context deleted, fails rather than vanishing.
	linked []*meta.Field
	// scoped holds target-side Eq values assigned to an existing untracked row,
	// whose other fields must not be overwritten by the relation.
	scoped []*meta.Field
	// child says an untracked row that exists was put into a relation whose key
	// it holds. Only that key and the scope are written, so a save checks that
	// nothing else the application set there is lost.
	child bool
	// shared says the key of an untracked row is that of the parent whose relation holds
	// it, and was the application's to give. Nothing tells a new row from a stored one
	// then, so the save looks: seek.
	shared bool
	// whole says to write every field and no relation, as Table.Update does, tracked
	// or not. The row is found among those the model's queries see.
	whole bool
	// first says the node's statement runs before every other: the row a
	// has-one relation let go of gives its foreign key up before the row that
	// replaces it takes the key, which a unique key on it needs.
	first bool
}

// first reports whether n's statement runs before every other.
func (n *node) first() bool { return n.writing != nil && n.writing.first }

// whole reports whether n is written whole, as Table.Update does.
func (n *node) whole() bool { return n.writing != nil && n.writing.whole }

// shared reports whether n may be a new row or a stored one, which seek settles.
func (n *node) shared() bool {
	return n.writing != nil && n.writing.shared && !n.insert && !n.remove
}

// links returns the foreign keys to fill before writing n.
func (n *node) links() []fkLink {
	if n.writing == nil {
		return nil
	}

	return n.writing.links
}

// linked returns the foreign keys n writes as a row put into a loaded relation.
func (n *node) linked() []*meta.Field {
	if n.writing == nil {
		return nil
	}

	return n.writing.linked
}

// takesSecret reports whether f is a foreign key of n that takes the Sensitive key
// of a parent.
func (n *node) takesSecret(f *meta.Field) bool {
	return slices.ContainsFunc(n.links(), func(l fkLink) bool {
		return l.field == f && l.source.Sensitive
	})
}

// param binds n's value of f, hidden from logs if f is Sensitive or takes a
// Sensitive key.
func (n *node) param(f *meta.Field) qb.Param {
	return qb.Param{Value: n.bound(f, f.Bound(f.Value(n.entity).Interface()))}
}

// bound returns v, a value of f in n's row, as it is bound: marked as a day if f is a
// date, and hidden from logs if f is Sensitive or takes a Sensitive key.
func (n *node) bound(f *meta.Field, v any) any {
	return hidden(asDay(f, v), f.Sensitive || n.takesSecret(f)).Value
}

// conflict is the ConcurrencyError of n's row, which prints no key that holds a
// Sensitive one.
func (n *node) conflict() *ConcurrencyError {
	key, _ := n.model.KeyOf(n.entity)

	err := concurrencyError(n.model, key)
	err.redacted = err.redacted || slices.ContainsFunc(n.model.Keys, n.takesSecret)

	return err
}

// scoped returns the relation's Eq values assigned to n.
func (n *node) scoped() []*meta.Field {
	if n.writing == nil {
		return nil
	}

	return n.writing.scoped
}

// prior is a value a unit replaced in an entity, such as the version it moved on.
type prior struct {
	field *meta.Field
	value reflect.Value
}

// copyOf returns a copy of f's value in entity.
func copyOf(f *meta.Field, entity unsafe.Pointer) reflect.Value {
	return copyOfValue(f.Value(entity))
}

func copyOfValue(v reflect.Value) reflect.Value {
	out := reflect.New(v.Type()).Elem()
	out.Set(v)

	return out
}

// undoing returns how a rollback takes back what the unit wrote into n's entity
// once its row is gone: the values the database filled, such as a generated key,
// and those the unit filled, such as timestamps and the version. It is given
// the address the entity has by then, and a value changed since stays. A key
// given back to the database lets the next save insert the entity again. With
// no transaction whose rollback ant would see, there is nothing to take back.
func (u *unit) undoing(n *node) func(entity unsafe.Pointer) {
	if u.s.tx == nil || !u.s.tx.sees() {
		return nil
	}

	filled := slices.Clone(n.restore)

	for _, f := range slices.Concat(n.generated, n.stamped) {
		filled = append(filled, prior{f, reflect.Zero(f.Type)})
	}

	if len(filled) == 0 {
		return nil
	}

	left := make([]any, len(filled))

	for i, p := range filled {
		left[i] = copyOf(p.field, n.entity).Interface()
	}

	if u.elements == nil {
		u.elements = &elements{}
	}

	found := u.elements
	found.order = u.order

	key, keyed := n.model.KeyOf(n.entity)

	return func(entity unsafe.Pointer) {
		held := []unsafe.Pointer{entity}

		// An element whose slice was sorted, shifted or grown since is elsewhere
		// too. Its memory from then may hold another row, or be the slice the
		// application goes back to, as when Tx runs again.
		if keyed {
			places := []unsafe.Pointer{entity, n.entity, found.at()[rowID{n.model, key}]}
			held = places[:0]

			for _, p := range places {
				if p == nil || slices.Contains(held, p) {
					continue
				}

				if k, ok := n.model.KeyOf(p); ok && k == key {
					held = append(held, p)
				}
			}
		}

		for _, at := range held {
			for i, p := range filled {
				if v := p.field.Value(at); reflect.DeepEqual(v.Interface(), left[i]) {
					v.Set(p.value)
				}
			}
		}
	}
}

// elements finds, by key, the elements that the relation slices of a unit's
// entities hold now.
type elements struct {
	order []*node
	found map[rowID]unsafe.Pointer
}

// at looks once, when a rollback starts to undo the unit.
func (e *elements) at() map[rowID]unsafe.Pointer {
	if e.found != nil {
		return e.found
	}

	e.found = map[rowID]unsafe.Pointer{}
	seen := map[unsafe.Pointer]bool{}

	var visit func(model *meta.Model, entity unsafe.Pointer)

	visit = func(model *meta.Model, entity unsafe.Pointer) {
		if seen[entity] {
			return
		}

		seen[entity] = true

		for _, r := range model.Relations {
			if r.Empty(entity) {
				continue
			}

			link, err := linkFor(r)
			if err != nil {
				continue
			}

			for _, related := range r.Related(entity) {
				if key, ok := link.Target.KeyOf(related); ok && r.Kind == meta.Many {
					e.found[rowID{link.Target, key}] = related
				}

				visit(link.Target, related)
			}
		}
	}

	for _, n := range e.order {
		visit(n.model, n.entity)
	}

	return e.found
}

// fkLink fills a foreign key from a parent just before a node is written.
type fkLink struct {
	parent *node
	field  *meta.Field // on this node
	source *meta.Field // on the parent
}

// unit is one atomic write. It finds what must change, orders it so parents
// exist before their children, and runs it in one transaction.
type unit struct {
	s      *state
	nodes  map[unsafe.Pointer]*node
	order  []*node // in discovery order
	pivots []pivotChange
	// versions holds the version each versioned row has after a write of this
	// unit, so that another instance of the row is written over it. It is made
	// by the first such write.
	versions map[rowID]reflect.Value
	// inTx reports whether the statements of this unit run in a transaction,
	// whether the caller's or one the unit opens itself.
	inTx bool
	// dry plans the unit without changing any entity, for HasChanges.
	dry bool
	// clash is the error of an UPDATE shared by several rows that may not fail for
	// rows written one by one.
	clash error
	// alone writes each changed row in a statement of its own, and resumed takes up
	// a save that has told interceptors and events of its changes already.
	alone, resumed bool
	// held holds the rows the relations of tracked entities hold now, other
	// than parents, made the first time a has-one relation lets go of one.
	held map[rowID]unsafe.Pointer
	// began holds the tracked entities as the save found them, before any was matched
	// with where it is now, and claimed where relations hold rows: claims.
	began   []*node
	claimed map[rowID]claim
	// elements finds the unit's entities again if a rollback undoes it. It is made
	// by the first insert in a transaction that may, and not kept in the unit
	// itself, which would then be on the heap for every save.
	elements *elements
	// keyed holds the parts of a key that the unit gave the elements of a loaded
	// relation, by element: completeKeys.
	keyed map[unsafe.Pointer][]*meta.Field
	// placed holds the addresses of the elements that the slices of tracked entities
	// hold: adopt.
	placed map[unsafe.Pointer]bool
	// byKey finds the parents that children touch, by the field the children refer to,
	// and touched holds what the entities the unit did not write are to be told: touchRow.
	byKey   map[*meta.Field]parents
	touched []touchedEntry
	// unread holds the rows that left relations whose rows are not tracked: readLetGo.
	unread []unreadRow
	// taken holds what relations held when the save was planned, by entity, if hooks
	// run that could change it: watch. single says the unit is one statement outside a
	// transaction.
	taken  map[*node]taken
	single bool
	// steps holds what keyStep said of each table, where the database has one.
	steps map[*meta.Model]int64
	// spare and given are where writing takes the write parts of nodes from:
	// blocks that double in size, made only once a node needs one. A block is
	// never moved, so a part keeps its address for the unit's life.
	spare []nodeWrite
	given int
}

// writing returns n's write part, giving it one the first time.
func (u *unit) writing(n *node) *nodeWrite {
	if n.writing != nil {
		return n.writing
	}

	if len(u.spare) == 0 {
		u.spare = make([]nodeWrite, max(u.given, 4))
	}

	n.writing = &u.spare[0]
	u.spare = u.spare[1:]
	u.given++

	return n.writing
}

// replacing keeps f's value in n's entity, to be put back if the unit fails or is
// rolled back, before the unit replaces it. The first value kept is the one to go
// back to, whatever the unit puts there after it.
func (n *node) replacing(f *meta.Field) {
	if slices.Contains(n.stamped, f) ||
		slices.ContainsFunc(n.restore, func(p prior) bool { return p.field == f }) {
		return
	}

	// Most of them are empty, as a new child's foreign key is, and an empty value
	// needs no copy.
	if f.Value(n.entity).IsZero() {
		n.stamped = append(n.stamped, f)

		return
	}

	n.restore = append(n.restore, prior{f, copyOf(f, n.entity)})
}

// filled records fields, which the database filled, to go back to zero if the unit
// fails or is rolled back. Those that replacing kept go back to that value instead.
func (n *node) filled(fields []*meta.Field) {
	if len(n.restore) == 0 {
		n.generated = fields

		return
	}

	n.generated = slices.DeleteFunc(slices.Clone(fields), func(f *meta.Field) bool {
		return slices.ContainsFunc(n.restore, func(p prior) bool { return p.field == f })
	})
}

// pivotChange adds or removes one join table row.
type pivotChange struct {
	r      *meta.Relation
	link   meta.Link
	parent *node
	target *node // when adding
	key    any   // the target's key, when removing
	remove bool
}

func (c pivotChange) run(ctx context.Context, u *unit, to exec.Executor) error {
	local, ok := c.link.Local.Key(c.parent.entity)
	if !ok {
		return ErrNoKey
	}

	p := c.r.Pivot

	if c.remove {
		model, err := u.s.filteredPivot(p)
		if err != nil {
			return err
		}

		_, err = u.s.runOn(ctx, to, pivotDelete(p, model, local, []any{c.key}))

		return err
	}

	foreign, ok := c.link.Foreign.Key(c.target.entity)
	if !ok {
		return ErrNoKey
	}

	return u.s.linkPairs(ctx, to, p, local, []any{foreign})
}

func newUnit(s *state) *unit {
	return &unit{s: s, nodes: map[unsafe.Pointer]*node{}}
}

func (u *unit) add(model *meta.Model, entity unsafe.Pointer) *node {
	if n, ok := u.nodes[entity]; ok {
		return n
	}

	n := &node{model: model, entity: entity, stamped: slices.Clone(u.keyed[entity])}

	if entry := u.s.tracker.Get(entity); entry != nil && entry.Holds(entity) {
		n.entry = entry
	}

	u.nodes[entity] = n
	u.order = append(u.order, n)

	return n
}

// hold makes n the node of entry, with what the application asked for it.
func (n *node) hold(entry *track.Entry) {
	n.entry = entry
	n.insert = entry.State == track.Added
	n.remove = entry.State == track.Deleted
	n.forced = entry.State == track.Modified
}

// insert schedules an entity, and with related set, walks its relations.
func (u *unit) insert(model *meta.Model, entity unsafe.Pointer, related bool) error {
	n := u.add(model, entity)
	n.insert = true

	if related {
		return u.walk(n)
	}

	return nil
}

// whole schedules a whole write of an entity: every field, and no relation.
func (u *unit) whole(model *meta.Model, entity unsafe.Pointer) error {
	// add takes memory that holds another key for another row, as an element of a
	// slice that moved leaves it. An entity that stays where it is had its key edited.
	if e := u.s.tracker.Get(entity); e != nil && !e.Element() && e.KeyChanged() {
		return fmt.Errorf("%w: %s", ErrKeyChanged, model.Type.Name())
	}

	u.writing(u.add(model, entity)).whole = true

	return nil
}

// collect gathers every tracked entity and its pending changes. Relations are
// reconciled first, because slice elements may have moved in memory, and until
// they are matched by key, an entry's memory may hold another row.
//
// A context that only read, and changed nothing it read, has nothing to gather.
func (u *unit) collect() error {
	if u.s.tracker.Clean() {
		return nil
	}

	entries := u.s.tracker.Entries()

	for _, e := range entries {
		if e.State == track.Deleted {
			u.s.tracker.SetAside(e)
		}
	}

	// Every entry has an address of its own and the unit is new, so each gets a
	// node, made here in one block and not looked up one by one.
	nodes := make([]node, len(entries))

	fresh := len(u.nodes) == 0

	if fresh {
		u.nodes = make(map[unsafe.Pointer]*node, len(entries))
		u.order = make([]*node, 0, len(entries))
	}

	for i, e := range entries {
		var n *node

		if fresh {
			n = &nodes[i]
			n.model, n.entity = e.Model, e.Entity
			u.nodes[e.Entity] = n
			u.order = append(u.order, n)
		} else {
			n = u.add(e.Model, e.Entity)
		}

		n.hold(e)
	}

	u.began = slices.Clone(u.order)

	if err := u.reconcileAll(u.began); err != nil {
		return err
	}

	if err := u.adopt(); err != nil {
		return err
	}

	// Those it found have relations of their own.
	if err := u.reconcileAll(u.unmatched()); err != nil {
		return err
	}

	for _, n := range slices.Clone(u.order) {
		if u.current(n) && !n.remove {
			if err := u.walk(n); err != nil {
				return err
			}
		}
	}

	var left []*track.Entry

	for _, n := range u.order {
		if n.entry == nil || n.entity != n.entry.Entity || n.remove || !n.entry.KeyChanged() {
			continue
		}

		// The memory an element left when its slice got shorter is cleared. Nothing
		// is known of its row there, which was in no relation that was loaded.
		if !n.entry.Element() || u.placed[n.entity] || !awaitsKey(n.model, n.entity) {
			return fmt.Errorf("%w: %s", ErrKeyChanged, n.model.Type.Name())
		}

		left = append(left, n.entry)
	}

	for _, entry := range left {
		u.vacate(entry)
	}

	return nil
}

// reconcileAll matches the relations of the tracked entities in left, and of those that
// this finds, from the top down: an element after the parent whose slice holds it,
// which moves its entry to where it is. One that no parent the tracker knows holds
// comes last.
func (u *unit) reconcileAll(left []*node) error {
	for ; len(left) > 0; left = u.unmatched() {
		found, err := u.reconcileThose(left, true)
		if err == nil && !found {
			found, err = u.reconcileThose(left, false)
		}

		if err != nil || !found {
			return err
		}
	}

	return nil
}

// reconcileThose matches the relations of the entities in left, or with placed set only
// of those whose place is known, and reports whether there were any.
func (u *unit) reconcileThose(left []*node, placed bool) (found bool, err error) {
	for _, n := range left {
		if n.entry == nil || n.place == matched || !u.current(n) ||
			placed && n.entry.Element() && n.place != inSlice || n.elsewhere() {
			continue
		}

		n.place, found = matched, true

		if err := u.reconcile(n); err != nil {
			return false, err
		}
	}

	return found, nil
}

// unmatched returns the nodes of tracked entities whose relations are still to be
// matched.
func (u *unit) unmatched() []*node {
	var out []*node

	for _, n := range u.order {
		if n.entry != nil && n.place != matched && !n.scratch {
			out = append(out, n)
		}
	}

	return out
}

// elsewhere reports whether n's entry has relations to match and n's memory holds
// another row than the entry's.
func (n *node) elsewhere() bool {
	return (len(n.entry.Members) > 0 || len(n.entry.Parents) > 0) && !n.entry.Holds(n.entity)
}

// current reports whether n has not been replaced during reconciliation. Only
// drop takes a node out, and it says so on the node, which spares a lookup for
// every tracked entity of every save.
func (u *unit) current(n *node) bool { return !n.dropped }

// claim is where a relation holds a row now. One of a parent this save removes is
// leaving: the row goes as any other taken out of its relation does, with the
// values it has there.
type claim struct {
	entity  unsafe.Pointer
	leaving bool
}

// claims finds, by key, the entity that each relation of an entity this save
// reaches holds, so a row moved to another parent is not mistaken for one removed. A
// relation counts whether it was loaded or not, and a parent whether it is new or
// not, so a child moved to a parent added in this save, or to one whose relation was
// never loaded, is moved there. Only a save that misses a row looks for it, and by
// then other rows may have been matched, so it looks through the entities as they
// were found.
func (u *unit) claims() (map[rowID]claim, error) {
	if u.claimed != nil {
		return u.claimed, nil
	}

	u.claimed = map[rowID]claim{}

	return u.claimed, u.reach(
		u.began,
		func(n *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer) {
			if r.Kind != meta.Many || r.Pivot != nil {
				return
			}

			if key, ok := link.Target.KeyOf(entity); ok {
				row := rowID{link.Target, key}
				if _, held := u.claimed[row]; !held || !n.remove {
					u.claimed[row] = claim{entity, n.remove}
				}
			}
		},
	)
}

// search follows relations from the tracked entities of a save, as the save does: a
// new parent can be known only from the slice or the pointer of another.
type search struct {
	u *unit
	// visit is given each entity a relation holds, with the tracked node that holds it,
	// or that led to the untracked one that does.
	visit func(n *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer)
	// at and rows find the tracked nodes, by address and those of elements by row.
	at   map[unsafe.Pointer]*node
	rows map[rowID]*node
	// found has the nodes whose entity a relation holds, and seen the entities whose
	// relations were followed.
	found map[*node]bool
	seen  map[unsafe.Pointer]bool
}

// reach calls visit with every entity that a relation of the tracked ones among from
// holds, and with what those hold in turn.
//
// It goes by the memory the application uses. An element of a slice is where its
// parent's slice has it, and the place it was tracked at counts only if no relation
// holds its row: after an append or a cut made a new slice, the old one still holds the
// element with everything that was in it.
func (u *unit) reach(
	from []*node,
	visit func(n *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer),
) error {
	s := &search{
		u:     u,
		visit: visit,
		at:    make(map[unsafe.Pointer]*node, len(from)),
		rows:  map[rowID]*node{},
		found: map[*node]bool{},
		seen:  make(map[unsafe.Pointer]bool, len(from)),
	}

	var elements []*node

	for _, n := range from {
		if n.entry == nil {
			continue
		}

		s.at[n.entity] = n

		if !n.entry.Element() {
			continue
		}

		elements = append(elements, n)

		if key, ok := n.entry.OriginalKey(); ok {
			s.rows[rowID{n.model, key}] = n
		}
	}

	// What a parent that stays holds is no part of one that goes.
	for _, remove := range []bool{false, true} {
		for _, n := range from {
			if n.entry != nil && !n.entry.Element() && n.remove == remove {
				if err := s.follow(n, n.model, n.entity); err != nil {
					return err
				}
			}
		}
	}

	// The rest are elements that left their slice, or whose parent isn't tracked. One
	// that another of them holds is found from there, if it is in no circle.
	rest := slices.DeleteFunc(elements, func(n *node) bool {
		return s.found[n] || !n.entry.Holds(n.entity)
	})

	held := map[*node]bool{}

	for _, n := range rest {
		for _, r := range n.model.Relations {
			for _, entity := range r.Related(n.entity) {
				if other := s.node(meta.OfType(r.Target), entity); other != nil && other != n {
					held[other] = true
				}
			}
		}
	}

	for _, below := range []bool{false, true} {
		for _, n := range rest {
			if held[n] == below && !s.found[n] {
				if err := s.follow(n, n.model, n.entity); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// node returns the tracked node of the entity a relation holds, or nil: the one tracked
// there, or that of an element with its row, which moved.
func (s *search) node(model *meta.Model, entity unsafe.Pointer) *node {
	if n := s.at[entity]; n != nil && n.entry.Holds(entity) {
		return n
	}

	key, ok := model.KeyOf(entity)
	if !ok {
		return nil
	}

	return s.rows[rowID{model, key}]
}

// follow visits what the relations of entity hold. It is n's, or was found from there.
func (s *search) follow(n *node, model *meta.Model, entity unsafe.Pointer) error {
	if s.seen[entity] {
		return nil
	}

	s.seen[entity] = true

	if !n.remove {
		if err := s.u.completeKeys(model, entity); err != nil {
			return err
		}
	}

	for _, r := range model.Relations {
		if r.Pivot != nil && r.Pivot.ReadOnly || r.Empty(entity) {
			continue
		}

		link, err := linkFor(r)
		if err != nil {
			return err
		}

		for _, related := range r.Related(entity) {
			s.visit(n, r, link, related)

			next := s.node(link.Target, related)
			if next == nil {
				next = n
			} else {
				s.found[next] = true
			}

			if err := s.follow(next, link.Target, related); err != nil {
				return err
			}
		}
	}

	return nil
}

// completeKeys gives the rows in entity's relations the part of their key that is the
// key of entity, where they leave it out, as an element decoded from a request body
// does: {FolderID, Number} with only the Number. Which row such an element is
// can't be told without it, and one taken for a new row would be inserted while
// the row it stands for is still there.
//
// It writes into the entities, so each value is taken back if the save fails, and
// once a dry unit is planned.
func (u *unit) completeKeys(model *meta.Model, entity unsafe.Pointer) error {
	for _, r := range model.Relations {
		if r.Pivot != nil || r.ThroughKey != nil || r.Pick != nil || r.Empty(entity) {
			continue
		}

		link, err := linkFor(r)
		if err != nil {
			return err
		}

		if link.BelongsTo || !link.Foreign.Primary {
			continue
		}

		for _, child := range r.Related(entity) {
			given, err := completeKey(r, link, entity, child)
			if err != nil {
				return err
			}

			if len(given) > 0 {
				u.gaveKey(child, given)
			}
		}
	}

	return nil
}

// completeKey fills the part of child's key that refers to parent, which holds
// child in its relation r, if it is empty and parent has a key to give. It returns
// the fields it filled.
func completeKey(
	r *meta.Relation,
	link meta.Link,
	parent, child unsafe.Pointer,
) ([]*meta.Field, error) {
	if !link.Foreign.Primary || !isZeroValue(link.Foreign.Value(child)) ||
		isZeroValue(link.Local.Value(parent)) {
		return nil, nil
	}

	key, ok := link.Local.Key(parent)
	if !ok {
		return nil, nil
	}

	if err := setKey(link.Foreign, child, key, link.Local.Sensitive); err != nil {
		return nil, fmt.Errorf("ant: set foreign key %s: %w", link.Foreign.Name, err)
	}

	given := []*meta.Field{link.Foreign}

	if f := r.MorphField; f != nil && f.Primary && isZeroValue(f.Value(child)) {
		f.Value(child).Set(reflect.ValueOf(r.MorphValue))

		given = append(given, f)
	}

	return given, nil
}

// gaveKey notes that the unit filled parts of entity's key, which were empty.
func (u *unit) gaveKey(entity unsafe.Pointer, parts []*meta.Field) {
	if u.keyed == nil {
		u.keyed = map[unsafe.Pointer][]*meta.Field{}
	}

	u.keyed[entity] = append(u.keyed[entity], parts...)

	if n := u.nodes[entity]; n != nil {
		n.stamped = append(n.stamped, parts...)
	}
}

// plan reports whether the unit would write anything, and changes no entity.
func (u *unit) plan() (bool, error) {
	u.dry = true

	defer func() {
		for entity, fields := range u.keyed {
			for _, f := range fields {
				f.Value(entity).SetZero()
			}
		}
	}()

	if err := u.collect(); err != nil {
		return false, err
	}

	return u.writesAnything(), nil
}

// adopt finds the elements that moved with a relation slice of a parent whose
// members the tracker has no record of, as one detached and attached again:
// reconcile follows the moves of the members it knows, and this the rest. An
// element no entry holds, whose row a tracked element held at an address that
// no tracked parent's relation holds any more, or that holds another row by now, is
// that element moved, and its entry goes with it. Without this the edit made to it
// would be lost, since the entry would compare its old memory, which nothing
// changes, with its snapshot.
func (u *unit) adopt() error {
	held := map[unsafe.Pointer]bool{}
	u.placed = held

	added := u.addedAlone()
	u.forgetCleared(added)

	type orphan struct {
		row    rowID
		link   meta.Link
		entity unsafe.Pointer
	}

	var (
		untracked []orphan
		fresh     []newChild
	)

	for _, n := range u.order {
		if n.entry == nil || !u.current(n) {
			continue
		}

		for _, r := range n.model.Relations {
			if r.Kind != meta.Many || r.Pivot != nil || r.Empty(n.entity) {
				continue
			}

			link, err := linkFor(r)
			if err != nil {
				return err
			}

			for _, entity := range r.Related(n.entity) {
				held[entity] = true

				at := u.s.tracker.Get(entity)
				if at != nil && (at.Holds(entity) || awaitsKey(link.Target, entity)) {
					continue
				}

				if awaitsKey(link.Target, entity) {
					if len(added[link.Target]) > 0 {
						fresh = append(fresh, newChild{n, r, link, entity})
					}

					continue
				}

				if key, ok := link.Target.KeyOf(entity); ok {
					untracked = append(untracked, orphan{rowID{link.Target, key}, link, entity})
				}
			}
		}
	}

	if err := u.addedTwice(added, held, fresh); err != nil {
		return err
	}

	if len(untracked) == 0 {
		return nil
	}

	// The elements left behind, by row, and the entities given to Add that no
	// relation holds, which may be elements left behind too. A row left behind
	// twice is not guessed at.
	left, given := map[rowID]*track.Entry{}, map[rowID]*track.Entry{}

	for _, n := range u.order {
		e := n.entry
		if e == nil || !e.Element() && !n.insert || !u.current(n) || n.remove {
			continue
		}

		var (
			key any
			ok  bool
		)

		switch stays := e.Holds(e.Entity); {
		case !stays && !n.insert:
			// The memory was cleared or holds another row by now, as when the slice
			// got shorter, and the row is the one it was tracked for.
			key, ok = e.OriginalKey()
		case stays && !held[e.Entity] && !awaitsKey(n.model, e.Entity):
			key, ok = e.Model.KeyOf(e.Entity)
		}

		if !ok {
			continue
		}

		rows := left

		if n.insert {
			rows = given
		}

		row := rowID{e.Model, key}
		if _, twice := rows[row]; twice {
			rows[row] = nil
		} else {
			rows[row] = e
		}
	}

	for _, o := range untracked {
		if n := u.nodes[o.entity]; n != nil && (n.entry == nil || n.entry.Holds(o.entity)) {
			continue
		}

		if e := left[o.row]; e != nil {
			u.relocate(e, o.entity)
			delete(left, o.row)

			continue
		}

		// Two new entities with one key and other values are two rows by mistake,
		// which the database refuses.
		if e := given[o.row]; e != nil && copies(o.link, e.Entity, o.entity) {
			u.relocate(e, o.entity)
			delete(given, o.row)
		}
	}

	return nil
}

// newChild is a new element of a tracked parent's slice, which the save inserts
// though nothing added it.
type newChild struct {
	parent *node
	r      *meta.Relation
	link   meta.Link
	entity unsafe.Pointer
}

// awaitsKey reports whether entity still has to be given its key, by the database
// or a generator, so nothing tells yet which row it is.
func awaitsKey(model *meta.Model, entity unsafe.Pointer) bool {
	key := model.Key()

	return key != nil && (key.Generated || key.Generator != nil) && isZeroValue(key.Value(entity))
}

// addedAlone returns the entities given to Add that have no key yet, by model.
func (u *unit) addedAlone() map[*meta.Model][]*node {
	var out map[*meta.Model][]*node

	for _, n := range u.order {
		if !n.insert || n.entry == nil || !u.current(n) || !awaitsKey(n.model, n.entity) {
			continue
		}

		if out == nil {
			out = map[*meta.Model][]*node{}
		}

		out[n.model] = append(out[n.model], n)
	}

	return out
}

// forgetCleared leaves out of the save each added entity that slices.Delete, or
// a function like it, cleared: memory with no value in it, past the end of a
// tracked parent's slice. Its row went with the element, or moved to another
// one. The entry stays, for an append that uses the memory again.
func (u *unit) forgetCleared(added map[*meta.Model][]*node) {
	cleared := map[reflect.Type][]*node{}

	for model, nodes := range added {
		for _, n := range nodes {
			if reflect.NewAt(model.Type, n.entity).Elem().IsZero() {
				cleared[model.Type] = append(cleared[model.Type], n)
			}
		}
	}

	if len(cleared) == 0 {
		return
	}

	for _, parent := range slices.Clone(u.order) {
		if parent.entry == nil {
			continue
		}

		for _, r := range parent.model.Relations {
			if r.Kind != meta.Many {
				continue
			}

			for _, n := range cleared[r.Target] {
				if u.current(n) && r.Spare(parent.entity, n.entity) {
					u.drop(n.entry)
				}
			}
		}
	}
}

// addedTwice refuses a save that would insert a new element of a tracked parent's
// slice once for the slice and once for an Add of it, as it does when the slice
// moved in between: Add tracks an address, and the element is a copy at another
// one by then, with no key that says the two are one row (#729). An added entity
// that no relation holds, with the values of a new element, is taken for one.
func (u *unit) addedTwice(
	added map[*meta.Model][]*node,
	held map[unsafe.Pointer]bool,
	fresh []newChild,
) error {
	// By the key to the parent, which a copy may lack and digest leaves out.
	alone := map[*meta.Field]map[string][]*node{}

	for _, c := range fresh {
		model, foreign := c.link.Target, c.link.Foreign

		byText := alone[foreign]
		if byText == nil {
			byText = map[string][]*node{}
			alone[foreign] = byText

			for _, n := range added[model] {
				if !held[n.entity] && u.current(n) {
					at := digest(model, foreign, n.entity)
					byText[at] = append(byText[at], n)
				}
			}
		}

		if len(byText) == 0 {
			continue
		}

		for _, n := range byText[digest(model, foreign, c.entity)] {
			if copies(c.link, n.entity, c.entity) {
				return fmt.Errorf(
					"%w: a new %s was given to ant.Add, and %s.%s holds a copy of it, as appending to a slice can move its elements, so both would be inserted: leave out the Add, since SaveChanges inserts the new elements of a tracked %[3]s",
					ErrAddedTwice,
					model.Type.Name(),
					c.parent.model.Type.Name(),
					c.r.Name,
				)
			}
		}
	}

	return nil
}

// copies reports whether the element has the values of an added entity: every
// column but the key to the parent, which either may not have been given.
func copies(link meta.Link, added, element unsafe.Pointer) bool {
	for _, f := range link.Target.Writable() {
		if track.Same(f, added, element) {
			continue
		}

		if f != link.Foreign || !isZeroValue(f.Value(added)) && !isZeroValue(f.Value(element)) {
			return false
		}
	}

	return true
}

// digest returns text that is the same for two entities with the same values, to
// find a copy among many without comparing each pair. It leaves out skip.
func digest(model *meta.Model, skip *meta.Field, entity unsafe.Pointer) string {
	var out []byte

	for _, f := range model.Writable() {
		if v := f.Value(entity); f != skip && v.Kind() == reflect.String {
			out = strconv.AppendQuote(out, v.String())
		}
	}

	return string(out)
}

// reconcile matches a parent's loaded relations against what they hold now.
func (u *unit) reconcile(n *node) error {
	// An entry that moved to an element of its parent is seen here first with the
	// relations the element holds.
	if !n.remove {
		if err := u.completeKeys(n.model, n.entity); err != nil {
			return err
		}
	}

	defer u.holds(n)

	for r, members := range n.entry.Members {
		link, err := linkFor(r)
		if err != nil {
			return err
		}

		for _, entity := range r.Related(n.entity) {
			if key, ok := link.Target.KeyOf(entity); ok {
				entry := members[key]

				switch {
				case entry == nil || entry.Entity == entity:
				case r.Pivot != nil && keyOnly(link.Target, entity):
					// It names a row to link, which is linked already.
					u.vacate(entry)
				default:
					u.relocate(entry, entity)
				}
			}
		}

		current := map[any]struct{}{}

		for _, entity := range r.Related(n.entity) {
			if key, ok := link.Target.KeyOf(entity); ok {
				current[key] = struct{}{}
			}
		}

		for key, entry := range members {
			if _, kept := current[key]; kept {
				continue
			}

			if r.Pivot != nil {
				u.pivots = append(u.pivots, pivotChange{
					r:      r,
					link:   link,
					parent: n,
					key:    key,
					remove: true,
				})

				u.vacate(entry)

				continue
			}

			if entry == nil {
				if err := u.letGoUntracked(n, r, link, key); err != nil {
					return err
				}

				continue
			}

			// A child the application detached is no longer the tracker's to
			// delete or unlink, and one it removed is deleted as it asked.
			if !u.s.tracker.Tracks(entry) || entry.State == track.Deleted {
				continue
			}

			claimed, err := u.claims()
			if err != nil {
				return err
			}

			if to, moved := claimed[rowID{link.Target, key}]; moved {
				u.relocate(entry, to.entity)

				// The entry takes over what was asked for at its new place: a row
				// removed there is deleted, though its parent goes as well.
				if !to.leaving || entry.State == track.Deleted {
					continue
				}
			}

			u.orphan(link, entry)
		}
	}

	// A has-one pointer is the truth about its relation, as a slice is. One
	// that picks a row of many is a view of them, and one through another
	// table does not own its row. The model's relations, in their order, keep
	// the order of the statements the same from one save to the next.
	for _, r := range n.model.Relations {
		key, _ := n.entry.Parents.Of(r)
		if key == nil || r.Pick != nil || r.ThroughKey != nil || r.Pivot != nil {
			continue
		}

		link, err := linkFor(r)
		if err != nil {
			return err
		}

		if link.BelongsTo {
			continue
		}

		if entity := rowOf(r, link, n.entity, key); entity != nil {
			// What a removed parent holds goes with it, or is the database's to unlink.
			if !n.remove {
				u.replaced(link, key, entity)
			}

			continue
		}

		if err := u.letGo(n, r, link, key); err != nil {
			return err
		}
	}

	return nil
}

// holds notes which entities are where n's slices have them.
func (u *unit) holds(n *node) {
	for _, r := range n.model.Relations {
		if r.Kind != meta.Many || r.Empty(n.entity) {
			continue
		}

		for _, entity := range r.Related(n.entity) {
			if m := u.nodes[entity]; m != nil && m.place == unseen {
				m.place = inSlice
			}
		}
	}
}

// rowOf returns the entity that relation r of entity holds for the row with the
// key, or nil.
func rowOf(r *meta.Relation, link meta.Link, entity unsafe.Pointer, key any) unsafe.Pointer {
	for _, related := range r.Related(entity) {
		if k, ok := link.Target.KeyOf(related); ok && k == key {
			return related
		}
	}

	return nil
}

// replaced takes the entry of a row that a has-one relation still holds to where
// the relation holds it now, if the application put another struct with the same
// key in its place: the values of that one are the row's, as those of an element
// put in a slice are.
func (u *unit) replaced(link meta.Link, key any, entity unsafe.Pointer) {
	if u.s.tracker.Get(entity) != nil {
		return
	}

	// An element of a slice elsewhere is an instance of its own, and a row that is
	// deleted is not brought back by a struct with its key.
	entry := u.s.tracker.Find(link.Target, key)
	if entry == nil || entry.Element() || entry.State == track.Deleted {
		return
	}

	u.relocate(entry, entity)
}

// letGo settles the row a has-one relation held when last loaded or saved, and
// holds no longer. A row that another relation holds now has moved there, and
// the new parent's link writes it. Any other is orphaned, as a child taken out
// of a slice is: deleted, or unlinked if its key is nullable.
func (u *unit) letGo(n *node, r *meta.Relation, link meta.Link, key any) error {
	entry := u.s.tracker.Find(link.Target, key)

	values, untracked := u.s.tracker.Untracked(n.entry, r, link.Target, key)
	if entry == nil && !untracked || entry != nil && entry.State == track.Deleted {
		return nil
	}

	held, err := u.heldRows()
	if err != nil {
		return err
	}

	switch entity := held[rowID{link.Target, key}]; {
	case entity != nil && entry == nil:
	case entity != nil:
		// It can be another struct for the row there, put in its place first.
		u.replaced(link, key, entity)
	case entry == nil:
		u.unread = append(u.unread, unreadRow{n, r, link, key, values})
	default:
		u.writing(u.orphan(link, entry)).first = true
	}

	return nil
}

// unreadRow is a row that relation r of parent held when it was loaded, and holds no
// longer, of which the tracker knows only the key.
type unreadRow struct {
	parent *node
	r      *meta.Relation
	link   meta.Link
	key    any
	values []any // of the key's columns
}

// letGoUntracked settles a row taken out of a slice whose rows were loaded without
// being tracked. One that another relation holds now has moved there.
func (u *unit) letGoUntracked(n *node, r *meta.Relation, link meta.Link, key any) error {
	values, untracked := u.s.tracker.Untracked(n.entry, r, link.Target, key)
	if !untracked {
		return nil
	}

	claimed, err := u.claims()
	if err != nil {
		return err
	}

	if to, moved := claimed[rowID{link.Target, key}]; moved && !to.leaving {
		return nil
	}

	// The row can be tracked all the same, where it was loaded by itself.
	switch entry := u.s.tracker.Find(link.Target, key); {
	case entry == nil:
		u.unread = append(u.unread, unreadRow{n, r, link, key, values})
	case entry.State != track.Deleted:
		u.orphan(link, entry)
	}

	return nil
}

// readLetGo reads the rows of unread, which hooks and observers are given whole, and
// lets go of those that still belong to the parent that held them, as of a tracked row.
// It runs before the unit is put in order.
func (u *unit) readLetGo(ctx context.Context) error {
	for _, row := range u.unread {
		var (
			entity unsafe.Pointer
			err    error
		)

		if parent, ok := row.parentKey(); ok {
			// The database says whether two texts are the same key, as it did for the
			// include: one of another case can be.
			foreign := keyEquals(row.link.Target, row.link.Foreign, parent)

			entity, err = u.readRow(ctx, u.s.exec, row.link.Target, row.values, foreign...)
			if err != nil {
				return err
			}
		}

		if entity == nil || !row.ofKind(entity) {
			u.s.tracker.LetGo(row.link.Target, row.key)

			continue
		}

		n := u.orphan(row.link, track.Loaded(row.link.Target, entity))

		if row.r.Kind == meta.One {
			u.writing(n).first = true
		}
	}

	return nil
}

// parentKey returns what the foreign key of the row holds if it still belongs to the
// parent: another session may have given it to another one.
func (r unreadRow) parentKey() (any, bool) {
	if key, ok := r.parent.entry.OriginalKeyOf(r.link.Local); ok {
		return key, true
	}

	return r.link.Local.Key(r.parent.entity)
}

// ofKind reports whether the row at entity refers to the parent's table, if its foreign
// key can refer to several.
func (r unreadRow) ofKind(entity unsafe.Pointer) bool {
	f := r.r.MorphField

	return f == nil || !r.link.Target.Has(f) || f.Value(entity).Interface() == r.r.MorphValue
}

// readRow reads the row of model whose key has the values, or returns nil if the
// database has none that a write of the model would find and that matches conds.
func (u *unit) readRow(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	values []any,
	conds ...qb.Cond,
) (unsafe.Pointer, error) {
	fields := slices.DeleteFunc(slices.Clone(model.Stored()), func(f *meta.Field) bool {
		return f.WriteOnly || f.Computed
	})
	columns := make([]qb.Selected, len(fields))

	for i, f := range fields {
		columns[i] = qb.Selected{Value: qb.Column{Name: f.Column}}
	}

	where := make([]qb.Cond, 0, len(values)+len(conds)+len(model.Filters))

	for i, f := range model.Keys {
		where = append(where, keyEquals(model, f, values[i])...)
	}

	where = append(where, conds...)

	rows, err := u.s.queryOn(ctx, to, &qb.Select{
		Columns: columns,
		From:    qb.Source{Table: model.Table},
		Where:   append(where, writeFilters(model)...),
	})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	if !rows.Next() {
		return nil, rows.Err()
	}

	row := reflect.New(model.Type).UnsafePointer()
	dest := make([]any, len(fields))

	for i, f := range fields {
		dest[i] = f.Dest(row)
	}

	if err := rows.Scan(dest...); err != nil {
		return nil, err
	}

	for _, f := range fields {
		f.InUTC(row)
	}

	return row, rows.Close()
}

// heldRows returns where the relations this save follows hold rows now, other than
// their parents. Like claims, it sees the relations of new entities and loaded ones.
func (u *unit) heldRows() (map[rowID]unsafe.Pointer, error) {
	if u.held != nil {
		return u.held, nil
	}

	u.held = map[rowID]unsafe.Pointer{}

	kept := slices.DeleteFunc(slices.Clone(u.order), func(n *node) bool {
		return n.remove || !u.current(n)
	})

	return u.held, u.reach(
		kept,
		func(_ *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer) {
			if r.Pivot != nil || link.BelongsTo {
				return
			}

			if key, ok := link.Target.KeyOf(entity); ok {
				u.held[rowID{link.Target, key}] = entity
			}
		},
	)
}

// vacate lets go of the node of a target unlinked from a many-to-many relation
// whose memory holds another row now, as when its slice element was set to
// another target: the row itself is not written, and its entry is forgotten
// once the save commits, as the memory is not its own any longer.
func (u *unit) vacate(entry *track.Entry) {
	// A target removed as well keeps its node, which deletes its row by the key
	// it was loaded with.
	if entry == nil || entry.State == track.Deleted || entry.Holds(entry.Entity) {
		return
	}

	u.drop(entry)

	copied := entry.Scratch()
	n := &node{
		model:   entry.Model,
		entity:  copied,
		entry:   entry,
		scratch: true,
		// Nothing to write: the entry's memory holds another row, which its
		// diff would take for this row's edits.
		changed: []*meta.Field{},
	}
	u.nodes[copied] = n
	u.order = append(u.order, n)
}

// keyOnly reports whether entity holds its key and nothing else.
func keyOnly(model *meta.Model, entity unsafe.Pointer) bool {
	for _, f := range model.Fields {
		if !f.Primary && !namesNothing(f.Value(entity)) {
			return false
		}
	}

	return true
}

// isNew reports whether a related entity the tracker does not know must be
// inserted rather than linked: it has no key yet, or one the application chose.
func isNew(model *meta.Model, entity unsafe.Pointer) bool {
	key := model.Key()

	return key == nil || !(key.Generated || key.Generator != nil) || isZeroValue(key.Value(entity))
}

// walk follows a node's relations, scheduling new entities and foreign keys.
func (u *unit) walk(n *node) error {
	n.walked = true

	for _, r := range n.model.Relations {
		if r.Pivot != nil && r.Pivot.ReadOnly {
			continue
		}

		if r.Empty(n.entity) && !u.tracksRelation(n, r) {
			continue
		}

		link, err := linkFor(r)
		if err != nil {
			return err
		}

		for _, entity := range r.Related(n.entity) {
			if err := u.follow(n, r, link, entity); err != nil {
				return err
			}
		}

		// A pointer that held a parent when last loaded or saved, and is empty
		// now, unlinks; one that was empty then leaves the key to the
		// application, which may have set it directly. So does one emptied with a
		// new key set beside it, as a row overwritten with a request body has.
		if n.entry != nil && r.Kind == meta.One {
			if parent, loaded := n.entry.Parents.Of(r); loaded && parent != nil && link.BelongsTo &&
				r.Empty(n.entity) && nullable(link.Local) && !n.rekeyed(link.Local) {
				u.unlink(n, link.Local)
			}
		}
	}

	return nil
}

// unlink clears the foreign key of a relation the application emptied. A dry
// unit notes the change instead.
func (u *unit) unlink(n *node, f *meta.Field) {
	switch v := f.Value(n.entity); {
	case v.IsZero():
	case u.dry:
		n.changed = append(n.changed, f)
	default:
		v.SetZero()
	}
}

// rekeyed reports whether the application gave n's foreign key f another value than
// its row has.
func (n *node) rekeyed(f *meta.Field) bool {
	key, set := f.Key(n.entity)
	stored, had := n.entry.OriginalKeyOf(f)

	return set && (!had || key != stored)
}

func (u *unit) tracksRelation(n *node, r *meta.Relation) bool {
	if n.entry == nil {
		return false
	}

	_, members := n.entry.Members[r]
	_, parent := n.entry.Parents.Of(r)

	return members || parent
}

// relocate points an entry at the entity's new address, after a slice moved. What
// the application asked for goes with the entry: the node found at the address may
// be one of a row removed from there, whose removal is that row's own.
//
// An entry of a row that was loaded whole doesn't go to where an include loaded it with
// some of its columns: the others would be taken for edits, and written as zero.
func (u *unit) relocate(entry *track.Entry, entity unsafe.Pointer) {
	if u.s.tracker.LoadedPartly(entry.Model, entity) {
		return
	}

	stale := u.drop(entry)

	removed := u.s.tracker.Move(entry, entity)

	n := u.add(entry.Model, entity)
	n.hold(entry)
	n.place = inSlice

	if stale != nil && stale.place == matched {
		n.place = matched
	}

	if removed != nil {
		// Its copy holds no relations to match, and it is only deleted.
		n := u.add(removed.Model, removed.Entity)
		n.hold(removed)
		n.place = matched
	}
}

// drop removes the node an entry had, if it still owns its address, and returns
// it.
func (u *unit) drop(entry *track.Entry) *node {
	stale := u.nodes[entry.Entity]
	if stale == nil || stale.entry != entry {
		return nil
	}

	stale.dropped = true

	delete(u.nodes, entry.Entity)
	u.order = slices.DeleteFunc(u.order, func(other *node) bool { return other == stale })

	return stale
}

// follow schedules one related entity and the foreign key between the two. A
// tracked relation that still holds what was loaded adds no link, so that a
// foreign key changed directly is not overwritten.
func (u *unit) follow(n *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer) error {
	if link.BelongsTo && u.nodes[entity] == nil && n.pointsToRemoved(r, entity) {
		return nil
	}

	seen := u.nodes[entity] != nil

	other := u.add(link.Target, entity)
	unmoved := u.unmoved(n, r, link, entity)

	// A target that was linked when last seen is a row, also with a key the
	// application chose, and so is one that was loaded without being tracked. One whose
	// key the unit filled in came without, so it is new.
	if !seen && other.entry == nil &&
		!(unmoved && (r.Pivot != nil || u.loaded(n, r, link, entity))) &&
		(isNew(link.Target, entity) || len(u.keyed[entity]) > 0) {
		other.insert = true
	}

	if r.Pivot == nil && !link.BelongsTo && other.entry == nil && !other.insert {
		u.writing(other).child = true

		if link.Foreign.Primary && n.entry != nil && !n.insert {
			u.writing(other).shared = true
		}
	}

	switch {
	case unmoved && !keyless(n, r, link, entity):
	case r.Kind == meta.Many && r.Pivot == nil && !link.BelongsTo && other.entry == nil &&
		!other.insert && n.entry != nil && (n.entry.Complete || u.tracksRelation(n, r)):
		w := u.writing(other)
		w.links = append(w.links, fkLink{n, link.Foreign, link.Local})
		w.linked = append(w.linked, link.Foreign)

		u.morph(other, r)
	case r.Pivot != nil:
		u.pivots = append(u.pivots, pivotChange{
			r:      r,
			link:   link,
			parent: n,
			target: other,
		})
	case link.BelongsTo && n.entry == nil && n.linksTo(link.Local):
		// The parent whose relation holds an untracked copy of a row has the say
		// over the pointer that came with the copy, which still names the parent it
		// was read with.
	case link.BelongsTo:
		w := u.writing(n)
		w.links = append(w.links, fkLink{other, link.Local, link.Foreign})

		u.morph(n, r)
	default:
		w := u.writing(other)
		w.links = append(w.links, fkLink{n, link.Foreign, link.Local})

		u.morph(other, r)
	}

	if !unmoved && r.Pivot == nil {
		u.scope(other, r)
	}

	if seen {
		return nil
	}

	return u.walk(other)
}

// removedParent is what an entry remembers of a pointer to a parent that a save deleted,
// in place of the parent's key. The entity it points to is of no row, so later saves
// don't write what it holds.
type removedParent struct{ entity unsafe.Pointer }

// pointsToRemoved reports whether r of n still holds entity, whose row a save deleted.
func (n *node) pointsToRemoved(r *meta.Relation, entity unsafe.Pointer) bool {
	if n.entry == nil {
		return false
	}

	parent, _ := n.entry.Parents.Of(r)

	return parent == removedParent{entity}
}

// morph records which table n's polymorphic foreign key refers to, unless the
// unit is dry; the link it goes with counts as a write either way.
func (u *unit) morph(n *node, r *meta.Relation) {
	if !u.dry {
		n.setMorph(r)
	}
}

// scope applies target-side Eq conditions when a relation gains a row. Other
// conditions remain read filters, and an unmoved relation leaves edits alone.
func (u *unit) scope(n *node, r *meta.Relation) {
	if u.dry {
		return
	}

	for _, cond := range r.Scope {
		compare, ok := qb.CompareOf(cond)
		if !ok || compare.Op != qb.OpEq || ownerSide(r, cond) {
			continue
		}

		column, ok := compare.Left.(qb.Column)
		if !ok || column.Table != n.model.Table {
			continue
		}

		f := n.model.Column(column.Name)

		param, ok := qb.ParamOf(compare.Right)
		if f == nil || !ok || !slices.Contains(n.model.Writable(), f) ||
			!n.insert && !slices.Contains(n.model.Updatable(), f) {
			continue
		}

		value := given(param.Value)

		current := f.Value(n.entity)

		equal := reflect.DeepEqual(current.Interface(), value)
		if !equal {
			n.replacing(f)
		}

		v := reflect.ValueOf(value)
		if v.Kind() == reflect.Pointer && !v.IsNil() {
			cloned := reflect.New(v.Type().Elem())
			cloned.Elem().Set(v.Elem())
			v = cloned
		}

		current.Set(v)

		if equal {
			continue
		}

		if n.entry == nil && !n.insert && !slices.Contains(n.scoped(), f) {
			w := u.writing(n)
			w.scoped = append(w.scoped, f)
		}
	}
}

// setMorph records which table a polymorphic foreign key refers to.
func (n *node) setMorph(r *meta.Relation) {
	if f := r.MorphField; f != nil && n.model.Has(f) {
		n.replacing(f)
		f.Value(n.entity).Set(reflect.ValueOf(r.MorphValue))
	}
}

// keyless reports whether the required foreign key between n and a related
// entity holds its zero value, which names no parent, as in a child decoded from
// a request body that gave none and put in place of a loaded one. Such a key is
// set from the relation, as a moved child's is, while a nullable one left empty
// is the application's to clear (#152).
func keyless(n *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer) bool {
	holder, f := entity, link.Foreign

	switch {
	case r.Pivot != nil:
		return false
	case link.BelongsTo:
		holder, f = n.entity, link.Local
	}

	return !nullable(f) && isZeroValue(f.Value(holder))
}

// unmoved reports whether entity is where the tracker last saw it in r.
func (u *unit) unmoved(n *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer) bool {
	if n.entry == nil {
		return false
	}

	key, ok := link.Target.KeyOf(entity)
	if !ok {
		return false
	}

	if r.Kind == meta.Many {
		_, member := n.entry.Members[r][key]

		return member
	}

	parent, loaded := n.entry.Parents.Of(r)

	return loaded && parent == key
}

// loaded reports whether r of n holds the row at entity since a load that tracks no
// rows.
func (u *unit) loaded(n *node, r *meta.Relation, link meta.Link, entity unsafe.Pointer) bool {
	key, _ := link.Target.KeyOf(entity)
	_, untracked := u.s.tracker.Untracked(n.entry, r, link.Target, key)

	return untracked
}

// orphan schedules a child removed from its relation, working from a private
// copy, because its slice element may hold another row by now. As in EF Core, a
// required child is deleted and an optional one is unlinked, which writes its
// version and UpdatedAt as any update does. Where the element still holds the
// child, the copy is of what it holds, so an edit made before the child left
// the slice is saved with the unlink; otherwise the copy is of the snapshot.
func (u *unit) orphan(link meta.Link, entry *track.Entry) *node {
	u.drop(entry)

	copied, edited := entry.Scratch(), []*meta.Field(nil)

	if entry.Holds(entry.Entity) {
		copied, edited = entry.Current(), entry.Changed()
	}

	n := &node{
		model:   link.Target,
		entity:  copied,
		entry:   entry,
		scratch: true,
	}
	u.nodes[copied] = n
	u.order = append(u.order, n)

	if nullable(link.Foreign) {
		link.Foreign.Value(copied).SetZero()

		n.changed = append(
			slices.DeleteFunc(edited, func(f *meta.Field) bool {
				return f == link.Foreign
			}),
			link.Foreign,
		)

		n.forced = true

		return n
	}

	n.remove = true

	return n
}

// isZeroValue reports whether v is a zero that leaves its column to the database. A
// placeholder is not one: it names no value, so a write has to refuse it.
func isZeroValue(v reflect.Value) bool { return valuer.IsZero(v) && !valuer.HoldsPlaceholder(v) }

// namesNothing reports whether v is zero or only a placeholder, so that the entity says
// nothing of what the row holds.
func namesNothing(v reflect.Value) bool { return valuer.IsZero(v) || valuer.HoldsPlaceholder(v) }

// nullable reports whether a field's zero value is written as NULL, so that
// clearing it unlinks a row. A pointer is, and so is a driver.Valuer whose zero
// value is NULL, such as sql.Null. A Valuer whose zero value is a real value,
// such as uuid.UUID, is not, and neither is a column configured NotNull.
func nullable(f *meta.Field) bool {
	if declared := f.Storage.Nullable; declared != nil && !*declared {
		return false
	}

	if f.Type.Kind() == reflect.Pointer {
		return true
	}

	valuer, ok := reflect.Zero(f.Type).Interface().(driver.Valuer)
	if !ok {
		return false
	}

	value, err := valuer.Value()

	return err == nil && value == nil
}

// sorted returns the nodes with every new parent before its children. Only new
// parents matter: an existing row can be referred to in any order, and a cycle
// among existing rows is not a problem.
func (u *unit) sorted() ([]*node, error) {
	const (
		visiting = 1
		done     = 2
	)

	out := make([]*node, 0, len(u.order))

	// A node with no parent to write first has nothing to visit, which is every
	// node of most saves, so the marks are made only when one has.
	var marks map[*node]int

	var visit func(*node) error

	visit = func(n *node) error {
		if len(n.links()) == 0 && marks == nil {
			out = append(out, n)

			return nil
		}

		if marks == nil {
			marks = make(map[*node]int, len(u.order))

			for _, seen := range out {
				marks[seen] = done
			}
		}

		switch marks[n] {
		case done:
			return nil
		case visiting:
			return ErrCycle
		}

		marks[n] = visiting

		for _, l := range n.links() {
			if l.parent.insert {
				if err := visit(l.parent); err != nil {
					return err
				}
			}
		}

		marks[n] = done
		out = append(out, n)

		return nil
	}

	for _, n := range u.order {
		if !n.remove && n.first() {
			if err := visit(n); err != nil {
				return nil, err
			}
		}
	}

	for _, n := range u.order {
		if !n.remove && !n.first() {
			if err := visit(n); err != nil {
				return nil, err
			}
		}
	}

	return out, nil
}

type rowID struct {
	model *meta.Model
	key   any
}

// removals returns the rows to delete, once each, with children first.
func (u *unit) removals() []*node {
	byKey := map[rowID]*node{}

	var out []*node

	for _, n := range u.order {
		if !n.remove {
			continue
		}

		// The key of the row: the entity's memory may hold another by now, as
		// when its slice shifted once it was removed.
		key, ok := n.model.KeyOf(n.entity)

		if n.entry != nil && n.entry.HasOriginal() {
			key, ok = n.entry.OriginalKey()
		}

		if !ok {
			continue
		}

		id := rowID{n.model, key}
		if byKey[id] == nil {
			byKey[id] = n
			out = append(out, n)
		}
	}

	if len(out) < 2 {
		return out
	}

	children := childrenAmong(out)

	sorted := make([]*node, 0, len(out))
	seen := map[*node]bool{}

	var visit func(*node)

	visit = func(n *node) {
		if seen[n] {
			return
		}

		seen[n] = true

		for _, child := range children[n] {
			visit(child)
		}

		sorted = append(sorted, n)
	}

	for _, n := range out {
		visit(n)
	}

	return sorted
}

// stored returns the value f holds in n's row, which the entity may have
// changed since, as in a child moved to another parent and then removed.
func (n *node) stored(f *meta.Field) (any, bool) {
	if n.entry != nil && n.entry.HasOriginal() {
		return n.entry.OriginalKeyOf(f)
	}

	return f.Key(n.entity)
}

// childrenAmong finds, for each row, those of the others whose foreign key
// refers to it. Either model may be the one that declares the relation.
func childrenAmong(rows []*node) map[*node][]*node {
	type column struct {
		model *meta.Model
		field *meta.Field
	}

	children := map[*node][]*node{}
	indexes := map[column]map[any][]*node{}

	// holding returns the rows of a model that hold a value in a field.
	holding := func(model *meta.Model, f *meta.Field, value any) []*node {
		at := column{model, f}

		index, made := indexes[at]
		if !made {
			index = map[any][]*node{}

			for _, n := range rows {
				if n.model != model {
					continue
				}

				if key, ok := n.stored(f); ok {
					index[key] = append(index[key], n)
				}
			}

			indexes[at] = index
		}

		return index[value]
	}

	for _, n := range rows {
		for _, r := range n.model.Relations {
			// The key of a row reached through another table is not in its own.
			if r.Pivot != nil || r.ThroughKey != nil {
				continue
			}

			link, err := linkFor(r)
			if err != nil {
				continue
			}

			key, ok := n.stored(link.Local)
			if !ok {
				continue
			}

			for _, other := range holding(link.Target, link.Foreign, key) {
				switch {
				case other == n:
				case link.BelongsTo:
					children[other] = append(children[other], n)
				case r.MorphField != nil && other.model.Has(r.MorphField) &&
					r.MorphField.Value(other.entity).Interface() != r.MorphValue:
				default:
					children[n] = append(children[n], other)
				}
			}
		}
	}

	return children
}

// bytesOnly reports whether t is a slice of bytes that does not scan itself.
func bytesOnly(t reflect.Type) bool {
	return t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 &&
		!reflect.PointerTo(t).Implements(reflect.TypeFor[sql.Scanner]())
}

// setKey sets f, a field of entity that refers to another row, to that row's key
// in the form meta.Field.Key gives it. The two may differ in type, as an int64
// key and an int32 foreign key do, and a key that f can't hold is an error. A Go
// conversion would cut it down to the key of another row, and make a character
// of a number. secret keeps the key out of the error.
func setKey(f *meta.Field, entity unsafe.Pointer, key any, secret bool) error {
	dest := f.Addr(entity)

	// A binary key comes as a string, which ConvertAssign puts in a []byte and in
	// no type made of one.
	if text, ok := key.(string); ok && bytesOnly(f.Type) {
		reflect.ValueOf(dest).Elem().SetBytes([]byte(text))

		return nil
	}

	err := sql.ConvertAssign(driver.ScanContext{}, dest, key)
	if err != nil && (secret || f.Sensitive) {
		return fmt.Errorf("the key %v does not fit in a %s", printed(key, true), f.Type)
	}

	return err
}

// assignForeignKeys copies parent keys into n, and returns the fields it changed.
func (n *node) assignForeignKeys() ([]*meta.Field, error) {
	var changed []*meta.Field

	for _, l := range n.links() {
		key, ok := l.source.Key(l.parent.entity)
		if !ok {
			continue
		}

		if current, set := l.field.Key(n.entity); set && current == key {
			continue
		}

		// After a rollback the key would look like one the application gave the
		// child: a child moved back to its old parent would keep the new one's.
		n.replacing(l.field)

		if err := setKey(l.field, n.entity, key, l.source.Sensitive); err != nil {
			return nil, fmt.Errorf("ant: set foreign key %s: %w", l.field.Name, err)
		}

		changed = append(changed, l.field)
	}

	return changed, nil
}

// pending returns the fields to UPDATE. An untracked node writes only the
// foreign keys and scope values that a relation just assigned.
func (n *node) pending(assigned []*meta.Field) []*meta.Field {
	switch {
	case n.changed != nil:
		return n.changed
	case n.whole():
		return n.wholeFields()
	case n.entry == nil:
		for _, f := range n.linked() {
			if !slices.Contains(assigned, f) {
				assigned = append(assigned, f)
			}
		}

		for _, f := range n.scoped() {
			if !slices.Contains(assigned, f) {
				assigned = append(assigned, f)
			}
		}

		return assigned
	case n.forced:
		// A forced entity has no snapshot, so its UpdatedAt cannot be told from
		// one the application set: leave it out, and update stamps it.
		return slices.DeleteFunc(slices.Clone(n.model.Updatable()), func(f *meta.Field) bool {
			return f == n.model.Updated
		})
	}

	return n.entry.Changed()
}

// wholeFields returns the fields a whole write of n sets: those an update can write,
// without UpdatedAt and the version, which update moves on itself.
//
// A zero WriteOnly field is left out. No read fills one, so the zero of a loaded
// entity says nothing of the row, and writing it would erase a password hash.
func (n *node) wholeFields() []*meta.Field {
	return slices.DeleteFunc(slices.Clone(n.model.Updatable()), func(f *meta.Field) bool {
		return f == n.model.Updated || f == n.model.Version || n.unknown(f)
	})
}

// unknown reports whether f is a WriteOnly field that n's update leaves alone, as
// the entity holds no value for it: no read fills one, so its zero is not the row's.
func (n *node) unknown(f *meta.Field) bool {
	if !f.WriteOnly || n.insert || !namesNothing(f.Value(n.entity)) {
		return false
	}

	return n.whole() || n.entry != nil && !n.forced && !slices.Contains(n.entry.Changed(), f)
}

// writes estimates the statements a unit needs, to avoid a transaction when
// there is nothing to protect. A node whose model touches a parent counts the
// parent's UPDATE too, since touch runs it after the node's own write.
func (u *unit) writes() int {
	count := len(u.pivots)

	for _, n := range u.order {
		if n.insert || n.remove || n.forced || n.whole() || n.relinks() ||
			len(n.scoped()) > 0 ||
			n.changed != nil ||
			n.entry != nil && n.entity == n.entry.Entity && n.entry.Dirty() {
			count++

			if slices.ContainsFunc(n.model.Relations, func(r *meta.Relation) bool {
				return r.Touch
			}) {
				count++
			}
		}
	}

	return count
}

// relinks reports whether a link may write n: one that gives a tracked row the key it
// has does not. An untracked row counts with any, as its save is refused if it holds
// values that would be lost.
func (n *node) relinks() bool {
	if n.entry == nil {
		return len(n.links()) > 0
	}

	return slices.ContainsFunc(n.links(), func(l fkLink) bool {
		return l.parent.insert || n.changes(l)
	})
}

// changes reports whether l gives n another foreign key than it has.
func (n *node) changes(l fkLink) bool {
	key, ok := l.source.Key(l.parent.entity)
	current, set := l.field.Key(n.entity)

	return ok && (!set || current != key)
}

// readsBack reports whether a row the unit writes is read back by a statement of
// its own: an insert where there is no RETURNING, for what LastInsertId does not
// give, an update of a row with fields the database fills on every write, and a
// link through a join model with filters, which showPairs reads.
func (u *unit) readsBack() bool {
	if slices.ContainsFunc(u.pivots, func(c pivotChange) bool {
		model, err := u.s.filteredPivot(c.r.Pivot)

		return !c.remove && err == nil && model != nil
	}) {
		return true
	}

	return slices.ContainsFunc(u.order, func(n *node) bool {
		switch {
		case n.remove:
			return false
		case !n.insert:
			return len(filledOnWrite(n)) > 0
		case u.s.dialect.SupportsReturning() || len(n.model.Keys) == 0:
			return false
		}

		return slices.ContainsFunc(databaseFills(n.model, n.entity), func(f *meta.Field) bool {
			return f != n.model.Key() || !f.Generated
		})
	})
}

// writesAnything reports whether running the unit would write a row, which
// HasChanges asks. writes counts an untracked row with a foreign key to set, which may
// have to be checked; here a key that already holds its parent's does not count, since
// assignForeignKeys leaves it and nothing is written. If the key is the row's own too,
// the row may be new, which only the database can tell.
func (u *unit) writesAnything() bool {
	if len(u.pivots) > 0 || len(u.unread) > 0 {
		return true
	}

	for _, n := range u.order {
		if n.insert || n.remove || n.forced || n.changed != nil ||
			n.entry != nil && n.entity == n.entry.Entity && n.entry.Dirty() {
			return true
		}

		if len(n.linked()) > 0 || len(n.scoped()) > 0 || n.shared() {
			return true
		}

		if slices.ContainsFunc(n.links(), n.changes) {
			return true
		}
	}

	return false
}

// run writes the unit in one transaction and updates the tracker.
func (u *unit) run(ctx context.Context) error {
	if err := u.readLetGo(ctx); err != nil {
		u.failed(ctx, false)

		return err
	}

	if err := u.seek(ctx); err != nil {
		u.failed(ctx, false)

		return err
	}

	order, err := u.sorted()
	if err != nil {
		return err
	}

	if err := u.unsaveable(order); err != nil {
		return err
	}

	removals := u.removals()

	count := u.writes()
	if count == 0 {
		return nil
	}

	u.watch(ctx)

	if !u.resumed {
		if err := u.saving(ctx); err != nil {
			u.failed(ctx, false)

			return err
		}

		if f := u.s.settings.events.Saving; f != nil {
			f(ctx, u.changes())
		}

		if u.reports() {
			if err := u.allUnchanged(true); err != nil {
				u.failed(ctx, false)

				return err
			}
		}
	}

	u.s.wrote(ctx)

	// Inside a transaction, even one write goes in a savepoint, so a failed
	// save leaves the transaction usable, to be retried as SaveChanges promises.
	// Outside one, a write that a SELECT reads back is two statements, and if the
	// second fails, the first must not stay (decision 252).
	several := count > 1 || u.hooked() || u.s.tx != nil || u.readsBack() ||
		u.s.rollsBackCanceled(ctx)

	// With no transaction, each statement stands once it runs.
	standing := u.s.tx == nil && (!several || !u.s.settings.autoTx)

	u.single = standing && count == 1

	// transact opens a transaction for this unit when it is not already in one,
	// so the caller's state says nothing about what these statements run on. The
	// unit records it, for the reads that must see what the write saw.
	u.inTx = !standing

	// A save that panics leaves the entities as one that fails, for a caller that
	// recovers and saves again, unless its writes were committed first (#779).
	var returned, settled bool

	defer func() {
		if !returned && !settled {
			u.failed(ctx, standing)
		}
	}()

	err = u.s.transactHooked(
		ctx,
		several,
		u.hooks(ctx),
		func(ctx context.Context, to exec.Executor) error {
			if err := u.checkChildren(ctx, to); err != nil {
				return err
			}

			if err := u.remove(ctx, to, removals, true); err != nil {
				return err
			}

			for i := 0; i < len(order); {
				batch, err := u.insertBatch(ctx, to, order[i:])
				if err != nil {
					return err
				}

				if len(batch) > 1 {
					if err := u.createMany(ctx, to, batch); err != nil {
						return err
					}

					for _, n := range batch {
						n.wrote = true
					}

					i += len(batch)

					continue
				}

				if batch, passed := u.updateBatch(ctx, order[i:]); passed > 0 {
					if err := u.updateAll(ctx, to, batch); err != nil {
						return err
					}

					i += passed

					continue
				}

				n := order[i]
				i++

				assigned, err := n.assignForeignKeys()
				if err != nil {
					return err
				}

				if err := u.write(ctx, to, n, assigned); err != nil {
					return err
				}
			}

			for _, change := range u.pivots {
				if err := change.run(ctx, u, to); err != nil {
					return err
				}
			}

			if err := u.remove(ctx, to, removals, false); err != nil {
				return err
			}

			if err := u.touch(ctx, to); err != nil {
				return err
			}

			// A single statement was checked before it ran, and stands.
			if u.single {
				return nil
			}

			return u.allUnchanged(false)
		},
		func(ctx context.Context) {
			settled = true

			u.saved(ctx)
		},
	)

	returned = true

	if err != nil {
		u.failed(ctx, standing)

		if f := u.s.settings.events.SaveFailed; f != nil && !u.clashed(err) {
			f(ctx, err)
		}

		return err
	}

	return nil
}

// unsaveable returns an error for a loaded row that was changed and has no key to
// find it by, before anything is written.
func (u *unit) unsaveable(order []*node) error {
	for _, n := range order {
		if len(n.model.Keys) > 0 || n.entry == nil || n.insert || n.remove {
			continue
		}

		if changed := n.pending(nil); len(changed) > 0 {
			return fmt.Errorf(
				"%w: %s was changed (%s) and can't be saved without one: name a key with b.Key, "+
					"or write the row with Update and a condition",
				ErrNoKey,
				n.model.Type.Name(),
				changed[0].Name,
			)
		}
	}

	return nil
}

// linksTo reports whether a relation gives n its foreign key f.
func (n *node) linksTo(f *meta.Field) bool {
	return slices.ContainsFunc(n.links(), func(l fkLink) bool { return l.field == f })
}

// lacksKey reports whether the database is to generate key, the key of n, whose parents
// are written. The key can be the foreign key to one of them as well, and is zero until
// it is copied here: left to the database, the row would go to some other parent.
func (n *node) lacksKey(key *meta.Field) (bool, error) {
	if key == nil || !key.Generated {
		return false, nil
	}

	if n.linksTo(key) {
		if _, err := n.assignForeignKeys(); err != nil {
			return false, err
		}
	}

	return isZeroValue(key.Value(n.entity)), nil
}

// failed takes back what a save that did not finish put in the entities: the
// keys, times and versions of the rows it did not write. With standing set, each
// statement stands once it ran, so what was written is recorded.
func (u *unit) failed(ctx context.Context, standing bool) {
	for _, n := range u.order {
		if standing && n.wrote {
			continue
		}

		for _, f := range slices.Concat(n.generated, n.stamped) {
			f.Value(n.entity).SetZero()
		}

		n.generated, n.stamped = nil, nil

		for _, p := range n.restore {
			p.field.Value(n.entity).Set(p.value)
		}

		n.restore = nil
	}

	// What was written stays, so the tracker records it, and a retry writes
	// only the rest instead of inserting those rows again.
	if standing {
		u.order = slices.DeleteFunc(u.order, func(n *node) bool { return !n.wrote })
		u.commit(ctx)
		u.notify(ctx)
	}
}

// seek settles which untracked rows with their parent's key as their own are new, such
// as a Profile{UserID: user.ID} given to a loaded user: the key is the application's to
// give, so it doesn't say, and no statement would write the row or miss it. One that is
// not in the database, or that this save deletes, is inserted. It runs before the unit is
// put in order, so that such an insert is like any other.
func (u *unit) seek(ctx context.Context) error {
	var sought []*node

	for _, n := range u.order {
		if n.shared() {
			sought = append(sought, n)
		}
	}

	if len(sought) == 0 {
		return nil
	}

	known := map[rowID]*node{}

	for _, n := range u.order {
		if n.entry != nil && known[n.row()] == nil {
			known[n.row()] = n
		}
	}

	var unread []*node

	for _, n := range sought {
		switch other := known[n.row()]; {
		case other == nil:
			unread = append(unread, n)
		case other.remove:
			n.insert = true
		default:
			if err := n.loses(other.entity); err != nil {
				return err
			}

			n.writing.child = false
		}
	}

	return u.readChildren(ctx, u.s.exec, unread, func(n *node, row unsafe.Pointer) error {
		if row == nil {
			n.insert = true

			return nil
		}

		n.writing.child = false

		return n.loses(row)
	})
}

// checkChildren refuses a save that would lose values of a row put into a
// relation without being loaded, such as a line decoded from a request body: of
// such a row only the foreign key and the relation's scope are written. A zero
// value counts as not given, and one the row holds already, or gets from another
// copy in the same save, loses nothing.
func (u *unit) checkChildren(ctx context.Context, to exec.Executor) error {
	var children []*node

	for _, n := range u.order {
		if n.writing != nil && n.writing.child && !n.remove && len(n.given()) > 0 {
			children = append(children, n)
		}
	}

	if len(children) == 0 {
		return nil
	}

	loaded := map[rowID]*node{}

	for _, n := range u.order {
		if n.entry != nil && !n.remove {
			loaded[n.row()] = n
		}
	}

	var unread []*node

	for _, n := range children {
		if other := loaded[n.row()]; other != nil {
			if err := n.loses(other.entity); err != nil {
				return err
			}

			continue
		}

		unread = append(unread, n)
	}

	// A row that is not there is left to the update, which reports it.
	return u.readChildren(ctx, to, unread, func(n *node, row unsafe.Pointer) error {
		if row == nil {
			return nil
		}

		return n.loses(row)
	})
}

// readChildren reads the rows of untracked children, a statement for each model or for
// as many as it can ask for, and calls check with each child and its row, or nil if the
// database has none.
func (u *unit) readChildren(
	ctx context.Context,
	to exec.Executor,
	children []*node,
	check func(n *node, row unsafe.Pointer) error,
) error {
	var models []*meta.Model

	unread := map[*meta.Model][]*node{}

	for _, n := range children {
		if unread[n.model] == nil {
			models = append(models, n.model)
		}

		unread[n.model] = append(unread[n.model], n)
	}

	for _, model := range models {
		for batch := range slices.Chunk(unread[model], u.s.keyBatchSize()) {
			if err := u.readChildrenOf(ctx, to, model, batch, check); err != nil {
				return err
			}
		}
	}

	return nil
}

// given returns the fields the application set in an untracked child that its
// save does not write. The version is checked by the update, and the timestamps
// are ant's to keep.
func (n *node) given() []*meta.Field {
	var out []*meta.Field

	for _, f := range n.model.Updatable() {
		switch {
		case f == n.model.Version || f == n.model.Created || f == n.model.Updated:
		case slices.Contains(n.linked(), f) || slices.Contains(n.scoped(), f):
		case n.linksTo(f):
		case namesNothing(f.Value(n.entity)):
		default:
			out = append(out, f)
		}
	}

	return out
}

// readChildrenOf is readChildren for children of one model.
func (u *unit) readChildrenOf(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	children []*node,
	check func(n *node, row unsafe.Pointer) error,
) error {
	key := model.Key()

	// A row with a key of several columns is one a relation was loaded with.
	if key == nil {
		for _, n := range children {
			values := make([]any, len(model.Keys))

			for i, f := range model.Keys {
				values[i] = f.Value(n.entity).Interface()
			}

			row, err := u.readRow(ctx, to, model, values)
			if err != nil {
				return err
			}

			if err := check(n, row); err != nil {
				return err
			}
		}

		return nil
	}

	fields := []*meta.Field{key}
	keys := make([]any, len(children))

	for i, n := range children {
		keys[i] = key.Value(n.entity).Interface()

		for _, f := range n.given() {
			if !f.WriteOnly && !slices.Contains(fields, f) {
				fields = append(fields, f)
			}
		}
	}

	columns := make([]qb.Selected, len(fields))

	for i, f := range fields {
		columns[i] = qb.Selected{Value: qb.Column{Name: f.Column}}
	}

	build := func(batch []any) *qb.Select {
		return &qb.Select{
			Columns: columns,
			From:    qb.Source{Table: model.Table},
			Where: append(
				[]qb.Cond{
					qb.In{
						Left:   model.ColumnOf(key),
						Values: boundKeys(batch, key.Sensitive),
						Array:  true,
					},
				},
				writeFilters(model)...,
			),
		}
	}

	for read, err := range u.s.keyedReads(ctx, keys, build) {
		if err != nil {
			return err
		}

		stored, err := u.childRows(ctx, to, model, fields, read)
		if err != nil {
			return err
		}

		for _, n := range children[:len(read.keys)] {
			if err := check(n, stored[n.row()]); err != nil {
				return err
			}
		}

		children = children[len(read.keys):]
	}

	return nil
}

// loses returns an error if an untracked child holds a value that row, the same
// row as it will be stored, does not.
func (n *node) loses(row unsafe.Pointer) error {
	var lost []string

	for _, f := range n.given() {
		if f.WriteOnly || !track.Same(f, n.entity, row) {
			lost = append(lost, f.Name)
		}
	}

	if len(lost) == 0 {
		return nil
	}

	key, _ := n.model.KeyOf(n.entity)

	return fmt.Errorf(
		"%w: %s %v was put into a relation without being loaded, so its %s would not be saved; "+
			"load the relation with Include first, save the values with TrackGraph, or set only "+
			"the key to link the row as it is",
		ErrNotTracked,
		n.model.Type.Name(),
		printed(key, hasSensitiveKey(n.model)),
		strings.Join(lost, ", "),
	)
}

// childRows runs read, which selects fields of model, and returns its rows.
func (u *unit) childRows(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	fields []*meta.Field,
	read keyedRead,
) (map[rowID]unsafe.Pointer, error) {
	rows, err := u.s.rowsOn(ctx, to, read.stmt, read.text, read.args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[rowID]unsafe.Pointer{}
	dest := make([]any, len(fields))

	for rows.Next() {
		row := reflect.New(model.Type).UnsafePointer()

		for i, f := range fields {
			dest[i] = f.Dest(row)
		}

		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}

		for _, f := range fields {
			f.InUTC(row)
		}

		if key, ok := model.KeyOf(row); ok {
			out[rowID{model, key}] = row
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return out, rows.Close()
}

// saved brings the tracker up to date after the write commits, and tells the
// observers and the Saved event.
func (u *unit) saved(ctx context.Context) {
	u.commit(ctx)
	u.notify(ctx)

	if f := u.s.settings.events.Saved; f != nil {
		f(ctx, u.changes())
	}
}

// remove deletes the rows of the removals that run first, or of the others.
func (u *unit) remove(ctx context.Context, to exec.Executor, removals []*node, first bool) error {
	for _, n := range removals {
		if n.first() != first {
			continue
		}

		if err := n.beforeDelete(ctx); err != nil {
			return err
		}

		if err := u.delete(ctx, to, n); err != nil {
			return err
		}

		n.wrote = true

		if err := n.afterDelete(ctx); err != nil {
			return err
		}
	}

	return nil
}

// touch updates the parents of written children that ask for it, once each: the
// parent a child has, and the one the write took it from (#841).
func (u *unit) touch(ctx context.Context, to exec.Executor) error {
	touched := map[rowID]bool{}

	for _, n := range u.order {
		if !n.insert && !n.remove && len(n.changed) == 0 {
			continue
		}

		for _, r := range n.model.Relations {
			if !r.Touch {
				continue
			}

			link, err := linkFor(r)
			if err != nil {
				return err
			}

			if link.Target.Updated == nil && link.Target.Version == nil || !link.BelongsTo {
				continue
			}

			for _, key := range n.parents(link) {
				if touched[rowID{link.Target, key}] {
					continue
				}

				touched[rowID{link.Target, key}] = true

				if err := u.touchRow(ctx, to, link, key); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// parents returns the keys of the rows a written node refers to by link: the one
// it holds now, and the one its row held before the write.
func (n *node) parents(link meta.Link) []any {
	var keys []any

	if key, ok := link.Local.Key(n.entity); ok {
		keys = append(keys, key)
	}

	if n.entry != nil && !n.insert {
		if key, ok := n.entry.OriginalKeyOf(link.Local); ok {
			keys = append(keys, key)
		}
	}

	return keys
}

// holder is an entity of a row that a child's write touches: a node the unit wrote, or
// a tracked entity it did not.
type holder struct {
	n     *node
	entry *track.Entry
}

// value returns what f of the row was when the holder last saw it.
func (h holder) value(f *meta.Field) reflect.Value {
	if h.n != nil {
		return f.Value(h.n.entity)
	}

	return h.entry.OriginalValue(f)
}

// sees reports whether the holder last saw the row with the given values of fields.
func (h holder) sees(fields []*meta.Field, known []reflect.Value) bool {
	for i, f := range fields {
		if !reflect.DeepEqual(h.value(f).Interface(), known[i].Interface()) {
			return false
		}
	}

	return true
}

// touchRow sets UpdatedAt of the row of link's target with the given key and moves its
// version on, as an edit of the row does (#904), and tells the entities this context
// holds of it: a parent that kept the time or the version from before would fail its
// next save over a write no one else made (#840). If the row has another version or
// token than they know, someone else did write it, and they are left to fail as they
// would have.
func (u *unit) touchRow(ctx context.Context, to exec.Executor, link meta.Link, key any) error {
	model := link.Target
	rows := u.parentsBy(link)

	var (
		fields []*meta.Field
		set    []qb.Assignment
		now    reflect.Value
	)

	if f := model.Updated; f != nil {
		now = timeValue(f, u.s.settings.timestamp())
		fields = append(fields, f)
		set = append(set, qb.Assignment{Column: f.Column, Value: qb.Param{Value: now.Interface()}})
	}

	// A write of the parent in the same save has moved its version on already.
	if f := model.Version; f != nil && !rows.wrote[key] {
		fields = append(fields, f)
		set = append(set, nextVersion(model))
	}

	if len(set) == 0 {
		return nil
	}

	where := append(
		[]qb.Cond{
			qb.Compare{
				Left:  model.Col(link.Foreign),
				Op:    qb.OpEq,
				Right: hidden(key, link.Sensitive()),
			},
		},
		writeFilters(model)...,
	)

	write := func(where []qb.Cond) (bool, error) {
		result, err := u.s.runOn(ctx, to, &qb.Update{Table: model.Table, Set: set, Where: where})

		return result > 0, err
	}

	holders := u.holders(link, key)
	if len(holders) == 0 {
		_, err := write(where)

		return err
	}

	// The tokens tell whether the row is the one the holders know.
	checks := slices.DeleteFunc(slices.Clone(fields), func(f *meta.Field) bool {
		return !slices.Contains(model.Tokens(), f)
	})

	same := slices.Clone(where)

	for _, f := range checks {
		column := model.ColumnOf(f)

		if value := holders[0].value(f).Interface(); isNull(value) {
			same = append(same, qb.IsNull{Left: column})
		} else {
			same = append(same, qb.CompareValue(column, qb.OpEq, value))
		}
	}

	touched, err := write(same)
	if err != nil {
		return err
	}

	if !touched {
		if len(checks) > 0 {
			_, err = write(where)
		}

		return err
	}

	if len(checks) == 0 {
		checks = fields
	}

	known := make([]reflect.Value, len(checks))

	for i, f := range checks {
		known[i] = copyOfValue(holders[0].value(f))
	}

	for _, h := range holders {
		if !h.sees(checks, known) {
			continue
		}

		for _, f := range fields {
			v := now

			if f == model.Version {
				v = copyOfValue(h.value(f))
				v.SetInt(v.Int() + 1)
			}

			u.tell(h, f, v)
		}
	}

	return nil
}

// tell gives a holder the value v that a touch gave f of its row.
func (u *unit) tell(h holder, f *meta.Field, v reflect.Value) {
	if h.n == nil {
		u.touched = append(u.touched, touchedEntry{h.entry, f, v})

		return
	}

	h.n.replacing(f)
	f.Value(h.n.entity).Set(v)

	if h.n.written.Taken() {
		h.n.written = h.n.written.With(h.n.model, f, v)
	}
}

// touchedEntry is a tracked entity whose row got another value of a field from the write
// of a child, which the tracker is told once the unit is done.
type touchedEntry struct {
	entry *track.Entry
	field *meta.Field
	value reflect.Value
}

// parents are the rows of a model that children may touch, by the value of the field the
// children refer to: the entities that hold each, and whether the unit wrote it.
type parents struct {
	held  map[any][]holder
	wrote map[any]bool
}

// parentsBy returns the rows of link's target that the unit knows, by its field Foreign.
func (u *unit) parentsBy(link meta.Link) parents {
	if rows, built := u.byKey[link.Foreign]; built {
		return rows
	}

	rows := parents{held: map[any][]holder{}, wrote: map[any]bool{}}

	if u.byKey == nil {
		u.byKey = map[*meta.Field]parents{}
	}

	u.byKey[link.Foreign] = rows

	var (
		unwritten []*track.Entry
		untracked []*node
	)

	for _, n := range u.order {
		if n.model != link.Target {
			continue
		}

		wrote := n.insert || n.wrote && (n.remove || len(n.changed) > 0)

		if k, ok := link.Foreign.Key(n.entity); ok && wrote {
			rows.wrote[k] = true

			if !n.remove && !n.scratch {
				rows.held[k] = append(rows.held[k], holder{n: n})
			}
		}

		switch {
		case wrote || n.remove || n.scratch:
		case n.entry != nil:
			unwritten = append(unwritten, n.entry)
		case n.knowsRow():
			untracked = append(untracked, n)
		}
	}

	// Insert and Update know only what they write, not what else is tracked. A parent
	// by its key is looked up by it: holders.
	if link.Foreign != link.Target.Key() && u.s.settings.tracking {
		known := make(map[*track.Entry]bool, len(unwritten))

		for _, entry := range unwritten {
			known[entry] = true
		}

		for _, entry := range u.s.tracker.Entries() {
			if entry.Model == link.Target && entry.HasOriginal() && !known[entry] {
				unwritten = append(unwritten, entry)
			}
		}
	}

	for _, entry := range unwritten {
		k, ok := entry.OriginalKeyOf(link.Foreign)
		if ok && entry.State != track.Deleted && !rows.wrote[k] {
			rows.held[k] = append(rows.held[k], holder{entry: entry})
		}
	}

	for _, n := range untracked {
		if k, ok := link.Foreign.Key(n.entity); ok && !rows.wrote[k] {
			rows.held[k] = append(rows.held[k], holder{n: n})
		}
	}

	return rows
}

// knowsRow reports whether n's entity holds the version and the time of its row, which
// one built from a key alone does not.
func (n *node) knowsRow() bool {
	for _, f := range [...]*meta.Field{n.model.Version, n.model.Updated} {
		if f != nil && f.Value(n.entity).IsZero() {
			return false
		}
	}

	return true
}

// holders returns the entities of the row of link's target whose field Foreign is key,
// the tracked one before one that only a child's pointer holds.
func (u *unit) holders(link meta.Link, key any) []holder {
	rows := u.parentsBy(link)
	held := rows.held[key]

	if rows.wrote[key] || link.Foreign != link.Target.Key() || !u.s.settings.tracking ||
		slices.ContainsFunc(held, func(h holder) bool { return h.entry != nil }) {
		return held
	}

	// Insert and Update know only what they write, not what else is tracked.
	entry := u.s.tracker.Find(link.Target, key)
	if entry == nil || !entry.HasOriginal() || entry.State == track.Deleted {
		return held
	}

	return append([]holder{{entry: entry}}, held...)
}

// hooked reports whether a hook will run, which a transaction must cover, since
// an After hook's error has to undo the write.
func (u *unit) hooked() bool {
	return slices.ContainsFunc(u.order, func(n *node) bool {
		h := hooksOf(n.model)

		return h.afterInsert || h.afterUpdate || h.afterDelete
	})
}

// hooks reports whether any write hook may run for the unit's nodes, Before and
// After ones and Validate, which get a ctx bound to the write's transaction.
func (u *unit) hooks(ctx context.Context) bool {
	return ctx.Value(skipHooks{}) == nil && slices.ContainsFunc(u.order, func(n *node) bool {
		return hooksOf(n.model).writes()
	})
}

func (u *unit) write(ctx context.Context, to exec.Executor, n *node, assigned []*meta.Field) error {
	if n.insert {
		if err := n.beforeInsert(ctx); err != nil {
			return err
		}

		if err := u.unchanged(n); err != nil {
			return err
		}

		if err := u.create(ctx, to, n); err != nil {
			return err
		}

		n.wrote = true

		return n.afterInsert(ctx)
	}

	if n.whole() {
		u.stampKind(n)
	}

	if len(n.pending(assigned)) == 0 {
		if n.whole() {
			return u.present(ctx, to, n)
		}

		return nil
	}

	if err := n.beforeUpdate(ctx); err != nil {
		return err
	}

	if err := u.unchanged(n); err != nil {
		return err
	}

	n.changed = n.pending(assigned)

	if len(n.changed) == 0 {
		return nil
	}

	if err := u.update(ctx, to, n); err != nil {
		return err
	}

	n.wrote = true

	return n.afterUpdate(ctx)
}

// setTime stores a time in a timestamp field of either kind.
func setTime(f *meta.Field, entity unsafe.Pointer, now time.Time) {
	if f.Type == reflect.TypeFor[time.Time]() {
		*(*time.Time)(unsafe.Add(entity, f.Offset)) = now

		return
	}

	f.Value(entity).Set(timeValue(f, now))
}

// timeValue is now as field f holds it. A time stored as a Unix integer is cut
// to what the column keeps, so the struct holds what was written.
func timeValue(f *meta.Field, now time.Time) reflect.Value {
	switch f.Type {
	case reflect.TypeFor[UnixTime]():
		return reflect.ValueOf(UnixTime{Time: now.Truncate(time.Second)})
	case reflect.TypeFor[UnixMilli]():
		return reflect.ValueOf(UnixMilli{Time: now.Truncate(time.Millisecond)})
	}

	return reflect.ValueOf(now)
}

// zeroKey refuses an insert whose single-column key holds its type's zero value
// when nothing fills it: no generator in Go and no default in the database. Such
// a key was written as it was, and the next insert collided with it. An integer
// key is the database's to generate, or one where zero is a key the application
// chose. A generated key that is also the foreign key to a parent is refused too:
// the number the database makes up is some other parent's.
func zeroKey(model *meta.Model, entity unsafe.Pointer) error {
	if len(model.Keys) != 1 {
		return nil
	}

	f := model.Keys[0]

	if parent := f.Parent.Load(); parent != nil && f.Generated && f.Value(entity).IsZero() {
		return fmt.Errorf(
			"%w: %s.%s is the key and refers to %s.%s, so the database can't make one up: "+
				"set it to the key of the %s this row belongs to, or save the row through its relation",
			ErrZeroKey,
			model.Type.Name(),
			f.Name,
			parent.Model.Type.Name(),
			parent.Field.Name,
			parent.Model.Type.Name(),
		)
	}

	switch {
	case f.Generator != nil, f.FromDatabase(), f.ReadOnly, meta.IsInteger(f.Type):
		return nil
	case !f.Value(entity).IsZero():
		return nil
	}

	generator := "ant.GenerateKey"

	switch {
	case f.Type.Kind() == reflect.Array && f.Type.Len() == 16 && f.Type.Elem() == reflect.TypeFor[byte]():
		generator = fmt.Sprintf("ant.GenerateKey(b, &<probe>.%s, ids.UUIDv7[%s])", f.Name, f.Type)
	case f.Type == reflect.TypeFor[string]():
		generator = fmt.Sprintf("ant.GenerateKey(b, &<probe>.%s, ids.UUID)", f.Name)
	}

	return fmt.Errorf(
		"%w and nothing generates it: %s.%s is the zero %s: set it before the insert, generate it with %s in Configure, "+
			"or give the column a default, such as ant:\"default=gen_random_uuid()\" on PostgreSQL",
		ErrZeroKey,
		model.Type.Name(),
		f.Name,
		f.Type,
		generator,
	)
}

// stamp fills automatic values before an insert.
func (u *unit) stamp(n *node) {
	if v := n.model.Version; v != nil && v.Value(n.entity).IsZero() {
		v.Value(n.entity).SetInt(1)
		n.stamped = append(n.stamped, v)
	}

	now := u.s.settings.timestamp()

	for _, f := range [...]*meta.Field{n.model.Created, n.model.Updated} {
		if f != nil && f.Value(n.entity).IsZero() {
			setTime(f, n.entity, now)
			n.stamped = append(n.stamped, f)
		}
	}

	u.stampKind(n)

	for _, f := range n.model.Keys {
		if f.Generator != nil && f.Value(n.entity).IsZero() {
			f.Generator(n.entity)
			n.stamped = append(n.stamped, f)
		}
	}
}

// stampKind fills an empty discriminator with the model's own value.
func (u *unit) stampKind(n *node) {
	if d := n.model.Discriminator; d != nil && d.Value(n.entity).IsZero() {
		d.Value(n.entity).Set(reflect.ValueOf(n.model.DiscriminatorValue))
		n.stamped = append(n.stamped, d)
	}
}

func (u *unit) create(ctx context.Context, to exec.Executor, n *node) error {
	if n.model.ReadOnly {
		return fmt.Errorf("%w: %s", ErrReadOnly, n.model.Type.Name())
	}

	if err := zeroKey(n.model, n.entity); err != nil {
		return err
	}

	u.stamp(n)

	writable := n.model.Writable()

	// The fields the database fills are read back, not written: those zero
	// that have a default or are generated, and the read-only ones.
	var (
		filled    filledFields
		returning []*meta.Field
	)

	for i, f := range writable {
		if f.FromDatabase() && isZeroValue(f.Value(n.entity)) {
			filled.set(i, len(writable))

			returning = append(returning, f)

			if valuer.IsSecure(f.Type) && !f.Value(n.entity).IsZero() {
				n.replacing(f)
			}
		}
	}

	for _, f := range n.model.Fields {
		if f.ReadOnly && !f.Computed && !f.WriteOnly {
			returning = append(returning, f)
		}
	}

	if len(returning) > 0 && !u.s.dialect.SupportsReturning() {
		values := make([]any, 0, len(writable))

		for i, f := range writable {
			if !filled.has(i) {
				values = append(values, n.param(f).Value)
			}
		}

		return u.createThenRead(
			ctx,
			to,
			n,
			oneRowInsert(n.model, writable, &filled, nil, values),
			returning,
		)
	}

	text, args, err := u.insertSQL(n, writable, &filled, returning)
	if err != nil {
		return err
	}

	observed := u.s.withTable(ctx, n.model.Table)

	if len(returning) == 0 {
		_, err := to.ExecContext(observed, text, args...)

		return err
	}

	rows, err := to.QueryContext(observed, text, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}

		return errors.New("ant: insert returned no row")
	}

	dest := make([]any, len(returning))

	for i, f := range returning {
		dest[i] = f.Dest(n.entity)
	}

	if err := rows.Scan(dest...); err != nil {
		return err
	}

	for _, f := range returning {
		f.InUTC(n.entity)
	}

	n.filled(returning)

	return rows.Close()
}

// createThenRead inserts on a database with no RETURNING: the key comes from
// LastInsertId, and anything else the database filled is read back by that key.
// So the key has to be known once the row is in, and a model with no key has
// nothing to find its row by: what the database filled is left unread, where
// reading by no condition took another row's values (#109).
func (u *unit) createThenRead(
	ctx context.Context,
	to exec.Executor,
	n *node,
	stmt *qb.Insert,
	returning []*meta.Field,
) error {
	for _, f := range n.model.Keys {
		if slices.Contains(returning, f) && (f != n.model.Key() || !f.Generated) {
			return fmt.Errorf(
				"%w: %s.%s is a key the database fills, which %s can only report through RETURNING",
				ErrUnsupported,
				n.model.Type.Name(),
				f.Name,
				u.s.dialect.Name(),
			)
		}
	}

	text, args, err := u.s.dialect.Render(stmt)
	if err != nil {
		return err
	}

	result, err := to.ExecContext(u.s.withTable(ctx, n.model.Table), text, args...)
	if err != nil {
		return err
	}

	var (
		rest []qb.Selected
		dest []any
	)

	for _, f := range returning {
		if f == n.model.Key() && f.Generated {
			id, err := result.LastInsertId()
			if err != nil {
				return err
			}

			if err := assignKey(f, n.entity, id); err != nil {
				return err
			}

			continue
		}

		rest = append(rest, qb.Selected{Value: qb.Column{Name: f.Column}})
		dest = append(dest, f.Dest(n.entity))
	}

	if len(n.model.Keys) == 0 {
		return nil
	}

	n.filled(returning)

	if len(rest) == 0 {
		return nil
	}

	byKey := make([]qb.Cond, len(n.model.Keys))

	for i, f := range n.model.Keys {
		value := n.bound(f, f.Value(n.entity).Interface())
		byKey[i] = qb.CompareValue(n.model.ColumnOf(f), qb.OpEq, value)
	}

	read := &qb.Select{
		Columns: rest,
		From:    qb.Source{Table: n.model.Table},
		Where:   byKey,
	}

	text, args, err = u.s.dialect.Render(read)
	if err != nil {
		return err
	}

	rows, err := to.QueryContext(u.s.withTable(u.s.ownRead(ctx), n.model.Table), text, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}

		return errors.New("ant: inserted row was not found")
	}

	if err := rows.Scan(dest...); err != nil {
		return err
	}

	for _, f := range returning {
		f.InUTC(n.entity)
	}

	return rows.Close()
}

// assignKey sets a generated key from the int64 a driver reports.
func assignKey(key *meta.Field, entity unsafe.Pointer, id int64) error {
	// The usual key types are set as they are, and the rest converted as a scan
	// would, which costs a lookup by reflection for every row.
	switch p := key.Addr(entity).(type) {
	case *int64:
		*p = id

		return nil
	case *int:
		*p = int(id)

		return nil
	}

	return sql.ConvertAssign(driver.ScanContext{}, key.Addr(entity), id)
}

// insertBatchLimit caps the rows in one INSERT, well under the parameter limit
// for any sensible table.
const insertBatchLimit = 200

// insertBatch returns the nodes at the start of order that can share one INSERT:
// new rows of one model, none depending on another in the batch, with no hook that
// needs each row written by itself, and with the same columns. Only a generated
// key may come back, because keys are matched to rows by sorting them.
func (u *unit) insertBatch(
	ctx context.Context,
	to exec.Executor,
	order []*node,
) ([]*node, error) {
	first := order[0]
	// Without a transaction, rows before a failure must stay, so each goes alone.
	if !first.insert || first.model.ReadOnly || !u.s.settings.autoTx {
		return nil, nil
	}

	hooks := hooksOf(first.model)

	if ctx.Value(skipHooks{}) == nil &&
		(hooks.validate || hooks.beforeInsert || hooks.afterInsert) {
		return nil, nil
	}

	for _, f := range first.model.Fields {
		if (f.ReadOnly && !f.Computed && !f.WriteOnly) || f.Default {
			return nil, nil
		}
	}

	if len(first.model.Keys) == 0 {
		return nil, nil
	}

	key := first.model.Key() // nil for a composite key, which is never generated

	generated, err := first.lacksKey(key)
	if err != nil {
		return nil, err
	}

	// A row that writes no column is DEFAULT VALUES, which is one row.
	if !slices.ContainsFunc(first.model.Writable(), func(f *meta.Field) bool {
		return !generated || !f.Generated
	}) {
		return nil, nil
	}

	if slices.ContainsFunc(first.model.Relations, func(r *meta.Relation) bool { return r.Touch }) {
		return nil, nil
	}

	// LastInsertId reports one key, so without a step to the others each row goes
	// alone.
	counted := generated && !u.s.dialect.SupportsReturning()

	if step, asked := u.steps[first.model]; counted && asked && step == 0 {
		return nil, nil
	}

	limit := min(
		insertBatchLimit,
		dialect.SyntaxOf(u.s.dialect).ParameterLimit()/max(len(first.model.Writable()), 1),
	)
	batch := make([]*node, 0, min(len(order), limit))
	members := map[*node]bool{}

	for _, n := range order {
		if !n.insert || n.model != first.model || len(batch) == limit {
			break
		}

		if slices.ContainsFunc(n.links(), func(l fkLink) bool { return members[l.parent] }) {
			break
		}

		// A parent that isn't in the batch comes before it, so its key is known.
		if lacks, err := n.lacksKey(key); err != nil {
			return nil, err
		} else if lacks != generated {
			break
		}

		batch = append(batch, n)
		members[n] = true
	}

	if !counted {
		return batch, nil
	}

	if _, asked := u.steps[first.model]; !asked {
		if len(batch) < keyStepRows {
			return nil, nil
		}

		step, err := u.s.keyStep(ctx, to, first.model)
		if err != nil {
			return nil, err
		}

		if u.steps == nil {
			u.steps = map[*meta.Model]int64{}
		}

		u.steps[first.model] = step

		if step == 0 {
			return nil, nil
		}
	}

	return batch, nil
}

// createMany inserts a batch in one statement.
func (u *unit) createMany(ctx context.Context, to exec.Executor, batch []*node) error {
	model := batch[0].model
	key := model.Key()
	generated := key != nil && key.Generated && key.Value(batch[0].entity).IsZero()
	columns := insertColumns(model, generated)
	stmt := &qb.Insert{
		Table:   model.Table,
		Columns: make([]string, len(columns)),
		Rows:    make([][]qb.Expr, len(batch)),
	}

	for i, f := range columns {
		stmt.Columns[i] = f.Column
	}

	values := newRowBlock(len(batch), len(columns))

	for i, n := range batch {
		if _, err := n.assignForeignKeys(); err != nil {
			return err
		}

		if err := n.checkRules(ctx); err != nil {
			return err
		}

		if err := zeroKey(n.model, n.entity); err != nil {
			return err
		}

		u.stamp(n)

		stmt.Rows[i] = values.row(i, columns, n.entity)

		for j, f := range columns {
			if n.takesSecret(f) {
				hideBare(stmt.Rows[i][j : j+1])
			}
		}
	}

	if !generated {
		_, err := u.s.runOn(ctx, to, stmt)

		return err
	}

	keys, err := u.s.insertKeys(ctx, to, stmt, key, u.steps[model])
	if err != nil {
		return err
	}

	// Every node of the batch got the key alone, so they share the list.
	generatedKey := []*meta.Field{key}

	for i, n := range batch {
		if err := assignKey(key, n.entity, keys[i]); err != nil {
			return err
		}

		n.generated = generatedKey
	}

	return nil
}

// rowMatch says which row a write is for: the one with these keys, whose checked
// columns still hold what the entity loaded.
type rowMatch struct {
	model  *meta.Model
	checks []*meta.Field
	// values are the keys, and then what each check compares with, nil for NULL.
	values []any
	// visible leaves out soft-deleted rows as well, as the model's queries do.
	visible bool
}

// keyMatch finds the node's row by the key it was loaded with.
func (n *node) keyMatch() (rowMatch, error) {
	keys := n.model.Keys
	if len(keys) == 0 {
		return rowMatch{}, noKey(n.model)
	}

	loaded := n.entry != nil && n.entry.HasOriginal()

	m := rowMatch{
		model:   n.model,
		values:  make([]any, len(keys), len(keys)+len(n.model.Tokens())),
		visible: n.whole(),
	}

	for i, f := range keys {
		if loaded {
			m.values[i] = n.bound(f, n.entry.OriginalValue(f).Interface())
		} else {
			m.values[i] = n.bound(f, f.Value(n.entity).Interface())
		}
	}

	return m, nil
}

// byKey is the match with no checks.
func (m rowMatch) byKey() rowMatch {
	return rowMatch{model: m.model, values: m.values[:len(m.model.Keys)], visible: m.visible}
}

// where returns the conditions of the match, with the model's own filters if
// filtered is set.
func (m rowMatch) where(filtered bool) []qb.Cond { return m.conds(m.values, filtered) }

// conds is where with values in place of the match's own.
func (m rowMatch) conds(values []any, filtered bool) []qb.Cond {
	model, checks := m.model, m.checks

	out := make([]qb.Cond, 0, len(values)+len(model.Filters))

	for i, f := range model.Keys {
		out = append(out, qb.CompareValue(model.ColumnOf(f), qb.OpEq, values[i]))
	}

	for i, f := range checks {
		if v := values[len(model.Keys)+i]; v == nil {
			out = append(out, qb.IsNull{Left: model.ColumnOf(f)})
		} else {
			out = append(out, qb.CompareValue(model.ColumnOf(f), qb.OpEq, v))
		}
	}

	switch {
	case !filtered:
	case m.visible:
		out = append(out, modelFilters(source{model: model}, nil)...)
	default:
		out = append(out, writeFilters(model)...)
	}

	return out
}

// keyConditions matches the primary key of the model value at entity.
func keyConditions(model *meta.Model, entity unsafe.Pointer) []qb.Cond {
	out := make([]qb.Cond, len(model.Keys))

	for i, f := range model.Keys {
		out[i] = keyEquals(model, f, f.Value(entity).Interface())[0]
	}

	return out
}

// updateBatch returns the nodes at the start of order that can share one UPDATE:
// tracked rows of one model with the same changed columns, with nothing that needs
// a row written by itself. That is a hook, a version or token to check, a column
// to read back, a foreign key to assign, or a unique column among those changed:
// the rows of one statement are written in no given order, and a value one row
// gives up may be the one another takes.
//
// passed is how many nodes of order that deals with: the batch, which can be one
// row or none, and those with nothing to write among and after it, so that none is
// compared with its snapshot twice. It is 0 if the first node is not one this can
// tell of.
func (u *unit) updateBatch(ctx context.Context, order []*node) (batch []*node, passed int) {
	first := order[0]
	if !u.batchesUpdates(ctx, first.model) || !first.plainUpdate() {
		return nil, 0
	}

	changed := first.pending(nil)
	if len(changed) == 0 {
		return nil, 1
	}

	first.changed = changed
	batch, passed = []*node{first}, 1

	// The save stamps UpdatedAt as well.
	if uniqueAmong(first.model, changed) ||
		first.model.Updated != nil && uniqueAmong(first.model, []*meta.Field{first.model.Updated}) {
		return batch, passed
	}

	limit := sharedLimit(u.s.dialect, first.model, changed)

	var rows map[rowID]bool

	for i, n := range order[1:] {
		if n.model != first.model || !n.plainUpdate() || len(batch) == limit {
			break
		}

		pending := n.pending(nil)
		if len(pending) == 0 {
			passed = i + 2

			continue
		}

		if !slices.Equal(pending, changed) {
			break
		}

		if rows == nil {
			rows = map[rowID]bool{first.row(): true}
		}

		// Another instance of a row in the batch is written after it, as its own.
		row := n.row()
		if rows[row] {
			break
		}

		rows[row] = true
		n.changed = pending
		batch, passed = append(batch, n), i+2
	}

	return batch, passed
}

// clashed reports whether a shared UPDATE of u failed with err in a way that rows
// written one by one may not: it missed a row, and only a statement for each tells
// which (#701), or a trigger made PostgreSQL refuse it. The save is then run again
// with each row in a statement of its own. It is not once the undo failed too, which
// joins another error to the clash: what the save wrote may still be there.
func (u *unit) clashed(err error) bool { return err != nil && err == u.clash }

// refusedForItsTrigger reports whether err is PostgreSQL refusing an UPDATE of
// several rows as a BEFORE trigger, run for one of them, wrote to another that the
// statement had yet to reach. In a statement of its own each row can be written
// (#630).
func refusedForItsTrigger(err error) bool { return SQLState(err) == "27000" }

// batchesUpdates reports whether rows of model may share an UPDATE.
func (u *unit) batchesUpdates(ctx context.Context, model *meta.Model) bool {
	// Without a transaction, rows before a failure must stay, so each goes alone.
	if u.alone || !u.s.settings.autoTx || model.ReadOnly ||
		!dialect.SyntaxOf(u.s.dialect).UpdateFrom ||
		len(model.Keys) == 0 || len(model.Tokens()) > 0 {
		return false
	}

	if hooks := hooksOf(model); ctx.Value(skipHooks{}) == nil &&
		(hooks.validate || hooks.beforeUpdate || hooks.afterUpdate) {
		return false
	}

	// Those the database fills on every write are read back for each row.
	return !slices.ContainsFunc(model.Fields, func(f *meta.Field) bool {
		return f.ReadOnly && !f.Computed && !f.WriteOnly
	})
}

// plainUpdate reports whether n is a tracked row, where it was tracked, whose
// changes are those of its own fields.
func (n *node) plainUpdate() bool {
	return !n.insert && !n.remove && n.writing == nil && n.entry != nil &&
		n.entity == n.entry.Entity && n.entry.HasOriginal()
}

// uniqueAmong reports whether a write of fields can meet a unique index of model.
func uniqueAmong(model *meta.Model, fields []*meta.Field) bool {
	if slices.ContainsFunc(fields, func(f *meta.Field) bool { return f.Unique }) {
		return true
	}

	return slices.ContainsFunc(model.Indexes, func(idx *meta.Index) bool {
		// What a predicate or an expression reads is not known.
		return idx.Unique &&
			(idx.Where != "" || slices.ContainsFunc(idx.Parts, func(p meta.IndexPart) bool {
				return p.Field == nil || slices.Contains(fields, p.Field)
			}))
	})
}

// updateAll writes the rows of an updateBatch.
func (u *unit) updateAll(ctx context.Context, to exec.Executor, batch []*node) error {
	if len(batch) == 1 {
		return u.write(ctx, to, batch[0], nil)
	}

	if len(batch) > 1 {
		if err := u.updateMany(ctx, to, batch); err != nil {
			return err
		}
	}

	for _, n := range batch {
		n.wrote = true
	}

	return nil
}

// updateMany writes a batch in one statement.
func (u *unit) updateMany(ctx context.Context, to exec.Executor, batch []*node) error {
	model := batch[0].model

	for _, n := range batch {
		if err := n.checkRules(ctx); err != nil {
			return err
		}

		u.stampUpdate(n)
	}

	bound := len(model.Keys) + len(batch[0].changed)

	affected, err := runShared(ctx, u.s, to, batch, bound, func(rows []*node) qb.Statement {
		stmt := sharedUpdate(
			model,
			rows[0].changed,
			len(rows),
			func(i int, f *meta.Field, key bool) reflect.Value {
				if key {
					return rows[i].entry.OriginalValue(f)
				}

				return f.Value(rows[i].entity)
			},
		)
		stmt.Where = append(stmt.Where, writeFilters(model)...)

		return stmt
	})

	whole := u.s.wholly(ctx)

	if err != nil {
		if refusedForItsTrigger(err) {
			if whole {
				return refusedInWhole(model, err)
			}

			u.clash = err
		}

		return err
	}

	if affected < int64(len(batch)) {
		if whole {
			return u.gone(ctx, to, batch, len(batch)-int(affected))
		}

		u.clash = &ConcurrencyError{Model: model.Type.Name()}

		return u.clash
	}

	return nil
}

// gone returns the conflict of a shared UPDATE that missed rows of batch, in a
// transaction that can't undo it to write them one by one. It names the first row
// it is sure of. The UPDATE itself can move a row out of the model's filters, so
// the hidden rows are the missed ones only if there are no more of them, and a
// row that is not there at all is one in any case.
func (u *unit) gone(ctx context.Context, to exec.Executor, batch []*node, missed int) error {
	var hidden []*node

	missing := func(n *node, filtered bool) (bool, error) {
		match, err := n.keyMatch()
		if err != nil {
			return false, err
		}

		found, err := u.matchesOne(ctx, to, n.model, match.where(filtered))

		return !found, err
	}

	for _, n := range batch {
		is, err := missing(n, true)
		if err != nil {
			return err
		}

		if is {
			hidden = append(hidden, n)
		}
	}

	if len(hidden) == missed {
		return hidden[0].conflict()
	}

	for _, n := range hidden {
		is, err := missing(n, false)
		if err != nil {
			return err
		}

		if is {
			return n.conflict()
		}
	}

	return &ConcurrencyError{Model: batch[0].model.Type.Name()}
}

// refusedInWhole says what to do about refusedForItsTrigger in a transaction that
// can't undo the UPDATE to write its rows one by one.
func refusedInWhole(model *meta.Model, err error) error {
	return fmt.Errorf(
		"ant: a trigger on %s changes rows that share an UPDATE, which ant writes one by one "+
			"in a transaction without ant.AllOrNothing: %w",
		model.Table.Name,
		err,
	)
}

// runShared runs the statement that build makes of rows, and returns how many rows
// it wrote. Each row binds bound values. The caller sized rows by those alone, as it
// cannot tell what the model's filters bind, so if the statement has more parameters
// than the database takes, runShared splits it (#698, #739). To a write that opened
// no transaction for its one statement, it returns errSplit instead.
func runShared[R any](
	ctx context.Context,
	s *state,
	to exec.Executor,
	rows []R,
	bound int,
	build func(rows []R) qb.Statement,
) (int64, error) {
	stmt := build(rows)

	text, args, err := s.render(ctx, stmt)
	if err != nil {
		return 0, err
	}

	over := len(args) - dialect.SyntaxOf(s.dialect).ParameterLimit()
	if over <= 0 || len(rows) == 1 {
		return s.execOn(ctx, to, stmt, text, args)
	}

	if _, ok := to.(alone); ok {
		return 0, errSplit
	}

	// Leaving out as many rows as bind what is over makes room.
	size := max(1, len(rows)-(over+bound-1)/bound)

	var total int64

	for part := range slices.Chunk(rows, size) {
		n, err := runShared(ctx, s, to, part, bound, build)
		if err != nil {
			return 0, err
		}

		total += n
	}

	return total, nil
}

// sharedLimit returns how many rows of model may share an UPDATE of fields by what
// the rows bind, which is one where the database has no such statement.
func sharedLimit(d dialect.Dialect, model *meta.Model, fields []*meta.Field) int {
	syntax := dialect.SyntaxOf(d)
	if !syntax.UpdateFrom {
		return 1
	}

	// Each row binds its key, its fields and a stamp.
	return max(1, min(insertBatchLimit, syntax.ParameterLimit()/(len(model.Keys)+len(fields)+1)))
}

// sharedUpdate returns an UPDATE of several rows, which joins the table to their new
// values by key. value returns field f of row i, or, if key is set, the key the row
// is found by.
func sharedUpdate(
	model *meta.Model,
	set []*meta.Field,
	rows int,
	value func(i int, f *meta.Field, key bool) reflect.Value,
) *qb.Update {
	alias := "ant_rows"
	if strings.EqualFold(model.Table.Name, alias) {
		alias = "ant_new_rows" // PostgreSQL refuses the table's own name (#700)
	}

	fields := slices.Concat(model.Keys, set)
	values := &qb.Values{
		Columns: make([]string, len(fields)),
		Rows:    make([][]qb.Expr, rows),
		Like:    model.Table,
		Of:      make([]string, len(fields)),
	}
	stmt := &qb.Update{Table: model.Table, From: &qb.Source{Values: values, Alias: alias}}

	for j, f := range fields {
		// Names of their own, so that a filter's column can only be the table's.
		name := "ant_" + strconv.Itoa(j)
		values.Columns[j], values.Of[j] = name, f.Column

		if j < len(model.Keys) {
			stmt.Where = append(stmt.Where, qb.Compare{
				Left:  model.ColumnOf(f),
				Op:    qb.OpEq,
				Right: qb.Column{Alias: alias, Name: name},
			})
		} else {
			stmt.Set = append(stmt.Set, qb.Assignment{
				Column: f.Column,
				Value:  qb.Column{Alias: alias, Name: name},
			})
		}
	}

	block := newRowBlock(rows, len(fields))

	for i := range rows {
		for j, f := range fields {
			block.put(i, j, f, value(i, f, j < len(model.Keys)).Interface())
		}

		values.Rows[i] = block.cellsOf(i)
	}

	return stmt
}

// stampUpdate sets the UpdatedAt of a row about to be updated. One the application
// set is kept, but a zero one is stamped: it is what a struct decoded from a
// request body holds, put in place of a loaded entity, not a time anyone chose
// (#152).
func (u *unit) stampUpdate(n *node) {
	updated := n.model.Updated
	if updated == nil || !n.writesInto() {
		return
	}

	set := slices.Contains(n.changed, updated)

	if entity := n.entity; !set || updated.Value(entity).IsZero() {
		n.replacing(updated)
		setTime(updated, entity, u.s.settings.timestamp())

		if !set {
			n.changed = append(n.changed, updated)
		}
	}
}

func (u *unit) update(ctx context.Context, to exec.Executor, n *node) error {
	match, err := n.keyMatch()
	if err != nil {
		return err
	}

	if n.model.ReadOnly {
		return fmt.Errorf("%w: %s", ErrReadOnly, n.model.Type.Name())
	}

	// The checks read the version and the times before they are moved on.
	u.check(n, &match)
	u.stampUpdate(n)
	u.bumpVersion(n)

	w := rowWrite{match: match, set: n.changed, values: make([]any, len(n.changed))}

	for i, f := range n.changed {
		w.values[i] = n.param(f).Value
	}

	// An untracked copy with no version does not know the stored one, so the
	// database moves it on, and holders of a loaded copy still see a conflict.
	v := n.model.Version
	w.bump = v != nil && n.entry == nil && !slices.Contains(n.changed, v)

	if err := u.writeRow(ctx, to, n, &w); err != nil {
		return err
	}

	if back := filledOnWrite(n); len(back) > 0 {
		if err := u.readBack(ctx, to, n, match.byKey().where(false), back); err != nil {
			return err
		}
	}

	u.wroteVersion(n)

	return nil
}

// filledOnWrite returns the fields of n the database fills on every write,
// generated columns and those a trigger keeps, if the unit may write into its
// entity. For an entity written whole they include those the row keeps and the
// entity does not hold, as one built from a request body has no CreatedAt.
func filledOnWrite(n *node) []*meta.Field {
	if !n.writesInto() {
		return nil
	}

	var out []*meta.Field

	for _, f := range n.model.Fields {
		if f.ReadOnly && !f.Computed && !f.WriteOnly || n.keeps(f) {
			out = append(out, f)
		}
	}

	return out
}

// keeps reports whether a whole write of n leaves f as the row has it, and n's
// entity does not hold that value.
func (n *node) keeps(f *meta.Field) bool {
	return n.whole() && !f.WriteOnly && !f.Computed &&
		(f == n.model.Created || f == n.model.Version || f.Immutable) &&
		namesNothing(f.Value(n.entity))
}

// readBack reads back what the database filled in an update, as an insert
// does, so that the entity and its snapshot hold what the row does. A column a
// trigger keeps stayed at the loaded value, and as a token it failed the next
// save with a conflict no one else caused (#156). The row is read by its key
// after the write, in the same transaction, rather than returned by the UPDATE:
// SQLite's RETURNING leaves out what triggers change, and SQL Server refuses
// OUTPUT on a table with a trigger.
func (u *unit) readBack(
	ctx context.Context,
	to exec.Executor,
	n *node,
	byKey []qb.Cond,
	back []*meta.Field,
) error {
	columns := make([]qb.Selected, len(back))

	for i, f := range back {
		columns[i] = qb.Selected{Value: qb.Column{Name: f.Column}}
	}

	rows, err := u.s.queryOn(ctx, to, &qb.Select{
		Columns: columns,
		From:    qb.Source{Table: n.model.Table},
		Where:   byKey,
	})
	if err != nil {
		return err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}

		return n.conflict()
	}

	dest := make([]any, len(back))

	for i, f := range back {
		n.replacing(f)
		dest[i] = f.Dest(n.entity)
	}

	if err := rows.Scan(dest...); err != nil {
		return err
	}

	for _, f := range back {
		f.InUTC(n.entity)
	}

	return rows.Close()
}

// owns reports whether the unit may write into n's entity: the entry's own, or a
// private copy of its row.
func (n *node) owns() bool { return n.entry != nil && (n.entity == n.entry.Entity || n.scratch) }

// writesInto reports whether an update may stamp n's entity: one it owns, or an
// untracked one the application put into a loaded relation, which is written as
// the application gave it.
func (n *node) writesInto() bool { return n.owns() || n.entry == nil }

// untrackedVersion returns the version an untracked entity carries, if any. A
// zero version is one built from a key alone, with nothing to check.
func (n *node) untrackedVersion() (reflect.Value, bool) {
	v := n.model.Version
	if v == nil || n.entry != nil || v.Value(n.entity).IsZero() {
		return reflect.Value{}, false
	}

	return v.Value(n.entity), true
}

// check adds to m that the row still holds the values this entity loaded.
// The version is the one the application set in the entity, if it changed it,
// and otherwise the one an earlier write of this unit gave the row, if any, as
// when another instance of the row was saved first.
func (u *unit) check(n *node, m *rowMatch) {
	if n.whole() && n.entry == nil {
		u.checkCarried(n, m)

		return
	}

	// An untracked copy is checked against the version it carries, as Upsert
	// checks one.
	if version, ok := n.untrackedVersion(); ok {
		if written, ok := u.versions[n.row()]; ok {
			version = written
		}

		m.checks = []*meta.Field{n.model.Version}
		m.values = append(m.values, version.Interface())

		return
	}

	if n.entry == nil || !n.entry.HasOriginal() {
		return
	}

	m.checks = n.model.Tokens()

	for _, f := range m.checks {
		original := n.entry.OriginalValue(f)
		value := original.Interface()

		if f == n.model.Version {
			// The version is ant's to move on, so one the application changed is
			// the version it says it saw, as when a handler copies the one its
			// client sent into a loaded entity, and is checked as given (#143).
			if current := f.Value(n.entity); current.Int() != original.Int() {
				value = current.Interface()
			} else if written, ok := u.versions[n.row()]; ok {
				value = written.Interface()
			}
		}

		if isNull(value) {
			value = nil
		} else {
			value = n.bound(f, value)
		}

		m.values = append(m.values, value)
	}
}

// checkCarried adds to m that the row still holds the version and the tokens an
// untracked entity written whole carries, as when it was loaded without tracking. A
// zero one is not known, and nothing is checked. Nor is a token the application
// writes itself: the entity may hold its new value, and the old one is gone.
func (u *unit) checkCarried(n *node, m *rowMatch) {
	model := n.model

	for _, f := range model.Tokens() {
		value := f.Value(n.entity)
		if value.IsZero() || f != model.Version && f != model.Updated && !f.ReadOnly {
			continue
		}

		if written, ok := u.versions[n.row()]; ok && f == model.Version {
			value = written
		}

		m.checks = append(m.checks, f)
		m.values = append(m.values, n.bound(f, value.Interface()))
	}
}

// bumpVersion moves the version field on, restoring it if the unit fails. It
// starts from the version an earlier write of this unit gave the row, if any,
// as when two instances of one row are both saved.
func (u *unit) bumpVersion(n *node) {
	v := n.model.Version
	if _, untracked := n.untrackedVersion(); v == nil || !n.owns() && !untracked {
		return
	}

	n.replacing(v)

	value := v.Value(n.entity)

	if written, ok := u.versions[n.row()]; ok {
		value.Set(written)
	}

	value.SetInt(value.Int() + 1)

	if !slices.Contains(n.changed, v) {
		n.changed = append(n.changed, v)
	}
}

// row returns the identity of n's row, by the key it was loaded with.
func (n *node) row() rowID {
	var key any

	if n.entry != nil && n.entry.HasOriginal() {
		key, _ = n.entry.OriginalKey()
	} else {
		key, _ = n.model.KeyOf(n.entity)
	}

	return rowID{n.model, key}
}

// wroteVersion records the version n's row holds after n's write, for another
// instance of the row written later in the unit.
func (u *unit) wroteVersion(n *node) {
	v := n.model.Version
	if _, untracked := n.untrackedVersion(); v != nil && (n.owns() || untracked) {
		if u.versions == nil {
			u.versions = map[rowID]reflect.Value{}
		}

		u.versions[n.row()] = copyOf(v, n.entity)
	}
}

func (u *unit) delete(ctx context.Context, to exec.Executor, n *node) error {
	match, err := n.keyMatch()
	if err != nil {
		return err
	}

	if n.model.ReadOnly {
		return fmt.Errorf("%w: %s", ErrReadOnly, n.model.Type.Name())
	}

	u.check(n, &match)

	w := rowWrite{match: match, remove: n.model.SoftDelete == nil}

	if soft := n.model.SoftDelete; soft != nil {
		now := u.s.settings.timestamp()

		// A soft delete is an update: it moves the version on, so a stale copy
		// cannot save into the deleted row.
		w.set = []*meta.Field{soft}
		w.values = []any{meta.DeletedAt{Null: sql.Null[time.Time]{V: now, Valid: true}}}
		w.bump = n.model.Version != nil

		if updated := n.model.Updated; updated != nil && updated != soft {
			w.set = append(w.set, updated)
			w.values = append(w.values, timeValue(updated, now).Interface())
		}
	}

	return u.writeRow(ctx, to, n, &w)
}

// writeRow runs a write that must affect exactly one row.
func (u *unit) writeRow(ctx context.Context, to exec.Executor, n *node, w *rowWrite) error {
	text, args, err := u.writeSQL(ctx, w)
	if err != nil {
		return err
	}

	u.s.wrote(ctx)

	result, err := to.ExecContext(u.s.withTable(ctx, n.model.Table), text, args...)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if affected == 0 {
		// MySQL counts the rows an UPDATE changed, not the rows it matched, so a
		// write of the values a row already holds reports zero. Ask whether the
		// row is still there by the same conditions the write carried: the
		// version or token included, so a stale copy stays a conflict. Only an
		// UPDATE can match a row and change nothing; a DELETE that matched
		// nothing means the row is gone.
		if !w.remove && u.s.countsChangedRows() {
			found, err := u.matchesOne(ctx, to, n.model, w.match.where(true))
			if err != nil {
				return err
			}

			if found {
				return nil
			}
		}

		if n.whole() {
			return u.missed(ctx, to, n, w.match)
		}

		return n.conflict()
	}

	return nil
}

// missed returns the error of a whole write that matched no row: a conflict if the
// row is there and holds another version, and otherwise ErrNotFound. The entity may
// never have been loaded, so a row that is not there is not one that went away.
func (u *unit) missed(ctx context.Context, to exec.Executor, n *node, m rowMatch) error {
	if len(m.checks) > 0 {
		found, err := u.matchesOne(ctx, to, n.model, m.byKey().where(true))
		if err != nil {
			return err
		}

		if found {
			return n.conflict()
		}
	}

	return notFoundRow(n.model, n.entity)
}

// present returns ErrNotFound if the row of n, which has no field to write, is not
// there.
func (u *unit) present(ctx context.Context, to exec.Executor, n *node) error {
	match, err := n.keyMatch()
	if err != nil {
		return err
	}

	found, err := u.matchesOne(ctx, to, n.model, match.where(true))
	if err != nil || found {
		return err
	}

	return notFoundRow(n.model, n.entity)
}

// countsChangedRows reports whether the dialect counts changed rows rather than
// matched ones.
func (s *state) countsChangedRows() bool {
	d, ok := s.dialect.(dialect.ChangedRowsOnly)

	return ok && d.CountsChangedRows()
}

// matchesOne reports whether one row satisfies where.
//
// In a transaction the read locks the row. MySQL at REPEATABLE READ answers a
// plain read from the transaction's snapshot, which may predate the commit that
// took the row away; a locking read sees the row as it is now, so the answer
// matches what the write itself saw. Locking for update rather than share, as
// FirstOrNew does: the caller holds the row next, and upgrading a share lock
// deadlocks against another transaction doing the same.
func (u *unit) matchesOne(
	ctx context.Context,
	to exec.Executor,
	model *meta.Model,
	where []qb.Cond,
) (bool, error) {
	one := 1
	stmt := &qb.Select{
		Columns: []qb.Selected{{Value: qb.Column{Name: model.Keys[0].Column}}},
		From:    qb.Source{Table: model.Table},
		Where:   where,
		Limit:   &one,
	}

	// The lock belongs to a transaction: there it makes the read a current one,
	// so it sees the row as the write did rather than from the transaction's
	// snapshot. Outside one every statement is its own transaction and sees the
	// newest rows anyway, so a lock would only be held for the length of this
	// read. That leaves a window there between the write and this read in which
	// another transaction can delete the row and put one back with the same key;
	// a model with a version or a timestamp is not open to it, since its
	// conditions name that value and a new row would not carry it.
	if u.inTx && dialect.Supports(u.s.dialect, dialect.RowLocks) {
		stmt.Lock = &qb.Lock{Mode: "UPDATE"}
	}

	rows, err := u.s.queryOn(ctx, to, stmt)
	if err != nil {
		return false, err
	}

	defer rows.Close()

	return rows.Next(), rows.Err()
}

// commit brings the tracker up to date after a successful write. Rows that left
// go first, because a new entity may have taken over a removed one's address.
func (u *unit) commit(ctx context.Context) {
	tracker := u.s.tracker

	var undo []track.Change

	for _, n := range u.order {
		switch entry := n.entry; {
		case entry == nil:
		case n.remove:
			undo = append(undo, tracker.Deleted(entry))
		case n.entity != entry.Entity:
			undo = append(undo, tracker.Forget(entry))
		}
	}

	for _, n := range u.order {
		wrote := n.insert || len(n.changed) > 0

		entry := n.entry

		switch {
		case n.remove || entry != nil && n.entity != entry.Entity:
		case entry != nil && wrote:
			undo = append(undo, tracker.Saved(entry, track.Unchanged, u.undoing(n)))
			entry.Stored(n.written)

			if n.insert {
				tracker.Rekey(entry)
			}
		case entry == nil && wrote && u.s.settings.tracking && len(n.model.Keys) > 0:
			undo = append(undo, tracker.Added(n.model, n.entity, u.undoing(n)))

			added := tracker.Get(n.entity)
			if added != nil {
				added.Stored(n.written)
			}

			// Its relations are remembered below, as a loaded entity's are. A copy of a
			// row moved to another parent still points to the one it left, which the
			// next save would take for a change.
			if added != nil {
				n.entry = added
			}
		case entry == nil && (!wrote || !u.s.settings.tracking):
			// No entry carries the undo, but a transaction that rolls back still has to
			// take back the values the write filled in, or the touch of a child.
			if restore := u.undoing(n); restore != nil {
				undo = append(undo, track.Restore(func() { restore(n.entity) }))
			}
		}
	}

	for _, n := range u.order {
		// A whole write leaves relations alone, so what changed in them is still to
		// be saved.
		if !n.remove && !n.whole() && n.entry != nil {
			if change := u.remember(n); !change.IsZero() {
				undo = append(undo, change)
			}
		}
	}

	for _, t := range u.touched {
		undo = append(undo, t.entry.Wrote(t.field, t.value))
	}

	u.s.record(ctx, undo...)
}

// remember records what a node's relations hold now: those the tracker saw
// loaded, those of an entity a save inserted with its relations, which it knows
// in full, as EF Core does, also the ones that were empty then, and each pointer
// to a parent that is set, so that clearing it later unlinks. A pointer the
// tracker knew that is empty now is remembered empty, so that setting it again
// and clearing it is seen too.
func (u *unit) remember(n *node) track.Change {
	entry := n.entry
	oldMembers, oldParents := entry.Members, entry.Parents

	if n.insert && n.walked {
		entry.Complete = true
	}

	// Made when the first relation is remembered: most entities hold none.
	var (
		members map[*meta.Relation]map[any]*track.Entry
		parents track.Parents
	)

	for _, r := range n.model.Relations {
		if r.Pivot != nil && r.Pivot.ReadOnly {
			continue
		}

		link, err := linkFor(r)
		if err != nil {
			continue
		}

		if r.Kind == meta.One {
			_, known := oldParents.Of(r)
			if !known && (!n.walked || r.Empty(n.entity)) {
				continue
			}

			// One a hook put there, whose key is that of n, can be new: the next save
			// looks for its row.
			if !known && !link.BelongsTo && link.Foreign.Primary && !u.follows(r, n.entity) {
				continue
			}

			var key any

			for _, entity := range r.Related(n.entity) {
				key, _ = link.Target.KeyOf(entity)

				parent := u.nodes[entity]
				if link.BelongsTo && (parent != nil && parent.remove ||
					parent == nil && n.pointsToRemoved(r, entity)) {
					key = removedParent{entity}
				}
			}

			parents = parents.With(r, key)

			continue
		}

		// An inserted entity's empty relation is left out, which costs nothing,
		// as Complete says it is known all the same.
		if _, known := oldMembers[r]; !known && (!entry.Complete || r.Empty(n.entity)) {
			// Which rows it lacks is not known, and those it holds are elements all
			// the same, which move with the slice.
			for _, entity := range r.Related(n.entity) {
				u.s.tracker.Member(entity)
			}

			continue
		}

		current := map[any]*track.Entry{}

		for _, entity := range r.Related(n.entity) {
			if key, ok := link.Target.KeyOf(entity); ok {
				current[key] = u.s.tracker.Member(entity)
			}
		}

		if members == nil {
			members = make(map[*meta.Relation]map[any]*track.Entry, len(oldMembers))
		}

		members[r] = current
	}

	// An entity that held no relation and holds none now has nothing to
	// remember, and nothing a rollback would put back, unless an earlier write
	// to its relations is still open, which this one must be settled after.
	if members == nil && parents == nil && len(oldMembers) == 0 && len(oldParents) == 0 &&
		!entry.Unsettled() {
		return track.Change{}
	}

	if members == nil {
		members = map[*meta.Relation]map[any]*track.Entry{}
	}

	return entry.SetLinks(members, parents)
}

// follows reports whether the unit has a node for what the has-one r of entity holds.
func (u *unit) follows(r *meta.Relation, entity unsafe.Pointer) bool {
	return !slices.ContainsFunc(r.Related(entity), func(related unsafe.Pointer) bool {
		return u.nodes[related] == nil
	})
}

// SaveChanges writes every change to tracked entities in one transaction:
// inserts and updates with parents first, then deletes with children first. It
// updates only the columns that changed. If anything fails, nothing is saved
// and the tracker keeps its pending changes, so the call can be retried. With
// WithoutAutoTx, what was written before the failure stays saved, and only the
// rest is pending. On a context with tracking off, such as the one Open
// returns, it returns ErrNoTracking: use a Session.
//
// On MySQL and MariaDB a save that takes one statement can still be written after
// ctx ended and SaveChanges returned its error: the driver only closes the
// connection, and the server finishes the statement (#686). Save in a Tx, or open
// with WithRollbackOnCancel, where a second write by a retry would do harm.
func (c *Context) SaveChanges(ctx context.Context) error {
	s := c.state

	switch {
	case s == nil:
		return ErrNotOpen
	case !s.settings.tracking:
		return ErrNoTracking
	}

	// Given a ctx bound to a transaction on its pool, the save is part of it
	// (#146).
	s = s.joined(ctx)

	ctx, release, err := s.claim(ctx, true)
	if err != nil {
		return err
	}

	defer release()

	s.saving.Lock()
	defer s.saving.Unlock()

	attempts := max(s.settings.retry.Attempts, 1)

	if s.tx != nil {
		attempts = 1 // the transaction around this decides
	}

	alone, resumed := false, false

	for attempt := 1; ; attempt++ {
		u := newUnit(s)
		u.alone, u.resumed = alone, resumed

		if err := u.collect(); err != nil {
			u.failed(ctx, false)

			return err
		}

		err := u.run(ctx)

		// This run was undone as any failed save is. The next one is not a retry of
		// it but the same save in other statements, so it counts as no attempt.
		if resumed = u.clashed(err); resumed {
			alone = true
			attempt--

			continue
		}

		if err == nil || attempt >= attempts || !IsRetryable(err) {
			return err
		}

		// The failure is what the caller needs to see, with the reason the
		// retries stopped, as Tx reports it.
		if waited := backoff(ctx, attempt); waited != nil {
			return errors.Join(err, waited)
		}
	}
}
