// Package secure stores values encrypted, with AES-256-GCM, so that a database
// dump reveals nothing. Set the keys once at startup:
//
//	secure.SetKeys("2026", map[string][]byte{"2026": newKey, "2025": oldKey})
//
// A model then uses the type:
//
//	type Patient struct {
//		ID  int64
//		SSN secure.Value[string]
//	}
//
// Rotation: add a new key, and make it active. Rows still read with the old key,
// and each write uses the new one. NeedsRotation says which values still need it.
//
// A Value encrypts differently every time, so it cannot be compared or indexed in
// SQL. An Exact can, for a column that rows are looked up by.
package secure

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync/atomic"

	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/internal/jsontext"
)

// Errors from reading and writing values.
var (
	ErrNoKeys     = errors.New("ant: secure.SetKeys has not been called")
	ErrUnknownKey = errors.New("ant: value was encrypted with an unknown key")

	// ErrPlaceholder reports a write of a value that holds only the "[encrypted]" of
	// a request body. ant.KindOf gives it KindInvalid.
	ErrPlaceholder = errs.ErrPlaceholder
)

// keyring holds the keys SetKeys set, or nil before it is called. Every value
// read or written loads it, so it is swapped whole rather than locked, and a
// reader never sees one call's active key with another call's keys.
var keyring atomic.Pointer[ring]

type ring struct {
	active string
	aeads  map[string]cipher.AEAD
	exact  map[string]*exactKey
}

// SetKeys sets the keys, each 32 bytes, and which one new writes use. Names are
// stored with each value, so they must stay stable, and may not contain a colon.
func SetKeys(active string, keys map[string][]byte) error {
	aeads := make(map[string]cipher.AEAD, len(keys))
	exact := make(map[string]*exactKey, len(keys))

	for name, key := range keys {
		if strings.Contains(name, ":") {
			return fmt.Errorf("ant: key name %q has a colon", name)
		}

		if len(key) != 32 {
			return fmt.Errorf("ant: key %q has %d bytes, and needs 32", name, len(key))
		}

		block, err := aes.NewCipher(key)
		if err != nil {
			return err
		}

		if aeads[name], err = cipher.NewGCM(block); err != nil {
			return err
		}

		if exact[name], err = newExactKey(key); err != nil {
			return err
		}
	}

	if aeads[active] == nil {
		return fmt.Errorf("ant: active key %q is not among the keys", active)
	}

	keyring.Store(&ring{active, aeads, exact})

	return nil
}

// Value holds a Go value that is encrypted in the database. A NULL column reads
// as the zero value. A number read into an interface is a json.Number, as in
// ant.JSON, so an integer past 2^53 keeps its digits.
type Value[V any] struct {
	V V

	// known records that V is real data: it came from New, from Scan (which a
	// NULL column sets to zero), or from JSON that was not the placeholder. An
	// empty string, zero or NULL is real data once known is set.
	known bool

	// placeholder records that UnmarshalJSON saw the "[encrypted]" output while
	// known was false and V was zero, so the value names no plaintext. Writing it
	// fails while V is still zero rather than storing an encrypted empty value
	// (#854).
	placeholder bool
}

// New returns a Value holding v. known is set only when v is zero, the only
// time it changes behaviour.
func New[V any](v V) Value[V] { return Value[V]{V: v, known: isZero(v)} }

// IsZero reports whether V is zero, ignoring the known and placeholder flags.
// ant uses it so a writeonly secure field whose V is empty is still treated as
// unset, as for any other field type (#854).
func (s Value[V]) IsZero() bool { return isZero(s.V) }

// HoldsPlaceholder reports whether s holds only the "[encrypted]" of a request body,
// and no value. Writing it fails with ErrPlaceholder.
func (s Value[V]) HoldsPlaceholder() bool { return s.placeholder && isZero(s.V) }

func isZero[V any](v V) bool { return reflect.ValueOf(&v).Elem().IsZero() }

// ColumnType implements schema.Typed: text, or nvarchar(max) on SQL Server,
// where text is a deprecated type that cannot be compared.
func (Value[V]) ColumnType(dialect string) string {
	if dialect == "sqlserver" {
		return "nvarchar(max)"
	}

	return "text"
}

// String hides the value, so that a log line or a %v cannot leak it.
func (Value[V]) String() string { return "[encrypted]" }

// GoString hides the value from %#v and callers of fmt.GoStringer.
func (Value[V]) GoString() string { return "[encrypted]" }

