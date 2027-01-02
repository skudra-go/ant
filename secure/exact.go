package secure

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/base64"
	"fmt"

	"maps"
	"slices"
)

// Exact is a Value that can be looked up: equal values encrypt the same under one key,
// so ant.Eq, ant.In, a join and a unique index work on the column.
//
//	type User struct {
//		ID    int64
//		Email secure.Exact[string] `ant:"unique"`
//	}
//
//	db.Users.Where(ant.Eq(&Users.Email, secure.NewExact("a@b.c"))).First(ctx)
//
// It tells more than a Value does. Whoever reads the table sees which rows hold the same
// value and how often, though not what it is, and can check a guess only with the key. So
// use it for what is nearly unique, such as an email or a document number, and a Value
// for the rest: a column of few values, such as a blood type, gives itself away by how
// often each occurs. Like, Gt and OrderBy work on neither.
//
// Two values are equal when their JSON is, so make text the same before it is stored and
// before it is looked up, with strings.ToLower for an email.
//
// After SetKeys names a new active key, rows that hold the old one are found with
// EachKey, until they are written again. A unique index does not compare values under
// two keys, so rewrite the rows soon.
type Exact[V any] struct {
	V V

	// Key names the key to encrypt with, or "" for the active one. EachKey sets it, and a
	// value that is read has none, so that a write moves it to the active key.
	Key string

	// known and placeholder are Value's.
	known       bool
	placeholder bool
}

// NewExact returns an Exact holding v, for the active key. known is set only
// when v is zero, the only time it changes behaviour.
func NewExact[V any](v V) Exact[V] { return Exact[V]{V: v, known: isZero(v)} }

// IsZero reports whether V is zero, ignoring the known and placeholder flags.
func (s Exact[V]) IsZero() bool { return s.Key == "" && isZero(s.V) }

// HoldsPlaceholder is Value's. A Key names no value, so s can have one and still hold
// only the placeholder.
func (s Exact[V]) HoldsPlaceholder() bool { return s.placeholder && isZero(s.V) }

// EachKey returns v under each key that SetKeys was given, the active one first, to find
// rows that a rotation has not reached:
//
//	ant.In(&Users.Email, secure.EachKey("a@b.c")...)
//
// Before SetKeys is called, it returns v for the active key, whose use then fails with
// ErrNoKeys.
func EachKey[V any](v V) []Exact[V] {
	out := []Exact[V]{NewExact(v)}

	keys := keyring.Load()
	if keys == nil {
		return out
	}

	for _, name := range slices.Sorted(maps.Keys(keys.aeads)) {
		if name != keys.active {
			under := NewExact(v)
			under.Key = name
			out = append(out, under)
		}
	}

	return out
}

// ColumnType implements schema.Typed: text on PostgreSQL and SQLite, and 512 characters
// elsewhere, where a longer type can't have an index. That holds a value of about 340
// bytes. For another, set b.Column(&Users.Email).Type(...) in Configure.
func (Exact[V]) ColumnType(dialect string) string {
	switch dialect {
	case "mysql", "mariadb":
		return "varchar(512)"
	case "sqlserver":
		return "nvarchar(512)"
	}

	return "text"
}

// String hides the value, as Value's does.
func (Exact[V]) String() string { return Value[V]{}.String() }

// GoString hides the value, as Value's does.
func (Exact[V]) GoString() string { return Value[V]{}.GoString() }

// Format hides the value, as Value's does.
func (Exact[V]) Format(s fmt.State, verb rune) { Value[V]{}.Format(s, verb) }

// MarshalJSON hides the value, as Value's does.
func (Exact[V]) MarshalJSON() ([]byte, error) { return Value[V]{}.MarshalJSON() }

// UnmarshalJSON sets V from JSON, as Value's does.
func (s *Exact[V]) UnmarshalJSON(data []byte) error {
	v := Value[V]{V: s.V, known: s.known}
	err := v.UnmarshalJSON(data)
	s.V = v.V
	s.known = v.known
	s.placeholder = v.placeholder

	return err
}

// exactMark comes before the text of an Exact, after its key's name. It is no letter of
// base64, so it tells an Exact from a Value.
const exactMark = '='

// Value implements driver.Valuer. The output is key:=base64(nonce+ciphertext).
func (s Exact[V]) Value() (driver.Value, error) {
	if s.HoldsPlaceholder() {
		return nil, ErrPlaceholder
	}

	keys := keyring.Load()
	if keys == nil {
		return nil, ErrNoKeys
	}

	name := s.Key
	if name == "" {
		name = keys.active
	}

	key := keys.exact[name]
	if key == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnknownKey, name)
	}

	plain, err := plainOf(s.V)
	if err != nil {
		return nil, err
	}

	return name + ":" + string(
		exactMark,
	) + base64.RawStdEncoding.EncodeToString(
		key.seal(plain),
	), nil
}

// Scan implements sql.Scanner. It reads what a Value stored too, so a column can change
// from one to the other and its rows be written again later.
func (s *Exact[V]) Scan(src any) error {
	var v Value[V]

	err := v.Scan(src)
	*s = Exact[V]{V: v.V, known: v.known}

	return err
}

// exactKey encrypts equal values the same.
type exactKey struct {
	aead   cipher.AEAD
	nonces []byte
}

// newExactKey derives, from a key of SetKeys, one that encrypts and one that picks
// nonces. Neither is the key that a Value is sealed with, whose nonces are random.
func newExactKey(key []byte) (*exactKey, error) {
	derived, err := hkdf.Key(sha256.New, key, nil, "ant secure.Exact", 64)
	if err != nil {
		return nil, err
	}

	block, err := aes.NewCipher(derived[:32])
	if err != nil {
		return nil, err
	}

	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	return &exactKey{aead, derived[32:]}, nil
}

// seal takes the nonce from the value itself, by a keyed hash. GCM is safe as long as no
// two values share a nonce, and equal ones give the same bytes, which is the purpose.
func (k *exactKey) seal(plain []byte) []byte {
	mac := hmac.New(sha256.New, k.nonces)
	_, _ = mac.Write(plain) // never fails

	nonce := mac.Sum(nil)[:k.aead.NonceSize()]

	return k.aead.Seal(slices.Clip(nonce), nonce, plain, nil)
}
