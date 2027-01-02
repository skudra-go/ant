package secure

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestRoundTripAndRotation(t *testing.T) {
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	if err := SetKeys("old", map[string][]byte{"old": oldKey}); err != nil {
		t.Fatal(err)
	}

	stored, err := New("secret").Value()
	if err != nil {
		t.Fatal(err)
	}

	text := stored.(string)
	if strings.Contains(text, "secret") {
		t.Fatal("plain text in the output")
	}

	again, _ := New("secret").Value()
	if again == stored {
		t.Fatal("the same value encrypted the same way twice")
	}

	if err := SetKeys("new", map[string][]byte{"old": oldKey, "new": newKey}); err != nil {
		t.Fatal(err)
	}

	var read Value[string]
	if err := read.Scan(text); err != nil || read.V != "secret" {
		t.Fatalf("after rotation: %q, %v", read.V, err)
	}

	if !NeedsRotation(text) {
		t.Fatal("old value not flagged")
	}

	fresh, _ := read.Value()
	if NeedsRotation(fresh.(string)) {
		t.Fatal("a new write used the old key")
	}

	if err := SetKeys("new", map[string][]byte{"new": newKey}); err != nil {
		t.Fatal(err)
	}

	if err := read.Scan(text); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown key: %v", err)
	}
}

func TestTamperedValueFails(t *testing.T) {
	if err := SetKeys("k", map[string][]byte{"k": bytes.Repeat([]byte{3}, 32)}); err != nil {
		t.Fatal(err)
	}

	stored, _ := New(42).Value()
	text := stored.(string)
	tampered := text[:len(text)-2] + "AA"

	var read Value[int]
	if tampered != text && read.Scan(tampered) == nil {
		t.Fatal("tampering was not detected")
	}

	if err := read.Scan(nil); err != nil || read.V != 0 {
		t.Fatalf("NULL: %d, %v", read.V, err)
	}
}

func TestValueDoesNotLeak(t *testing.T) {
	v := New("secret")
	p := struct{ SSN Value[string] }{SSN: v}

	text, err := json.Marshal(p)
	if err != nil || strings.Contains(string(text), "secret") {
		t.Fatalf("JSON: %s, %v", text, err)
	}

	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d"} {
		if out := fmt.Sprintf(verb, v); strings.Contains(out, "secret") {
			t.Fatalf("%s on Value leaked: %s", verb, out)
		}

		if out := fmt.Sprintf(verb, p); strings.Contains(out, "secret") {
			t.Fatalf("%s on struct leaked: %s", verb, out)
		}
	}

	if got := fmt.Sprintf("%#v", v); got != "[encrypted]" {
		t.Fatalf("%%#v on Value = %q, want [encrypted]", got)
	}
}

func TestSetKeysRejectsBadInput(t *testing.T) {
	good := bytes.Repeat([]byte{1}, 32)

	if SetKeys("a", map[string][]byte{"a": []byte("short")}) == nil {
		t.Fatal("short key accepted")
	}

	if SetKeys("a:b", map[string][]byte{"a:b": good}) == nil {
		t.Fatal("colon accepted")
	}

	if SetKeys("missing", map[string][]byte{"a": good}) == nil {
		t.Fatal("missing active key accepted")
	}
}

// Values written and read while SetKeys rotates the active key always use one
// call's keys: every value is sealed with a key it can be opened with. Run it
// with -race.
func TestRotationUnderConcurrency(t *testing.T) {
	keys := map[string][]byte{
		"a": bytes.Repeat([]byte{1}, 32),
		"b": bytes.Repeat([]byte{2}, 32),
	}

	if err := SetKeys("a", keys); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})

	var rotator sync.WaitGroup

	rotator.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}

			if err := SetKeys([]string{"a", "b"}[i%2], keys); err != nil {
				t.Error(err)

				return
			}
		}
	})

	var workers sync.WaitGroup

	for w := range 8 {
		workers.Go(func() {
			for i := range 200 {
				want := fmt.Sprint(w, "-", i)

				stored, err := New(want).Value()
				if err != nil {
					t.Error(err)

					return
				}

				var read Value[string]
				if err := read.Scan(stored); err != nil || read.V != want {
					t.Errorf("read %q, %v, want %q", read.V, err, want)

					return
				}

				_ = NeedsRotation(stored.(string))
			}
		})
	}

	workers.Wait()
	close(stop)
	rotator.Wait()
}

