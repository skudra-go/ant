package track

import (
	"database/sql/driver"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/skudra-go/ant/internal/meta"
)

type stringSet struct {
	items map[string]bool
}

func newStringSet(values ...string) stringSet {
	m := make(map[string]bool, len(values))

	for _, v := range values {
		m[v] = true
	}

	return stringSet{items: m}
}

func (s *stringSet) Add(v string) {
	if s.items == nil {
		s.items = make(map[string]bool)
	}

	s.items[v] = true
}

func (s stringSet) Value() (driver.Value, error) {
	keys := make([]string, 0, len(s.items))

	for k, ok := range s.items {
		if ok {
			keys = append(keys, k)
		}
	}

	slices.Sort(keys)

	return strings.Join(keys, ","), nil
}

func (s *stringSet) Scan(src any) error {
	var text string

	switch v := src.(type) {
	case nil:
		s.items = nil

		return nil
	case string:
		text = v
	case []byte:
		text = string(v)
	default:
		return fmt.Errorf("unexpected type %T", src)
	}

	if text == "" {
		s.items = nil

		return nil
	}

	parts := strings.Split(text, ",")
	s.items = make(map[string]bool, len(parts))

	for _, part := range parts {
		s.items[part] = true
	}

	return nil
}

type bigAmount struct {
	n big.Int
}

func (b *bigAmount) AddInt(delta int64) {
	b.n.Add(&b.n, big.NewInt(delta))
}

func (b bigAmount) Value() (driver.Value, error) {
	return b.n.String(), nil
}

func (b *bigAmount) Scan(src any) error {
	var text string

	switch v := src.(type) {
	case string:
		text = v
	case []byte:
		text = string(v)
	default:
		return fmt.Errorf("unexpected type %T", src)
	}

	if _, ok := b.n.SetString(text, 10); !ok {
		return fmt.Errorf("invalid big integer %q", text)
	}

	return nil
}

func TestOpaqueValuerChangesTracked(t *testing.T) {
	type post struct {
		ID      int64
		Tags    stringSet
		OptTags *stringSet
		Amount  bigAmount
		OptAmt  *bigAmount
	}

	m := meta.Of[post]()

	if !meta.Opaque(reflect.TypeFor[stringSet]()) ||
		!meta.Indirect(reflect.TypeFor[stringSet]()) {
		t.Fatal("stringSet must be recognized as an opaque Valuer with indirect state")
	}

	if !meta.Opaque(reflect.TypeFor[bigAmount]()) ||
		!meta.Indirect(reflect.TypeFor[bigAmount]()) {
		t.Fatal("bigAmount must be recognized as an opaque Valuer with indirect state")
	}

	optTags := newStringSet("x")
	optAmt := &bigAmount{}
	optAmt.AddInt(10)

	p := &post{
		ID:      1,
		Tags:    newStringSet("a"),
		OptTags: &optTags,
		OptAmt:  optAmt,
	}
	p.Amount.AddInt(5)

	tr := New()
	tr.Load(m, unsafe.Pointer(p))

	e := tr.Get(unsafe.Pointer(p))
	if e.Dirty() {
		t.Fatalf("freshly loaded entity reported dirty: %v", changed(e))
	}

	// Mutating unexported map and big.Int fields in place must be detected for
	// both value and pointer columns, and the snapshot must keep original values.
	p.Tags.Add("b")
	p.OptTags.Add("y")
	p.Amount.AddInt(2)
	p.OptAmt.AddInt(3)

	if !e.Dirty() {
		t.Fatal("in-place mutation of opaque Valuer fields was not detected")
	}

	want := []string{"Tags", "OptTags", "Amount", "OptAmt"}
	if got := changed(e); !slices.Equal(got, want) {
		t.Fatalf("changed = %v, want %v", got, want)
	}

	orig := (*post)(e.Scratch())

	if v, _ := orig.Tags.Value(); v != "a" {
		t.Fatalf("snapshot Tags = %v, want a", v)
	}

	if v, _ := orig.OptTags.Value(); v != "x" {
		t.Fatalf("snapshot OptTags = %v, want x", v)
	}

	if v, _ := orig.Amount.Value(); v != "5" {
		t.Fatalf("snapshot Amount = %v, want 5", v)
	}

	if v, _ := orig.OptAmt.Value(); v != "10" {
		t.Fatalf("snapshot OptAmt = %v, want 10", v)
	}

	// Refreshing after save resets change tracking cleanly, including empty sets.
	e.Refresh()

	if e.Dirty() {
		t.Fatalf("entity remained dirty after refresh: %v", changed(e))
	}

	empty := &post{ID: 2, Tags: newStringSet()}
	tr.Load(m, unsafe.Pointer(empty))

	if tr.Get(unsafe.Pointer(empty)).Dirty() {
		t.Fatal("empty non-nil stringSet falsely reported dirty against scanned nil map")
	}

	// Pending batch loading must also snapshot an independent copy before mutation.
	tr2 := New()
	p2 := &post{ID: 3, Tags: newStringSet("k")}
	p2.Amount.AddInt(7)

	tr2.LoadAll(m, []unsafe.Pointer{unsafe.Pointer(p2)})

	p2.Tags.Add("m")
	p2.Amount.AddInt(1)

	e2 := tr2.Get(unsafe.Pointer(p2))
	if got := changed(e2); !slices.Equal(got, []string{"Tags", "Amount"}) {
		t.Fatalf("LoadAll changed = %v, want [Tags Amount]", got)
	}
}

