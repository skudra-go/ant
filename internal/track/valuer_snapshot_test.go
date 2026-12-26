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

	if !meta.ValuerOpaque(reflect.TypeFor[stringSet]()) ||
		!meta.Indirect(reflect.TypeFor[stringSet]()) {
		t.Fatal("stringSet must be recognized as an opaque Valuer with indirect state")
	}

	if !meta.ValuerOpaque(reflect.TypeFor[bigAmount]()) ||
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