// A model with a secure field decodes from JSON: a plain value sets it, and the
// "[encrypted]" its own output holds leaves it as it was, so a model sent back
// as it was received keeps its value.
func TestValueDecodesFromJSON(t *testing.T) {
	type Doc struct {
		ID  int64
		SSN Value[string]
		PIN Value[int]
	}

	var doc Doc
	if err := json.Unmarshal([]byte(`{"ID":1,"SSN":"123-45-6789","PIN":42}`), &doc); err != nil {
		t.Fatal(err)
	}

	if doc.SSN.V != "123-45-6789" || doc.PIN.V != 42 {
		t.Fatalf("decoded %+v", doc)
	}

	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("decoding its own output: %v", err)
	}

	if doc.SSN.V != "123-45-6789" || doc.PIN.V != 42 {
		t.Fatalf("the placeholder replaced the value: %+v", doc)
	}

	if err := json.Unmarshal([]byte(`{"PIN":"x"}`), &doc); err == nil {
		t.Fatal("a value of the wrong type decoded")
	}
}

// A number inside an interface keeps its digits, read from the database or from
// a request body, so the value written back is the one that was read (#201).
func TestValueKeepsLargeIntegers(t *testing.T) {
	if err := SetKeys("k1", map[string][]byte{"k1": make([]byte, 32)}); err != nil {
		t.Fatal(err)
	}

	big := json.Number("9007199254740993")

	sealed, err := New(map[string]any{"id": big}).Value()
	if err != nil {
		t.Fatal(err)
	}

	var scanned Value[map[string]any]
	if err := scanned.Scan(sealed); err != nil {
		t.Fatal(err)
	}

	if got := scanned.V["id"]; got != big {
		t.Fatalf("scanned %v (%T), want %v", got, got, big)
	}

	var decoded Value[map[string]any]
	if err := json.Unmarshal([]byte(`{"id": 9007199254740993}`), &decoded); err != nil {
		t.Fatal(err)
	}

	if got := decoded.V["id"]; got != big {
		t.Fatalf("decoded %v (%T), want %v", got, got, big)
	}
}

// What is not a value this package sealed is an error, and the value that was
// there before the scan is gone.
func TestScanRefusesWhatItDidNotSeal(t *testing.T) {
	if err := SetKeys("a", map[string][]byte{"a": bytes.Repeat([]byte{1}, 32)}); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct {
		src  any
		want string
	}{
		"plain text":      {"hello", "not in secure form: was it stored before the column was encrypted?"},
		"plain bytes":     {[]byte("hello"), "not in secure form: was it stored before the column was encrypted?"},
		"an unknown key":  {"b:AAAA", ErrUnknownKey.Error()},
		"not base64":      {"a:***", "illegal base64"},
		"no room for one": {"a:AAAA", "too short"},
		"a number":        {int64(7), "cannot scan int64"},
	} {
		t.Run(name, func(t *testing.T) {
			v := New("before")

			err := v.Scan(c.src)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %v, want %q", err, c.want)
			}

			if v.V != "" {
				t.Errorf("kept %q", v.V)
			}
		})
	}

	v := New("before")
	if err := v.Scan(nil); err != nil || v.V != "" {
		t.Errorf("NULL: %q, %v", v.V, err)
	}
}

// With no keys, nothing is written in the clear, and nothing is read.
func TestNoKeys(t *testing.T) {
	was := keyring.Swap(nil)

	t.Cleanup(func() { keyring.Store(was) })

	if out, err := New("secret").Value(); out != nil || !errors.Is(err, ErrNoKeys) {
		t.Errorf("wrote %v, %v", out, err)
	}

	var v Value[string]
	if err := v.Scan("a:AAAA"); !errors.Is(err, ErrNoKeys) {
		t.Errorf("read %q, %v", v.V, err)
	}
}

// A value that cannot be sealed as it is stops the write.
func TestValueRefusesWhatItCannotKeep(t *testing.T) {
	if err := SetKeys("a", map[string][]byte{"a": bytes.Repeat([]byte{1}, 32)}); err != nil {
		t.Fatal(err)
	}

	if out, err := New("a\xff").Value(); err == nil {
		t.Errorf("text that is not UTF-8 gave %v", out)
	}

	if out, err := New(func() {}).Value(); err == nil {
		t.Errorf("a function gave %v", out)
	}
}

func TestColumnType(t *testing.T) {
	for dialect, want := range map[string]string{
		"postgres":  "text",
		"mysql":     "text",
		"mariadb":   "text",
		"sqlite":    "text",
		"sqlserver": "nvarchar(max)",
	} {
		if got := (Value[int]{}).ColumnType(dialect); got != want {
			t.Errorf("%s: %s", dialect, got)
		}
	}

	// An index needs a type with a length on the last three.
	for dialect, want := range map[string]string{
		"postgres":  "text",
		"sqlite":    "text",
		"mysql":     "varchar(512)",
		"mariadb":   "varchar(512)",
		"sqlserver": "nvarchar(512)",
	} {
		if got := (Exact[int]{}).ColumnType(dialect); got != want {
			t.Errorf("Exact on %s: %s", dialect, got)
		}
	}
}
