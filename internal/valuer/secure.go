package valuer

import (
	"reflect"
	"sync"
)

// secureValue is what secure.Value and secure.Exact implement, and no other type.
type secureValue interface {
	IsZero() bool
	HoldsPlaceholder() bool
}

// secureTypes holds, by type, whether it is a secureValue: reflect looks through
// every method of a type to tell.
var secureTypes sync.Map

// IsSecure reports whether t is a secure.Value or a secure.Exact.
func IsSecure(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}

	if known, ok := secureTypes.Load(t); ok {
		return known.(bool)
	}

	is := t.Implements(reflect.TypeFor[secureValue]())
	secureTypes.Store(t, is)

	return is
}

// IsZero reports whether v is zero, or an encrypted value of zero, wherever that
// zero came from.
func IsZero(v reflect.Value) bool {
	return v.IsZero() ||
		IsSecure(v.Type()) && v.CanInterface() && v.Interface().(secureValue).IsZero()
}

// HoldsPlaceholder reports whether v is, or points to, an encrypted value that holds
// only the placeholder its JSON shows, and so names no value.
func HoldsPlaceholder(v reflect.Value) bool {
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	return v.IsValid() && IsSecure(v.Type()) && v.CanInterface() &&
		v.Interface().(secureValue).HoldsPlaceholder()
}
