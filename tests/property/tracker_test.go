package property

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// The models. A Code is unique and never changes, so the model of the database
// can name a row before the database has given it a key.
type (
	Owner struct {
		ID     int64
		Code   string `ant:"unique"`
		Name   string
		Score  int
		Items  []Item
		Notes  []Note
		Labels []Label
	}

	Item struct {
		ID      int64
		OwnerID int64
		Code    string `ant:"unique"`
		Title   string
		Done    bool
		Version int `ant:"version"`
	}

	// A Note outlives its owner, and is unlinked where an item is deleted. Its
	// time, and the item's version, are written by ant, and a rollback puts back
	// what was there.
	Note struct {
		ID        int64
		OwnerID   *int64
		Code      string `ant:"unique"`
		Text      string
		UpdatedAt time.Time
	}

	Label struct {
		ID   int64
		Code string `ant:"unique"`
	}

	TrackerDB struct {
		ant.Context
		Owners ant.Table[Owner]
		Items  ant.Table[Item]
		Notes  ant.Table[Note]
		Labels ant.Table[Label]
	}
)

func (Owner) Configure(b *ant.ModelBuilder[Owner]) {
	b.HasMany(&Owners.Items).ForeignKey(&Items.OwnerID).OnDelete(ant.Cascade)
	b.HasMany(&Owners.Notes).ForeignKey(&Notes.OwnerID).OnDelete(ant.SetNull)
	b.ManyToMany(&Owners.Labels).Through("owner_labels")
}

var (
	Owners = ant.Fields[Owner]()
	Items  = ant.Fields[Item]()
	Notes  = ant.Fields[Note]()
	Labels = ant.Fields[Label]()
)

// labelCount is how many labels there are to link. They are never changed.
const labelCount = 3

// op is what a step does.
type op string

const (
	addOwner    op = "addOwner"    // A items with it
	editOwner   op = "editOwner"   // owner A gets score B
	removeOwner op = "removeOwner" // owner A
	addItem     op = "addItem"     // to owner A
	editItem    op = "editItem"    // item B of owner A
	removeItem  op = "removeItem"  // item B out of owner A's slice
	markItem    op = "markItem"    // ant.Remove of item B, then out of the slice
	moveItem    op = "moveItem"    // item B of owner A to owner C
	shuffle     op = "shuffle"     // owner A's items move in memory
	addNote     op = "addNote"     // to owner A
	editNote    op = "editNote"    // note B of owner A
	removeNote  op = "removeNote"  // note B out of owner A's slice
	moveNote    op = "moveNote"    // note B of owner A to owner C
	link        op = "link"        // owner A to label B
	unlink      op = "unlink"      // owner A from its label B
	save        op = "save"
	broken      op = "broken" // a save whose statement A fails, and then a save
	load        op = "load"   // a new session, which reads everything
	reread      op = "reread" // the owners again, in the same session
	commit      op = "commit" // Body in a transaction, or a savepoint inside one
	rollback    op = "rollback"
	retry       op = "retry" // Body, a failure that is retried, and Body again
)

// step is one step. A, B and C pick what it works on, counted round.
type step struct {
	Op      op
	A, B, C int
	Body    []step
}

func (s step) String() string {
	var b strings.Builder

	fmt.Fprintf(&b, "{Op: %s", s.Op)

	for _, n := range []struct {
		name  string
		value int
	}{{"A", s.A}, {"B", s.B}, {"C", s.C}} {
		if n.value != 0 {
			fmt.Fprintf(&b, ", %s: %d", n.name, n.value)
		}
	}

	if len(s.Body) > 0 {
		fmt.Fprintf(&b, ", Body: []step{%s}", listed(s.Body))
	}

	return b.String() + "}"
}

func listed(steps []step) string {
	out := make([]string, len(steps))

	for i, s := range steps {
		out[i] = s.String()
	}

	return strings.Join(out, ", ")
}

// goTest writes steps as a test to paste into this file.
func goTest(steps []step) string {
	var b strings.Builder

	b.WriteString("func TestTrackerRegression(t *testing.T) {\n\treplay(t, []step{\n")

	for _, s := range steps {
		fmt.Fprintf(&b, "\t\t%s,\n", s)
	}

	return b.String() + "\t})\n}\n"
}

