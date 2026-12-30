package track

import (
	"math"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"
	"unsafe"
	"weak"

	"github.com/skudra-go/ant/internal/meta"
)

type mother struct {
	ID       int64
	Name     string
	Born     time.Time
	Seen     *time.Time
	Tags     []string
	Children []child
}

type child struct {
	ID       string
	Age      int
	Born     time.Time
	MotherID int64
	Mother   *mother
}

// eager returns a tracker that makes every entry at once, as one does that has
// to report them.
func eager() *Tracker {
	t := New()
	t.OnTrack = func(*Entry) {}

	return t
}

func mothers(n int, key func(i int) int64) []mother {
	out := make([]mother, n)

	for i := range out {
		out[i] = mother{
			ID:   key(i),
			Name: "a",
			Born: time.Date(2000, 1, 1, 0, 0, i, 7, time.UTC),
			Seen: new(time.Date(2020, 1, 1, 0, 0, i, 0, time.UTC)),
			Tags: []string{"t"},
		}
	}

	return out
}

func addresses[T any](values []T) []unsafe.Pointer {
	out := make([]unsafe.Pointer, len(values))

	for i := range values {
		out[i] = unsafe.Pointer(&values[i])
	}

	return out
}

func rising(i int) int64 { return int64(i + 1) }

// childrenOf returns the relation Children, configured as pointing back.
var childrenOf = sync.OnceValue(func() *meta.Relation {
	r := meta.Of[mother]().Relations[0]
	r.Inverse = meta.Of[child]().Relations[0]

	return r
})

// give puts children into each of parents, as a load of the relation does, and
// tracks them in each of trackers, by LoadRelated or, where that declines, one by
// one.
func give(parents []mother, each func(i int) int, trackers ...*Tracker) {
	r, target := childrenOf(), meta.Of[child]()
	loaded := make([][]child, len(parents))

	for i := range parents {
		for j := range each(i) {
			loaded[i] = append(loaded[i], child{
				ID:       string(rune('a'+j)) + time.Duration(parents[i].ID).String(),
				Born:     time.Date(2010, 1, 1, 0, 0, j, 0, time.UTC),
				MotherID: parents[i].ID,
				Mother:   &parents[i],
			})
		}

		parents[i].Children = loaded[i]

		if loaded[i] == nil {
			parents[i].Children = []child{}
		}
	}

	lists := make([]Slice, len(loaded))

	for i, l := range loaded {
		lists[i] = SliceAt(unsafe.Pointer(unsafe.SliceData(l)), len(l))
	}

	for _, t := range trackers {
		if t.LoadRelated(r, target, addresses(parents), lists) {
			continue
		}

		for i := range parents {
			members := map[any]*Entry{}

			for j := range parents[i].Children {
				e := t.Copy(target, unsafe.Pointer(&parents[i].Children[j]))
				members[parents[i].Children[j].ID] = e
			}

			if e := t.Get(unsafe.Pointer(&parents[i])); e != nil {
				e.SetMembers(r, members)
			}
		}
	}
}

// sameTrackers fails unless both hold the same entries, in every respect a
// caller can see. It makes the entries of both.
func sameTrackers(t *testing.T, got, want *Tracker) {
	t.Helper()

	a, b := got.Entries(), want.Entries()
	if len(a) != len(b) {
		t.Fatalf("%d entries, want %d", len(a), len(b))
	}

	if got.Mark() != want.Mark() {
		t.Fatalf("counted %d, want %d", got.Mark(), want.Mark())
	}

	for i, e := range a {
		w := b[i]

		if e.Model != w.Model || e.Entity != w.Entity || e.State != w.State || e.seq != w.seq ||
			e.key != w.key || e.keyed != w.keyed || e.element != w.element || e.gone != w.gone {
			t.Fatalf("entry %d = %+v, want %+v", i, e, w)
		}

		if x, y := e.Scratch(), w.Scratch(); (x == nil) != (y == nil) || x != nil &&
			!reflect.DeepEqual(
				reflect.NewAt(e.Model.Type, x).Interface(),
				reflect.NewAt(e.Model.Type, y).Interface(),
			) {
			t.Fatalf("entry %d has another snapshot", i)
		}

		if !slices.Equal(changed(e), changed(w)) || e.KeyChanged() != w.KeyChanged() {
			t.Fatalf("entry %d changed %v, want %v", i, changed(e), changed(w))
		}

		if len(e.Members) != len(w.Members) {
			t.Fatalf("entry %d has %d loaded relations, want %d", i, len(e.Members), len(w.Members))
		}

		for r, members := range w.Members {
			if len(e.Members[r]) != len(members) {
				t.Fatalf("entry %d has %d members, want %d", i, len(e.Members[r]), len(members))
			}

			for key, member := range members {
				if m := e.Members[r][key]; m == nil || m.Entity != member.Entity ||
					got.Get(m.Entity) != m &&
						want.Get(member.Entity) == member {
					t.Fatalf("entry %d has another member %v", i, key)
				}
			}
		}

		if e.keyed {
			x, y := got.Find(e.Model, e.key.value()), want.Find(e.Model, e.key.value())
			if (x == nil) != (y == nil) || x != nil && x.Entity != y.Entity {
				t.Fatalf("entry %d: another instance is the first of its row", i)
			}
		}
	}
}

