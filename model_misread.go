package ant

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/skudra-go/ant/internal/meta"
)

// misread refuses a model that maps, and that ant reads another way than its
// author meant: the names are those another ORM or a generator uses. Each of
// these opened, and lost data or missed its table later (decision 316).
func misread(m *meta.Model) error {
	return errors.Join(
		empty(m),
		unkeyed(m),
		otherTable(m),
		fromProto(m),
		unreadable(m),
	)
}

// empty refuses a model with nothing to store, such as time.Time given to a
// Table. Its CREATE TABLE had no column, which most databases refuse.
func empty(m *meta.Model) error {
	if len(m.Fields) > 0 {
		return nil
	}

	return fmt.Errorf(
		"%w: %s has no exported field that is a column",
		ErrBadSchema,
		m.Type.Name(),
	)
}

// unkeyed refuses a model with a field spelled Id and no key. It got a table
// with no primary key, every insert stored id 0, and a session saved no change.
func unkeyed(m *meta.Model) error {
	if len(m.Keys) > 0 || m.Keyless || m.ReadOnly {
		return nil
	}

	for _, f := range m.Fields {
		if spelledID(f) {
			return fmt.Errorf("%w, or b.NoKey() if it is not one", noKey(m))
		}
	}

	return nil
}

// spelledID reports whether f is named as a key would be in another case.
func spelledID(f *meta.Field) bool {
	return f.Short != "ID" && strings.EqualFold(f.Short, "id")
}

// otherTable refuses a model whose TableName method, which GORM and Bun users
// write, names another table than the one ant uses. A name set in Configure or
// by a convention was chosen for ant, and wins.
func otherTable(m *meta.Model) error {
	if m.Named {
		return nil
	}

	named, ok := reflect.New(m.Type).Interface().(interface{ TableName() string })
	if !ok {
		return nil
	}

	name := named.TableName()
	schema, table, qualified := strings.Cut(name, ".")

	if !qualified {
		schema, table = "", name
	}

	if table == m.Table.Name && (schema == "" || schema == m.Table.Schema) {
		return nil
	}

	call := fmt.Sprintf("b.Table(%q)", table)

	if schema != "" {
		call = fmt.Sprintf("b.Schema(%q) and ", schema) + call
	}

	return fmt.Errorf(
		"%w: %s has a TableName method that returns %q, which ant does not call, so its table would be %q: "+
			"name the table in Configure, with %s",
		ErrBadSchema,
		m.Type.Name(),
		name,
		m.Table.Name,
		call,
	)
}

// fromProto refuses a protobuf message as a model when it can't be one: with a
// problem of its own, a oneof, or no fields of its own, as the opaque API has it.
// A message of plain columns works, so it is let through.
func fromProto(m *meta.Model) error {
	if !meta.IsMessage(m.Type) {
		return nil
	}

	// Its Id can't be made the key either, as generated code takes no Configure.
	fits := m.Err() == nil && unkeyed(m) == nil

	for sf := range m.Type.Fields() {
		if sf.Tag.Get("protobuf_oneof") != "" ||
			sf.IsExported() && strings.HasPrefix(sf.Name, "XXX_") {
			fits = false
		}
	}

	if fits {
		return nil
	}

	return fmt.Errorf(
		"%w: %s is a protobuf message, whose fields don't all fit a table: "+
			"keep a model of your own and convert between the two",
		ErrBadSchema,
		m.Type,
	)
}

// unreadable refuses the fields that a write would take and no read could give
// back.
func unreadable(m *meta.Model) error {
	var problems []error

	for _, f := range m.Fields {
		if path := f.Oneof(); path != "" {
			problems = append(problems, fmt.Errorf(
				"%w: %s.%s: %s is a protobuf oneof, which encoding/json writes and can't read back: "+
					"store the message through a type whose Value and Scan use protojson",
				ErrBadSchema,
				m.Type.Name(),
				f.Name,
				path,
			))
		}

		t := f.Type
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}

		if meta.WrapsTime(t) && !meta.IsValue(t) {
			problems = append(problems, fmt.Errorf(
				"%w: %s.%s has Go type %s, which hides the time it holds from the driver: "+
					"declare the field as time.Time, or give the type Value and Scan methods",
				ErrNoColumnType,
				m.Type.Name(),
				f.Name,
				f.Type,
			))
		}
	}

	return errors.Join(problems...)
}