// randomSteps returns n steps, those in a transaction not counted.
func randomSteps(r *rand.Rand, n, depth int) []step {
	weights := []struct {
		op     op
		weight int
	}{
		{addOwner, 5},
		{editOwner, 6},
		{removeOwner, 2},
		{addItem, 8},
		{editItem, 6},
		{removeItem, 5},
		{markItem, 4},
		{moveItem, 6},
		{shuffle, 3},
		{addNote, 6},
		{editNote, 4},
		{removeNote, 4},
		{moveNote, 4},
		{link, 6},
		{unlink, 4},
		{save, 10},
		{broken, 4},
		{reread, 2},
		{commit, 2},
		{rollback, 4},
		{load, 2},
		{retry, 1},
	}

	total := 0

	for _, w := range weights {
		total += w.weight
	}

	out := make([]step, 0, n)

	for len(out) < n {
		at := r.IntN(total)
		s := step{A: r.IntN(12), B: r.IntN(12), C: r.IntN(12)}

		for _, w := range weights {
			if at < w.weight {
				s.Op = w.op

				break
			}

			at -= w.weight
		}

		switch s.Op {
		case addOwner:
			s.A %= 3
		case commit, rollback:
			if depth == 3 {
				continue
			}

			s = step{Op: s.Op, Body: randomSteps(r, 1+r.IntN(6), depth+1)}
		case load, retry:
			// A session of a transaction's own is another unit of work, and only
			// a whole transaction can be retried.
			if depth > 0 {
				continue
			}

			if s.Op == retry {
				s = step{Op: retry, Body: retried(r)}
			}
		}

		out = append(out, s)
	}

	return out
}

// retried returns steps for a transaction that runs twice. ant puts back what an
// attempt changed in the entities themselves, and not what it moved within their
// slices, so these change no slice in place (decision 233).
func retried(r *rand.Rand) []step {
	var out []step

	for range 1 + r.IntN(4) {
		s := step{A: r.IntN(12), B: r.IntN(12)}
		s.Op = []op{editOwner, addItem, addNote, addOwner, save, link}[r.IntN(6)]

		if s.Op == addOwner {
			s.A %= 3
		}

		out = append(out, s)
	}

	return append(out, step{Op: save})
}

// world is what the tables hold, by code.
type world struct {
	owners map[string]ownerRow
	items  map[string]itemRow
	notes  map[string]noteRow
	links  map[string]bool // "owner label"
}

type ownerRow struct {
	name  string
	score int
}

type itemRow struct {
	owner, title string
	done         bool
}

type noteRow struct {
	owner, text string // the owner is empty for a note without one
}

func emptyWorld() world {
	return world{
		map[string]ownerRow{},
		map[string]itemRow{},
		map[string]noteRow{},
		map[string]bool{},
	}
}

func (w world) clone() world {
	return world{
		maps.Clone(w.owners),
		maps.Clone(w.items),
		maps.Clone(w.notes),
		maps.Clone(w.links),
	}
}

// drop takes an owner out, with what goes with its row. Its notes that stored
// holds stay without it, and those never saved go.
func (w world) drop(owner string, stored world) {
	for code, n := range w.notes {
		if n.owner == owner {
			w.leave(code, stored)
		}
	}

	delete(w.owners, owner)
	maps.DeleteFunc(w.items, func(_ string, i itemRow) bool { return i.owner == owner })
	maps.DeleteFunc(w.links, func(l string, _ bool) bool { return strings.HasPrefix(l, owner+" ") })
}

// leave takes a note from its owner.
func (w world) leave(note string, stored world) {
	if _, saved := stored.notes[note]; saved {
		w.notes[note] = noteRow{text: w.notes[note].text}
	} else {
		delete(w.notes, note)
	}
}

func (w world) String() string {
	var out []string

	for code, o := range w.owners {
		out = append(out, fmt.Sprintf("%s name=%s score=%d", code, o.name, o.score))
	}

	for code, i := range w.items {
		out = append(out, fmt.Sprintf("%s in %s title=%s done=%t", code, i.owner, i.title, i.done))
	}

	for code, n := range w.notes {
		out = append(out, fmt.Sprintf("%s of %q text=%s", code, n.owner, n.text))
	}

	for l := range w.links {
		out = append(out, "link "+l)
	}

	slices.Sort(out)

	return strings.Join(out, "\n")
}

