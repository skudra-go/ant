package track

import (
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
)

// A statement of its own gave a column of the row a value: the entity has it, unless the
// application changed the field, and a rollback takes it back from both.
func TestWrote(t *testing.T) {
	m := meta.Of[row]()
	at := m.Fields[slices.IndexFunc(m.Fields, func(f *meta.Field) bool { return f.Short == "At" })]

	before := fresh().At
	touched, edited := before.Add(time.Hour), before.Add(2*time.Hour)

	for _, test := range []struct {
		name   string
		edit   func(r *row)
		wants  time.Time
		undone time.Time
	}{
		{"untouched", func(*row) {}, touched, before},
		{"edited before", func(r *row) { r.At = edited }, edited, edited},
	} {
		t.Run(test.name, func(t *testing.T) {
			tr, r := New(), fresh()
			e := tr.Track(m, unsafe.Pointer(r), Unchanged)
			test.edit(r)

			undo := e.Wrote(at, at.Value(unsafe.Pointer(&row{At: touched})))

			if !r.At.Equal(test.wants) {
				t.Errorf("At is %s, want %s", r.At, test.wants)
			}

			if stored := e.OriginalValue(at).Interface().(time.Time); !stored.Equal(touched) {
				t.Errorf("the stored value is %s, want %s", stored, touched)
			}

			undo.Undo()

			if !r.At.Equal(test.undone) {
				t.Errorf("At is %s after the rollback, want %s", r.At, test.undone)
			}

			if stored := e.OriginalValue(at).Interface().(time.Time); !stored.Equal(before) {
				t.Errorf("the stored value is %s after the rollback, want %s", stored, before)
			}
		})
	}
}

// A row that a relation was loaded with, untracked, is known until the application lets
// go of it, and again once it is loaded again.
func TestUntracked(t *testing.T) {
	m := meta.Of[row]()
	tr, parent := New(), fresh()
	e := tr.Track(m, unsafe.Pointer(parent), Unchanged)
	r := &meta.Relation{Kind: meta.Many}
	child := &row{ID: 2}

	known := func() bool {
		values, ok := tr.Untracked(e, r, m, int64(2))

		return ok && len(values) == 1 && values[0] == int64(2)
	}

	hold := func() { tr.HoldUntracked(e, r, m, []unsafe.Pointer{unsafe.Pointer(child)}) }

	if known() {
		t.Error("known before it was loaded")
	}

	hold()

	if members := e.Members[r]; !known() || len(members) != 1 || members[int64(2)] != nil {
		t.Errorf("not held after the load, with members %v", members)
	}

	if !tr.LoadedPartly(m, unsafe.Pointer(child)) || tr.LoadedPartly(m, unsafe.Pointer(parent)) {
		t.Error("the row loaded without being tracked is not told from the tracked one")
	}

	child.ID = 3

	if tr.LoadedPartly(m, unsafe.Pointer(child)) {
		t.Error("another row in the memory of one loaded partly is taken for it")
	}

	child.ID = 2

	tr.Remove(m, unsafe.Pointer(child))

	if known() {
		t.Error("held after it was detached")
	}

	hold()

	if !known() {
		t.Error("not held after it was loaded again")
	}

	tr.LetGo(m, int64(2))

	if known() {
		t.Error("held after it was let go of")
	}

	hold()
	tr.Clear()

	if known() {
		t.Error("held after the tracker was cleared")
	}
}