// Format hides the value for every fmt verb, including %#v and %d.
func (Value[V]) Format(s fmt.State, verb rune) {
	if verb == 'q' {
		fmt.Fprintf(s, "%q", "[encrypted]")

		return
	}

	_, _ = io.WriteString(s, "[encrypted]")
}

// hiddenJSON is what MarshalJSON writes in place of the value.
const (
	hiddenText = "[encrypted]"
	hiddenJSON = `"` + hiddenText + `"`
)

// MarshalJSON hides the value, so that returning a model from an API cannot leak
// it. Read V to use it.
func (Value[V]) MarshalJSON() ([]byte, error) { return []byte(hiddenJSON), nil }

// isHidden reports whether data is the string MarshalJSON writes, however it is escaped.
func isHidden(data []byte) bool {
	data = bytes.TrimSpace(data)
	if !bytes.HasPrefix(data, []byte(`"`)) || !bytes.Contains(data, []byte(`\`)) {
		return string(data) == hiddenJSON
	}

	var text string

	return json.Unmarshal(data, &text) == nil && text == hiddenText
}

// UnmarshalJSON sets V from JSON, as a request body gives it. The "[encrypted]"
// that MarshalJSON writes leaves V as it is, so a model sent back as it was
// received keeps its value rather than storing the placeholder. Onto a zero
// value it names nothing to keep, and a write of it fails with an error
// rather than storing an encrypted empty value (#854).
func (s *Value[V]) UnmarshalJSON(data []byte) error {
	if isHidden(data) {
		s.placeholder = !s.known && isZero(s.V)

		return nil
	}

	s.placeholder = false

	if err := jsontext.Unmarshal(data, &s.V); err != nil {
		return err
	}

	s.known = isZero(s.V)

	return nil
}

// Value implements driver.Valuer. The output is key:base64(nonce+ciphertext).
// Text that is not valid UTF-8 is refused, since the JSON that is sealed would
// hold U+FFFD in its place.
func (s Value[V]) Value() (driver.Value, error) {
	if s.HoldsPlaceholder() {
		return nil, ErrPlaceholder
	}

	keys := keyring.Load()
	if keys == nil {
		return nil, ErrNoKeys
	}

	plain, err := plainOf(s.V)
	if err != nil {
		return nil, err
	}

	aead := keys.aeads[keys.active]

	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	sealed := aead.Seal(nonce, nonce, plain, nil)

	return keys.active + ":" + base64.RawStdEncoding.EncodeToString(sealed), nil
}

// plainOf returns the JSON of v, which is what is sealed.
func plainOf(v any) ([]byte, error) {
	// JSON would seal U+FFFD in place of text that is not valid UTF-8.
	if err := jsontext.Valid(v); err != nil {
		return nil, err
	}

	return json.Marshal(v)
}

// Scan implements sql.Scanner. It reads what an Exact stored too.
func (s *Value[V]) Scan(src any) error {
	var zero V

	s.V = zero
	s.known = true
	s.placeholder = false

	var text string

	switch src := src.(type) {
	case nil:
		return nil
	case string:
		text = src
	case []byte:
		text = string(src)
	default:
		return fmt.Errorf("ant: cannot scan %T into secure.Value", src)
	}

	plain, err := open(text)
	if err != nil {
		return err
	}

	if err := jsontext.Unmarshal(plain, &s.V); err != nil {
		return err
	}

	s.known = isZero(s.V)

	return nil
}

func open(text string) ([]byte, error) {
	name, body, ok := strings.Cut(text, ":")
	if !ok {
		return nil, errors.New(
			"ant: value is not in secure form: was it stored before the column was encrypted?",
		)
	}

	keys := keyring.Load()
	if keys == nil {
		return nil, ErrNoKeys
	}

	aead := keys.aeads[name]
	if aead == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnknownKey, name)
	}

	if exact, ok := strings.CutPrefix(body, string(exactMark)); ok {
		aead, body = keys.exact[name].aead, exact
	}

	sealed, err := base64.RawStdEncoding.DecodeString(body)
	if err != nil {
		return nil, err
	}

	if len(sealed) < aead.NonceSize() {
		return nil, errors.New("ant: value is too short")
	}

	return aead.Open(nil, sealed[:aead.NonceSize()], sealed[aead.NonceSize():], nil)
}

// NeedsRotation reports whether a stored value used a key other than the active
// one. A SQL condition does the same across a table: column NOT LIKE 'active:%'.
func NeedsRotation(stored string) bool {
	name, _, _ := strings.Cut(stored, ":")

	active := ""

	if keys := keyring.Load(); keys != nil {
		active = keys.active
	}

	return name != active
}