// counter counts the statements sent while it is on, and breaks one.
type counter struct {
	breaker

	on   bool
	sent []string
}

func (c *counter) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	ctx, err := c.breaker.Before(ctx, s)
	if err != nil {
		return ctx, err
	}

	if c.on {
		c.sent = append(c.sent, s.SQL)
	}

	return ctx, nil
}

// walker runs steps, and keeps beside them what they should come to: stored is
// what the database holds now, as the current transaction sees it, and wanted
// what it holds after the next save.
type walker struct {
	ctx     context.Context
	db      *TrackerDB // the session, or the transaction begun on it
	session *TrackerDB
	root    *TrackerDB
	count   *counter
	owners  []*Owner // those the session tracks and that are not removed
	labels  []Label
	stored  world
	wanted  world
	outside world // what was stored when the transaction began
	made    int
	failure error
	taken   map[string]bool // notes taken out of a slice, whose memory is gone
}

var (
	errOnPurpose = errors.New("rolled back on purpose")
	errStopped   = errors.New("a step failed")
)

// again is an error Attempts retries, as a serialization failure is.
type again struct{}

func (again) Error() string    { return "serialization failure" }
func (again) SQLState() string { return "40001" }

func (w *walker) run(steps []step) error {
	for _, s := range steps {
		if err := w.step(s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}

		if err := w.compare(); err != nil {
			return fmt.Errorf("after %s: %w", s, err)
		}
	}

	return nil
}

func (w *walker) code(kind string) string {
	w.made++

	return fmt.Sprintf("%s%d", kind, w.made)
}

func (w *walker) newItem(owner string) Item {
	i := Item{Code: w.code("item"), Title: "new", Done: w.made%2 == 0}
	w.wanted.items[i.Code] = itemRow{owner, i.Title, i.Done}

	return i
}

func (w *walker) step(s step) error {
	switch s.Op {
	case save:
		return w.save()
	case broken:
		return w.broken(s.A)
	case load:
		return w.load()
	case reread:
		return w.reread()
	case commit, rollback, retry:
		return w.transact(s)
	case addOwner:
		o := &Owner{Code: w.code("owner"), Name: "new", Score: s.B}
		w.wanted.owners[o.Code] = ownerRow{o.Name, o.Score}

		for range s.A {
			o.Items = append(o.Items, w.newItem(o.Code))
		}

		w.owners = append(w.owners, o)

		return ant.Add(w.ctx, w.db, o)
	}

	if len(w.owners) == 0 {
		return nil
	}

	at := s.A % len(w.owners)
	o := w.owners[at]

	switch s.Op {
	case editOwner:
		w.made++
		o.Name, o.Score = fmt.Sprintf("edit%d", w.made), s.B
		w.wanted.owners[o.Code] = ownerRow{o.Name, o.Score}
	case removeOwner:
		if w.holdsOnlyEdit(o) {
			return nil
		}

		w.owners = slices.Delete(slices.Clone(w.owners), at, at+1)
		w.wanted.drop(o.Code, w.stored)

		return ant.Remove(w.ctx, w.db, o)
	case addItem:
		o.Items = append(o.Items, w.newItem(o.Code))
	case shuffle:
		slices.Reverse(o.Items)

		if s.B%2 == 0 {
			o.Items = slices.Clone(o.Items)
		}
	case link:
		label := w.labels[s.B%len(w.labels)]
		if key := o.Code + " " + label.Code; !w.wanted.links[key] {
			o.Labels = append(o.Labels, label)
			w.wanted.links[key] = true
		}
	case unlink:
		if len(o.Labels) > 0 {
			i := s.B % len(o.Labels)
			delete(w.wanted.links, o.Code+" "+o.Labels[i].Code)
			o.Labels = slices.Delete(o.Labels, i, i+1)
		}
	case addNote:
		n := Note{Code: w.code("note"), Text: "new"}
		o.Notes = append(o.Notes, n)
		w.wanted.notes[n.Code] = noteRow{o.Code, n.Text}
	case editNote, removeNote, moveNote:
		if len(o.Notes) > 0 {
			w.note(s, o, s.B%len(o.Notes))
		}
	case editItem, removeItem, moveItem:
		if len(o.Items) > 0 {
			w.item(s, o, s.B%len(o.Items))
		}
	case markItem:
		if len(o.Items) == 0 {
			return nil
		}

		// A row that was never saved can't be deleted.
		i := s.B % len(o.Items)
		if _, saved := w.stored.items[o.Items[i].Code]; !saved {
			return nil
		}

		if err := ant.Remove(w.ctx, w.db, &o.Items[i]); err != nil {
			return err
		}

		w.item(step{Op: removeItem}, o, i)
	}

	return nil
}

