package secure

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func setKeys(t *testing.T, active string, keys map[string][]byte) {
	t.Helper()

	if err := SetKeys(active, keys); err != nil {
		t.Fatal(err)
	}
}

func textOf[V any](t *testing.T, v Exact[V]) string {
	t.Helper()

	out, err := v.Value()
	if err != nil {
		t.Fatal(err)
	}

	return out.(string)
}

func TestExactEncryptsEqualValuesTheSame(t *testing.T) {
	old, now := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	setKeys(t, "old", map[string][]byte{"old": old})

	was := textOf(t, NewExact("a@b.c"))
	if was != textOf(t, NewExact("a@b.c")) || was == textOf(t, NewExact("a@b.d")) {
		t.Fatal("equal values differ, or others do not")
	}

	if strings.Contains(was, "a@b") {
		t.Fatal("plain text in the output")
	}

	setKeys(t, "new", map[string][]byte{"old": old, "new": now})

	fresh := textOf(t, NewExact("a@b.c"))

	switch {
	case fresh == was, NeedsRotation(fresh), !NeedsRotation(was):
		t.Fatalf("after a rotation: %s, before %s", fresh, was)
	}

	each := EachKey("a@b.c")
	if len(each) != 2 || textOf(t, each[0]) != fresh || textOf(t, each[1]) != was {
		t.Fatalf("EachKey gave %d values, or others", len(each))
	}

	var read Exact[string]
	if err := read.Scan(was); err != nil || read != NewExact("a@b.c") {
		t.Fatalf("read %q under %q, %v", read.V, read.Key, err)
	}

	if out, err := (Exact[string]{V: "x", Key: "gone"}).Value(); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("a key that is not there gave %v, %v", out, err)
	}
}

// Rows are looked up by these bytes, so a change to how they are made loses the rows
// that are stored.
func TestExactKeepsItsForm(t *testing.T) {
	setKeys(t, "k", map[string][]byte{"k": bytes.Repeat([]byte{7}, 32)})

	for _, tt := range []struct{ got, want string }{
		{textOf(t, NewExact("a@b.c")), "k:=Ui6hpM06OyRrIC78lj5mYymYaBhoqOkAMRYW+9IQ6b/PTxo"},
		{textOf(t, NewExact("<ž&\u2028>")), "k:=u+ZI8p/Dgpm7HblMIGxqVj60SjGG7eHOOVVDvBHmvGV33gjWrqfO3rWL0hWWyBb4e3YVjOQsFWA"},
		{textOf(t, NewExact(int64(1<<60))), "k:=tzb4lXVfVWogokLGXuQH4hTYzbo/UEfUqCoK0Qkd29X1Jw7nXplODXx4ViH9/ME"},
		{textOf(t, NewExact(map[string]int{"b": 2, "a": 1})), "k:=/zvnTK4+Zi+Q8ijfKkkuj/G5AU6gaGDft/DQWmngoU9djrLYs6TJ+SY"},
	} {
		if tt.got != tt.want {
			t.Errorf("got  %s\nwant %s", tt.got, tt.want)
		}
	}
}

// A column can change between the two types, and its rows be written again later.
func TestExactAndValueReadEachOther(t *testing.T) {
	setKeys(t, "k", map[string][]byte{"k": bytes.Repeat([]byte{3}, 32)})

	sealed, err := New("x").Value()
	if err != nil {
		t.Fatal(err)
	}

	var exact Exact[string]
	if err := exact.Scan(sealed); err != nil || exact.V != "x" {
		t.Fatalf("an Exact read %q, %v", exact.V, err)
	}

	var value Value[string]
	if err := value.Scan([]byte(textOf(t, exact))); err != nil || value.V != "x" {
		t.Fatalf("a Value read %q, %v", value.V, err)
	}

	if err := exact.Scan(nil); err != nil || exact.V != "" {
		t.Fatalf("NULL gave %q, %v", exact.V, err)
	}

	text := textOf(t, NewExact("xy"))
	if err := exact.Scan(text[:len(text)-2] + "AA"); err == nil {
		t.Fatal("a changed value was read")
	}
}

func TestExactDoesNotLeak(t *testing.T) {
	v := struct{ Email Exact[string] }{NewExact("secret")}

	text, err := json.Marshal(v)
	if err != nil || string(text) != `{"Email":"[encrypted]"}` {
		t.Fatalf("JSON: %s, %v", text, err)
	}

	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d"} {
		if out := fmt.Sprintf(
			verb,
			v,
		) + fmt.Sprintf(
			verb,
			v.Email,
		); strings.Contains(
			out,
			"secret",
		) {
			t.Errorf("%s leaked: %s", verb, out)
		}
	}

	if err := json.Unmarshal(text, &v); err != nil || v.Email.V != "secret" {
		t.Errorf("its own JSON gave %q, %v", v.Email.V, err)
	}

	if err := json.Unmarshal([]byte(`{"Email":"other"}`), &v); err != nil || v.Email.V != "other" {
		t.Errorf("a request gave %q, %v", v.Email.V, err)
	}
}

func TestExactRefusesWhatItCannotKeep(t *testing.T) {
	setKeys(t, "k", map[string][]byte{"k": bytes.Repeat([]byte{3}, 32)})

	if out, err := NewExact("a\xff").Value(); err == nil {
		t.Errorf("text that is not UTF-8 gave %v", out)
	}

	was := keyring.Swap(nil)

	t.Cleanup(func() { keyring.Store(was) })

	each := EachKey("x")
	if len(each) != 1 {
		t.Fatalf("EachKey gave %d values with no keys", len(each))
	}

	if out, err := each[0].Value(); !errors.Is(err, ErrNoKeys) {
		t.Errorf("with no keys: %v, %v", out, err)
	}
}
