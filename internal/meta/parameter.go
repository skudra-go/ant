package meta

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// Without a statement description pgx has to choose an encoding from the Go
// value alone. Only a field tells us whether a map is JSON or, for example,
// hstore. Keep raw arguments and types with their own conversions out of it.
func (f *Field) containerParam(v any) any {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || rv.Type() != f.Type || rv.IsNil() {
		return v
	}

	rv = reflect.Indirect(rv)
	t := rv.Type()
	uuids := t.Kind() == reflect.Slice && t.Elem().PkgPath() == "github.com/google/uuid" &&
		t.Elem().Name() == "UUID"

	if !uuids && !jsonMap(t) {
		return v
	}

	ptr := reflect.PointerTo(t)
	if t.Implements(valuerType) || ptr.Implements(valuerType) || ptr.Implements(scannerType) {
		return v
	}

	declared := strings.TrimSpace(f.Storage.Type)
	if declared == "" && ptr.Implements(reflect.TypeFor[interface{ ColumnType(string) string }]()) {
		return v
	}

	if !uuids {
		if declared == "" || strings.EqualFold(declared, "jsonb") ||
			strings.EqualFold(declared, "json") {
			return mapParameter{v}
		}

		return v
	}

	if declared != "" && !strings.EqualFold(declared, "uuid[]") {
		return v
	}

	// pgx knows how to bind []string as an array, including in simple protocol.
	if rv.IsNil() {
		return []string(nil)
	}

	out := make([]string, rv.Len())
	for i := range out {
		out[i] = fmt.Sprint(rv.Index(i).Interface())
	}

	return out
}

type mapParameter struct{ v any }

func (m mapParameter) Value() (driver.Value, error) {
	b, err := json.Marshal(m.v)
	if err != nil {
		return nil, err
	}

	return string(b), nil
}