// holdsOnlyEdit reports whether an owner never saved holds a stored note with an edit
// not saved yet. Removing such an owner cancels its insert and forgets it, and with it
// the edit, which no memory ant still reads holds (decision 93).
func (w *walker) holdsOnlyEdit(o *Owner) bool {
	if _, saved := w.stored.owners[o.Code]; saved {
		return false
	}

	return slices.ContainsFunc(o.Notes, func(n Note) bool {
		row, saved := w.stored.notes[n.Code]

		return saved && row.text != n.Text
	})
}

func (w *walker) item(s step, o *Owner, i int) {
	item := &o.Items[i]

	switch s.Op {
	case editItem:
		w.made++
		item.Title, item.Done = fmt.Sprintf("edit%d", w.made), !item.Done
		w.wanted.items[item.Code] = itemRow{o.Code, item.Title, item.Done}
	case removeItem:
		delete(w.wanted.items, item.Code)

		o.Items = slices.Delete(o.Items, i, i+1)
	case moveItem:
		to := w.owners[s.C%len(w.owners)]
		if to == o {
			return
		}

		moved := *item
		o.Items = slices.Delete(o.Items, i, i+1)
		moved.OwnerID = to.ID
		to.Items = append(to.Items, moved)
		w.wanted.items[moved.Code] = itemRow{to.Code, moved.Title, moved.Done}
	}
}

func (w *walker) note(s step, o *Owner, i int) {
	note := &o.Notes[i]

	switch s.Op {
	case editNote:
		w.made++
		note.Text = fmt.Sprintf("edit%d", w.made)
		w.wanted.notes[note.Code] = noteRow{o.Code, note.Text}
	case removeNote:
		// slices.Delete overwrites the note, so an edit not saved yet goes unseen.
		if row, saved := w.stored.notes[note.Code]; saved && row.text != note.Text {
			return
		}

		// Nor does an edit the transaction saved, once a rollback makes it one
		// again: it is written only if memory the note was in before holds it.
		if row, saved := w.outside.notes[note.Code]; w.db != w.session && saved &&
			row.text != note.Text {
			return
		}

		w.taken[note.Code] = true
		w.wanted.leave(note.Code, w.stored)

		o.Notes = slices.Delete(o.Notes, i, i+1)
	case moveNote:
		// The key is left to ant, which knows it from the slices.
		to := w.owners[s.C%len(w.owners)]
		if to == o {
			return
		}

		// The rollback of a transaction can forget the new owner, and with it an
		// edit, unless memory the note was in before still holds it. An edit the
		// transaction saved is one again then.
		if row, saved := w.outside.notes[note.Code]; w.db != w.session && saved &&
			row.text != note.Text {
			return
		}

		moved := *note
		o.Notes = slices.Delete(o.Notes, i, i+1)
		to.Notes = append(to.Notes, moved)
		w.wanted.notes[moved.Code] = noteRow{to.Code, moved.Text}
	}
}

