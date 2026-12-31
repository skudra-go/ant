// Package valuer asks a value what it stores, as database/sql does.
package valuer

import (
	"database/sql/driver"
	"reflect"
)

var valuerType = reflect.TypeFor[driver.Valuer]()

// Of returns what v stores: the result of its Value method, or v itself if it
// has none. A nil pointer to a type whose Value method has a value receiver is
// NULL, as database/sql takes it, where calling the method would panic.
func Of(v any) (any, error) {
	valuer, ok := v.(driver.Valuer)
	if !ok {
		return v, nil
	}

	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer && rv.IsNil() && rv.Type().Elem().Implements(valuerType) {
		return nil, nil
	}

	return valuer.Value()
}

// Through returns v as a driver.Valuer, or nil if it is none. A type whose Value
// method has a pointer receiver is asked through a pointer, as it is when it is
// bound. Asked only by value, it looks like one that says nothing about what it
// stores (#862).
func Through(v reflect.Value) driver.Valuer {
	if !v.IsValid() {
		return nil
	}

	if stores, ok := v.Interface().(driver.Valuer); ok {
		return stores
	}

	if !v.CanAddr() {
		// A type without a name has no methods of its own.
		if v.Type().PkgPath() == "" {
			return nil
		}

		at := reflect.New(v.Type()).Elem()
		at.Set(v)
		v = at
	}

	stores, _ := v.Addr().Interface().(driver.Valuer)

	return stores
}

// OfZero returns what the zero value of t stores, or false if t doesn't say. A
// Value method that reads through a pointer may panic on a value it doesn't
// expect, as one that returns *n.s does, and then t doesn't say either.
func OfZero(t reflect.Type) (value driver.Value, says bool) {
	stores := Through(reflect.New(t).Elem())
	if stores == nil {
		return nil, false
	}

	defer func() {
		if recover() != nil {
			value, says = nil, false
		}
	}()

	value, err := stores.Value()

	return value, err == nil
}

// Bytes16 reports whether t is a 16-byte array that stores itself as bytes. One
// with the shape of a UUID is taken for a UUID, whose Value gives its text, and
// a column for that text can't hold the bytes.
func Bytes16(t reflect.Type) bool {
	if t.Kind() != reflect.Array || t.Len() != 16 || t.Elem().Kind() != reflect.Uint8 {
		return false
	}

	stores, ok := reflect.New(t).Interface().(driver.Valuer)
	if !ok {
		return false
	}

	v, err := stores.Value()
	_, bytes := v.([]byte)

	return err == nil && bytes
}