// touched reports whether a save would find anything to look at in the entries
// of t, which makes them.
func touched(t *Tracker) bool {
	r := childrenOf()

	for _, e := range t.Entries() {
		if e.State != Unchanged || e.Dirty() || e.KeyChanged() {
			return true
		}

		if e.Model != r.Owner {
			continue
		}

		m := (*mother)(e.Entity)
		if len(m.Children) != len(e.Members[r]) {
			return true
		}

		for i := range m.Children {
			if member := e.Members[r][m.Children[i].ID]; member == nil ||
				member.Entity != unsafe.Pointer(&m.Children[i]) {
				return true
			}
		}
	}

	return false
}

// Whatever is done to a tracker, and to what it loaded, entries made when they
// are asked for are the ones that would have been made at the load.
func TestPostponedEntriesMatchEagerOnes(t *testing.T) {
	m := meta.Of[mother]()
	postponed, clean := 0, 0

	for seed := range uint64(1500) {
		r := rand.New(rand.NewPCG(seed, 1))
		lazy, now := New(), eager()

		var (
			loads [][]mother
			marks []uint64
			undo  [][2]Change
			next  int64
		)

		both := func(f func(*Tracker)) {
			f(lazy)
			f(now)
		}

		pick := func() *mother {
			rows := loads[r.IntN(len(loads))]

			return &rows[r.IntN(len(rows))]
		}

		load := func() {
			n := 1 + r.IntN(30)
			from := next

			if r.IntN(4) == 0 {
				from = max(0, next-int64(n)/2) // some of them known
			}

			next = max(next, from+int64(n))
			order := r.Perm(n)

			rows := mothers(n, func(i int) int64 {
				switch seed % 3 {
				case 0:
					return from + int64(i) + 1
				case 1:
					return from + int64(n-i)
				}

				return from + int64(order[i]) + 1
			})

			if r.IntN(6) == 0 {
				rows[r.IntN(n)].ID = rows[0].ID // the same row twice, mostly
			}

			switch r.IntN(8) {
			case 0:
				rows[r.IntN(n)].Born = time.Date(1500, 1, 1, 0, 0, 0, 0, time.UTC)
			case 1:
				rows[r.IntN(n)].Born = rows[0].Born.In(time.FixedZone("x", 3600))
			case 2:
				rows[r.IntN(n)].Born = time.Time{}
			}

			a, b := addresses(rows), addresses(rows)
			lazy.LoadAll(m, a)
			now.LoadAll(m, b)

			if !slices.Equal(a, b) {
				t.Fatalf("seed %d: another instance was given", seed)
			}

			if len(lazy.pending) > 0 {
				postponed++
			}

			if r.IntN(2) == 0 && slices.Equal(a, addresses(rows)) {
				give(rows, func(int) int { return r.IntN(4) }, lazy, now)
			}

			loads = append(loads, rows)
		}

		load()

		for range r.IntN(8) {
			switch r.IntN(14) {
			case 0, 1, 2:
				load()
			case 3:
				pick().Name = "b"
			case 4:
				pick().Tags[0] = "changed in place"
			case 5:
				p := pick()
				p.Born = p.Born.In(time.Local) // no change
			case 6:
				// A row's memory takes the next one's.
				rows := loads[r.IntN(len(loads))]
				copy(rows, rows[1:])
			case 7:
				if p := pick(); len(p.Children) > 0 {
					switch r.IntN(3) {
					case 0:
						p.Children = append(p.Children, child{ID: "new"})
					case 1:
						p.Children = slices.Delete(p.Children, 0, 1)
					default:
						p.Children[0].Age++
					}
				}
			case 8:
				marks = append(marks, lazy.Mark())
			case 9:
				if len(marks) > 0 {
					from, to := marks[0], lazy.Mark()
					marks = marks[1:]

					both(func(tr *Tracker) { tr.ForgetBetween(from, to) })
				}
			case 10:
				p := unsafe.Pointer(pick())
				state := []State{Deleted, Modified, Added}[r.IntN(3)]

				both(func(tr *Tracker) { tr.Track(m, p, state) })
			case 11:
				id := pick().ID

				undo = append(undo, [2]Change{lazy.ForgetRow(m, id), now.ForgetRow(m, id)})
			case 12:
				if len(undo) > 0 {
					undo[0][0].Undo()
					undo[0][1].Undo()

					undo = undo[1:]
				}
			case 13:
				id := pick().ID

				both(func(tr *Tracker) { tr.Swept(m) })

				a, b := lazy.Current(m, id), now.Current(m, id)
				if (a == nil) != (b == nil) {
					t.Fatalf("seed %d: Current differs after a bulk delete", seed)
				}
			}
		}

		// A save that is told there is nothing to look at must be told right.
		if len(lazy.pending) > 0 && lazy.Clean() {
			clean++

			if touched(now) {
				t.Fatalf("seed %d: Clean overlooked a change", seed)
			}
		}

		sameTrackers(t, lazy, now)

		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}

	if postponed < 500 || clean < 80 {
		t.Errorf(
			"%d loads were postponed and %d were clean: the test proves little",
			postponed,
			clean,
		)
	}
}