// broken makes a save fail at one of its statements. The save must say so and store
// nothing, and forget nothing, so that the next one writes it all.
func (w *walker) broken(at int) error {
	w.count.breaker = breaker{left: at%8 + 1}
	err := w.db.SaveChanges(w.ctx)
	broke := w.count.broke
	w.count.breaker = breaker{}

	switch {
	case broke == "" && err != nil:
		return err
	case broke == "": // had fewer statements
		w.stored = w.wanted.clone()

		return w.save()
	case !errors.Is(err, errBroken):
		return fmt.Errorf(
			"a save with a failure of %q gives %w",
			broke,
			errors.Join(err, errMissing),
		)
	}

	if err := w.compare(); err != nil {
		return fmt.Errorf("after a failure of %q: %w", broke, err)
	}

	if err := w.save(); err != nil {
		return fmt.Errorf("after a failure of %q: %w", broke, err)
	}

	return nil
}

// save saves, and then once more, which must send nothing.
func (w *walker) save() error {
	if err := w.db.SaveChanges(w.ctx); err != nil {
		return err
	}

	w.stored = w.wanted.clone()
	w.count.on, w.count.sent = true, nil
	err := w.db.SaveChanges(w.ctx)
	w.count.on = false

	if err == nil && len(w.count.sent) > 0 {
		err = fmt.Errorf("a save with nothing to write sent %q", w.count.sent)
	}

	return err
}

// load goes on in a new session, which leaves behind what was not saved.
func (w *walker) load() error {
	w.db = ant.Session(w.root, ant.WithTracking(true))
	w.session = w.db
	w.wanted = w.stored.clone()
	clear(w.taken)

	var err error

	w.owners, err = w.db.Owners.Include(&Owners.Items).
		Include(&Owners.Notes).
		Include(&Owners.Labels).
		OrderBy(&Owners.ID).
		All(w.ctx)

	return err
}

// reread reads the owners into the same session, which must give back the ones it
// tracks, with their edits.
func (w *walker) reread() error {
	got, err := w.db.Owners.OrderBy(&Owners.ID).All(w.ctx)
	if err != nil {
		return err
	}

	for _, o := range got {
		i := slices.IndexFunc(w.owners, func(held *Owner) bool { return held.Code == o.Code })
		if i >= 0 && w.owners[i] != o {
			return fmt.Errorf("a second read gave another instance of %s", o.Code)
		}
	}

	return nil
}

func (w *walker) transact(s step) error {
	session, before := w.db, slices.Clone(w.owners)
	stored, wanted := w.stored.clone(), w.wanted.clone()
	runs := 0

	var options []ant.TxOption

	if s.Op == retry {
		options = append(options, ant.Attempts(2))
	}

	w.outside = stored

	err := session.Tx(
		w.ctx,
		func(tx *TrackerDB) error {
			runs++

			if runs > 1 {
				w.owners = slices.Clone(before)
				w.stored, w.wanted = stored.clone(), wanted.clone()
			}

			w.db = tx

			if err := w.run(s.Body); err != nil {
				w.failure = cmp.Or(w.failure, err)

				return errStopped
			}

			switch {
			case s.Op == rollback:
				return errOnPurpose
			case s.Op == retry && runs == 1:
				return again{}
			}

			return nil
		},
		options...,
	)

	w.db = session

	switch {
	case w.failure != nil:
		return w.failure
	case s.Op != rollback:
		return err
	case !errors.Is(err, errOnPurpose):
		return fmt.Errorf("a transaction rolled back on purpose returned %w", err)
	}

	// The rows are back. What was tracked before keeps its changes, pending
	// again, and what the transaction began to track is forgotten (decision 121).
	w.stored = stored

	// A note first saved in the transaction and taken out since has no row.
	maps.DeleteFunc(w.wanted.notes, func(code string, n noteRow) bool {
		_, saved := stored.notes[code]

		return n.owner == "" && !saved
	})

	w.owners = slices.DeleteFunc(w.owners, func(o *Owner) bool {
		if slices.Contains(before, o) {
			return false
		}

		for code, n := range w.wanted.notes {
			if n.owner == o.Code {
				w.taken[code] = true
			}
		}

		w.wanted.drop(o.Code, w.stored)

		return true
	})

	// The memory of a note taken out, or moved to an owner now forgotten, is gone
	// with its edits.
	for code, n := range w.wanted.notes {
		if n.owner == "" && w.taken[code] {
			w.wanted.notes[code] = noteRow{text: stored.notes[code].text}
		}
	}

	return nil
}

