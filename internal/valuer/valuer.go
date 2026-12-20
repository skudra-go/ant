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