func TestCleanSeesEveryChange(t *testing.T) {
	when := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

	for name, c := range map[string]struct {
		change func(rows []mother)
		clean  bool
	}{
		"nothing":          {func([]mother) {}, true},
		"a field":          {func(rows []mother) { rows[3].Name = "b" }, false},
		"the last row":     {func(rows []mother) { rows[9].Name = "b" }, false},
		"a field set back": {func(rows []mother) { rows[3].Name = "b"; rows[3].Name = "a" }, true},
		"a time":           {func(rows []mother) { rows[3].Born = when }, false},
		"a nanosecond":     {func(rows []mother) { rows[3].Born = rows[3].Born.Add(1) }, false},
		"the zero time":    {func(rows []mother) { rows[3].Born = time.Time{} }, false},
		"a time's zone": {
			func(rows []mother) {
				rows[3].Born = rows[3].Born.In(time.FixedZone("x", 60))
			},
			true,
		},
		"through a pointer":  {func(rows []mother) { *rows[3].Seen = when }, false},
		"an element of tags": {func(rows []mother) { rows[3].Tags[0] = "u" }, false},
		"a key":              {func(rows []mother) { rows[3].ID = 99 }, false},
		"rows swapped": {
			func(rows []mother) {
				rows[3], rows[4] = rows[4], rows[3]
			},
			false,
		},
		"a child":       {func(rows []mother) { rows[3].Children[0].Age = 7 }, false},
		"a child's key": {func(rows []mother) { rows[3].Children[0].MotherID = 1 }, false},
		"a child's mother": {
			func(rows []mother) {
				rows[3].Children[0].Mother = &rows[4]
			},
			false,
		},
		"a child added": {
			func(rows []mother) {
				rows[3].Children = append(rows[3].Children, child{})
			},
			false,
		},
		"a child taken out": {
			func(rows []mother) {
				rows[3].Children = rows[3].Children[1:]
			},
			false,
		},
		"the last taken out": {
			func(rows []mother) {
				rows[3].Children = rows[3].Children[:1]
			},
			false,
		},
		"all taken out": {func(rows []mother) { rows[3].Children = nil }, false},
		"children swapped": {
			func(rows []mother) {
				rows[3].Children, rows[4].Children = rows[4].Children, rows[3].Children
			},
			false,
		},
		"a first child": {func(rows []mother) { rows[0].Children = []child{{}} }, false},
		"empty to nil":  {func(rows []mother) { rows[0].Children = nil }, true},
		"another slice's rows": {
			func(rows []mother) {
				rows[3].Children = slices.Clone(rows[3].Children)
			},
			false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows := mothers(10, rising)
			tr := New()

			tr.LoadAll(meta.Of[mother](), addresses(rows))
			give(rows, func(i int) int { return min(i, 2) }, tr)

			if len(tr.pending) != 2 {
				t.Fatalf("%d loads postponed, want both", len(tr.pending))
			}

			c.change(rows)

			if got := tr.Clean(); got != c.clean {
				t.Errorf("Clean = %v, want %v", got, c.clean)
			}

			if len(tr.pending) != 2 {
				t.Error("Clean made the entries")
			}
		})
	}
}