// compare reads the tables past the tracker, in the transaction if there is one.
func (w *walker) compare() error {
	got := emptyWorld()

	owners, err := w.db.Owners.NoTracking().
		Include(&Owners.Items).
		Include(&Owners.Labels).
		All(w.ctx)
	if err != nil {
		return err
	}

	notes, err := w.db.Notes.NoTracking().All(w.ctx)
	if err != nil {
		return err
	}

	codes := map[int64]string{}

	for _, o := range owners {
		codes[o.ID] = o.Code
		got.owners[o.Code] = ownerRow{o.Name, o.Score}

		for _, i := range o.Items {
			got.items[i.Code] = itemRow{o.Code, i.Title, i.Done}
		}

		for _, l := range o.Labels {
			got.links[o.Code+" "+l.Code] = true
		}
	}

	for _, n := range notes {
		row := noteRow{text: n.Text}

		if n.OwnerID != nil {
			row.owner = codes[*n.OwnerID]
		}

		got.notes[n.Code] = row
	}

	if have, want := got.String(), w.stored.String(); have != want {
		return fmt.Errorf("the database holds\n%s\nand should hold\n%s", have, want)
	}

	return nil
}

// walk runs steps on empty tables.
func walk(ctx context.Context, root *TrackerDB, count *counter, steps []step) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()

	for _, table := range []string{"owner_labels", "items", "notes", "owners"} {
		if _, err := root.DB().ExecContext(ctx, "DELETE FROM "+table); err != nil {
			return err
		}
	}

	w := &walker{
		ctx:    ctx,
		root:   root,
		count:  count,
		stored: emptyWorld(),
		taken:  map[string]bool{},
	}

	labels, err := root.Labels.NoTracking().OrderBy(&Labels.ID).All(ctx)
	if err != nil {
		return err
	}

	for _, l := range labels {
		w.labels = append(w.labels, *l)
	}

	if err := w.load(); err != nil {
		return err
	}

	// A last save writes what a rollback left pending.
	return w.run(append(slices.Clone(steps), step{Op: save}))
}

func openTracker(t *testing.T, target testdb.Target) (*TrackerDB, *counter) {
	t.Helper()

	count := &counter{}

	db, err := ant.Open[TrackerDB](
		t.Context(),
		target.Dialect,
		target.DSN,
		ant.WithInterceptor(count),
	)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { db.Close() })

	if err := db.EnsureCreated(t.Context()); err != nil {
		t.Fatal(err)
	}

	for i := range labelCount {
		if err := db.Labels.Insert(
			t.Context(),
			&Label{Code: fmt.Sprintf("label%d", i)},
		); err != nil {
			t.Fatal(err)
		}
	}

	return db, count
}

// replay runs the steps a failure was cut down to.
func replay(t *testing.T, steps []step) {
	t.Helper()

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, count := openTracker(t, target)

		if err := walk(t.Context(), db, count, steps); err != nil {
			t.Fatal(err)
		}
	})
}

// The database must hold exactly what the steps say, after each of them, and a
// save with nothing to write must send nothing.
func TestTrackerMatchesAModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		db, count := openTracker(t, target)

		for _, seed := range seeds(t, 40) {
			steps := randomSteps(rand.New(rand.NewPCG(seed, 1)), 30, 0)

			err := walk(t.Context(), db, count, steps)
			if err == nil {
				continue
			}

			steps, err = shrink(steps, err, simplerStep, func(steps []step) error {
				return walk(t.Context(), db, count, steps)
			})

			t.Fatalf("seed %d: %v\n\nThe same failure as a test:\n\n%s", seed, err, goTest(steps))
		}
	})
}

// simplerStep returns what can stand in for a step: for a transaction, its body
// without it, and itself with a shorter one.
func simplerStep(s step) [][]step {
	if len(s.Body) == 0 {
		return nil
	}

	out := [][]step{s.Body}

	for i := range s.Body {
		shorter := s
		shorter.Body = slices.Delete(slices.Clone(s.Body), i, i+1)
		out = append(out, []step{shorter})

		for _, inner := range simplerStep(s.Body[i]) {
			other := s
			other.Body = slices.Replace(slices.Clone(s.Body), i, i+1, inner...)
			out = append(out, []step{other})
		}
	}

	return out
}