// sealed stores something else each time it is asked, as a value encrypted with
// a random nonce does.
type sealed struct{ parts []string }

var seals int

func (s sealed) Value() (driver.Value, error) {
	seals++

	return fmt.Sprintf("%d:%s", seals, strings.Join(s.parts, ",")), nil
}

func (s *sealed) Scan(src any) error {
	_, text, _ := strings.Cut(src.(string), ":")
	s.parts = strings.Split(text, ",")

	return nil
}

// An entity nothing changed stays unchanged whatever its values store, or each
// save would write its row again and move its version.
func TestUntouchedOpaqueValuesAreUnchanged(t *testing.T) {
	type doc struct {
		ID     int64
		Sealed sealed
		Pair   [2]*sealed
	}

	m := meta.Of[doc]()

	for name, d := range map[string]*doc{
		"scanned as it was": {ID: 1, Sealed: sealed{parts: []string{"a", "b"}}},
		// It scans into one empty part, so neither its fields nor what it stores
		// say that nothing changed.
		"scanned into something else": {ID: 2},
	} {
		tr := New()
		tr.Load(m, unsafe.Pointer(d))

		if e := tr.Get(unsafe.Pointer(d)); e.Dirty() {
			t.Errorf("%s: changed = %v, want none", name, changed(e))
		}
	}

	d := &doc{ID: 3, Sealed: sealed{parts: []string{"a", "b"}}}
	d.Pair[1] = &sealed{parts: []string{"c"}}

	tr := New()
	tr.Load(m, unsafe.Pointer(d))

	d.Sealed.parts[0] = "x"
	d.Pair[1].parts[0] = "y"

	if got := changed(tr.Get(unsafe.Pointer(d))); !slices.Equal(got, []string{"Sealed", "Pair"}) {
		t.Errorf("changed = %v, want [Sealed Pair]", got)
	}
}

// textOnly scans a string and no bytes, though it stores bytes.
type textOnly struct{ words []string }

func (w textOnly) Value() (driver.Value, error) { return []byte(strings.Join(w.words, " ")), nil }

func (w *textOnly) Scan(src any) error {
	text, ok := src.(string)
	if !ok {
		return fmt.Errorf("unexpected type %T", src)
	}

	w.words = strings.Fields(text)

	return nil
}

// boxed holds a value with hidden state in an exported field, as ant.JSON does,
// and in a map, whose elements have no address.
type boxed struct {
	ID    int64
	Words textOnly
	ByKey map[string]stringSet
}

func TestOpaqueValuesInsideOthers(t *testing.T) {
	m := meta.Of[boxed]()

	b := &boxed{
		ID:    1,
		Words: textOnly{words: []string{"a", "b"}},
		ByKey: map[string]stringSet{"k": newStringSet("x")},
	}

	tr := New()
	tr.Load(m, unsafe.Pointer(b))

	e := tr.Get(unsafe.Pointer(b))
	if e.Dirty() {
		t.Fatalf("changed = %v, want none", changed(e))
	}

	b.Words.words[0] = "z"
	b.ByKey["k"].items["y"] = true

	if got := changed(e); !slices.Equal(got, []string{"Words", "ByKey"}) {
		t.Errorf("changed = %v, want [Words ByKey]", got)
	}
}