// What a batch cannot hold is tracked at once.
func TestWhatIsNotPostponed(t *testing.T) {
	m := meta.Of[mother]()

	for name, c := range map[string]struct {
		rows func() []unsafe.Pointer
		want bool
	}{
		"enough rows": {func() []unsafe.Pointer { return addresses(mothers(8, rising)) }, true},
		"few rows":    {func() []unsafe.Pointer { return addresses(mothers(7, rising)) }, false},
		"a row twice": {
			func() []unsafe.Pointer {
				return addresses(mothers(9, func(i int) int64 { return int64(i%8) + 1 }))
			},
			false,
		},
		"rows in any order": {
			func() []unsafe.Pointer {
				return addresses(mothers(9, func(i int) int64 { return int64(i*7%9) + 1 }))
			},
			true,
		},
		"rows apart": {
			func() []unsafe.Pointer {
				var out []unsafe.Pointer

				for i := range 100 {
					out = append(out, unsafe.Pointer(&mothers(2, func(int) int64 {
						return int64(i) + 1
					})[0]))
				}

				return out
			},
			true,
		},
		"a time too early": {
			func() []unsafe.Pointer {
				rows := mothers(9, rising)
				rows[8].Born = time.Date(1600, 1, 1, 0, 0, 0, 0, time.UTC)

				return addresses(rows)
			},
			false,
		},
		"two zones": {
			func() []unsafe.Pointer {
				rows := mothers(9, rising)
				rows[8].Born = rows[8].Born.In(time.FixedZone("x", 60))

				return addresses(rows)
			},
			false,
		},
		"a monotonic reading": {
			func() []unsafe.Pointer {
				rows := mothers(9, rising)
				rows[8].Born = time.Now()

				return addresses(rows)
			},
			false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			tr, now := New(), eager()
			rows := c.rows()

			tr.LoadAll(m, slices.Clone(rows))
			now.LoadAll(m, slices.Clone(rows))

			if got := len(tr.pending) > 0; got != c.want {
				t.Errorf("postponed = %v, want %v", got, c.want)
			}

			sameTrackers(t, tr, now)
		})
	}
}

// A row with a NULL key has no entry, wherever it is among the others (#702).
func TestRowsWithANilKeyAreNotPostponed(t *testing.T) {
	type stray struct {
		ID   *int64
		Name string
	}

	m := meta.Of[stray]()

	for _, at := range []int{0, 3, 7} {
		rows := make([]stray, 8)
		entities := make([]unsafe.Pointer, len(rows))

		for i := range rows {
			if i != at {
				rows[i].ID = new(int64(i + 1))
			}

			entities[i] = unsafe.Pointer(&rows[i])
		}

		if New().postpone(m, entities) {
			t.Errorf("the rows are postponed with a nil key at %d", at)
		}
	}
}

// snug fills the memory allocated for it, so that two of them allocated apart can
// lie next to each other as the elements of a slice do.
type snug struct{ ID, A, B, C, D, E, F, G int64 }

// The tracker keeps every row it holds alive, also one it has made no entry for.
func TestPostponedRowsStayAlive(t *testing.T) {
	const n = 1000

	tr := New()
	held := make([]weak.Pointer[snug], n)

	func() {
		rows := make([]unsafe.Pointer, n)

		for i := range rows {
			row := &snug{ID: int64(i) + 1}
			rows[i], held[i] = unsafe.Pointer(row), weak.Make(row)
		}

		tr.LoadAll(meta.Of[snug](), rows)
	}()

	if len(tr.pending) != 1 {
		t.Fatal("the load was not put off")
	}

	runtime.GC()
	runtime.GC()

	for i := range held {
		if held[i].Value() == nil {
			t.Fatalf("row %d was collected", i)
		}
	}

	runtime.KeepAlive(tr)
}

func TestPackedTimes(t *testing.T) {
	east := time.FixedZone("east", 7200)

	for _, at := range []time.Time{
		{},
		time.Time{}.In(east),
		time.Unix(0, 0),
		time.Unix(0, -1).UTC(),
		time.Date(1700, 1, 1, 0, 0, 0, 1, time.UTC),
		time.Date(2262, 1, 1, 0, 0, 0, 999999999, east),
	} {
		n, ok := packTime(at)
		if !ok {
			t.Errorf("%v does not fit", at)
		}

		if got := unpackTime(n, at.Location()); got != at {
			t.Errorf("unpacked %#v, want %#v", got, at)
		}
	}

	for _, at := range []time.Time{
		time.Unix(math.MaxInt64/int64(time.Second), 0),
		time.Unix(math.MinInt64/int64(time.Second), 0),
		time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC),
		time.Date(1, 1, 1, 0, 0, 0, 1, time.UTC),
		time.Now(),
	} {
		if _, ok := packTime(at); ok {
			t.Errorf("%v was packed", at)
		}
	}
}
