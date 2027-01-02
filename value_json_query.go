package ant

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

// Conditions and expressions on JSON documents, written in each database's
// own syntax (decision 218). field is a JSON column, such as an ant.JSON[T], a
// json.RawMessage or a map read from one, or a probe into an ant.JSON column's
// value, such as &Users.Meta.V.Tags, which works from the value at its path.
//
// On PostgreSQL the conditions need a jsonb column, as ant.JSON's is; reading
// values, as JSONText does, works on json as well.

// jsonDoc resolves field to the document it reads and the path inside it.
func jsonDoc(
	field fieldPointer,
) (doc qb.Expr, keys []string, f *meta.Field, model *meta.Model, err error) {
	f, model, err = readFieldOf(field)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	if j := f.JSONPath; j != nil {
		return model.ColumnOf(j.Column), j.Keys, f, model, nil
	}

	return model.ColumnOf(f), nil, f, model, nil
}

// jsonKeys refuses a key that reads differently on each database, as a probe
// does (see meta.JSONKey).
func jsonKeys(keys ...string) error {
	for _, k := range keys {
		if err := meta.JSONKey(k); err != nil {
			return fmt.Errorf("%w: %w", ErrJSONPath, err)
		}
	}

	return nil
}

// JSONText reads the value at path inside a JSON document as text: a string as
// it is, and a number or a bool as its JSON text. A missing key and a JSON null
// are NULL. Each part of path is one object key, quoted as it is written, so a
// key with a dot or a quote stays one key. A key with <, >, &, U+2028, U+2029
// or a control character, or one that starts with -, is refused with ErrJSONPath: databases
// read it differently. For a document with a Go type, use a
// probe instead, as ant.Eq(&Users.Meta.V.Address.City, "Riga"), which the
// compiler checks; JSONText is for a map, or a key the type does not name.
//
//	q.Where(ant.JSONText(&Events.Payload, "user", "id").Eq("42"))
func JSONText[V any](field *V, path ...string) Expr[string] {
	return Expr[string]{jsonText(pointerTo(field), path)}
}

func jsonText(field fieldPointer, path []string) expression {
	doc, keys, _, model, err := jsonDoc(field)
	if err == nil {
		err = jsonKeys(path...)
	}

	if err != nil {
		return expression{err: err}
	}

	return expression{
		node: qb.JSONValue{
			Doc:  doc,
			Path: append(keys[:len(keys):len(keys)], path...),
			As:   qb.JSONScalarText,
		},
		refs:     model.Self(),
		nullable: true,
	}
}

// JSONLength returns the number of elements of a JSON array, and NULL for
// anything else, a missing key included.
func JSONLength[V any](field *V) Expr[int] { return Expr[int]{jsonLength(pointerTo(field))} }

func jsonLength(field fieldPointer) expression {
	doc, keys, _, model, err := jsonDoc(field)
	if err != nil {
		return expression{err: err}
	}

	return expression{
		node:     qb.JSONLength{Doc: doc, Path: keys},
		refs:     model.Self(),
		nullable: true,
	}
}

// JSONHasKey matches rows whose JSON object has key, whatever its value, a JSON
// null included. A value that is not an object has no keys. A key JSONText
// refuses is refused here too.
func JSONHasKey[V any](field *V, key string) Cond { return jsonHasKey(pointerTo(field), key) }

func jsonHasKey(field fieldPointer, key string) Cond {
	doc, keys, _, model, err := jsonDoc(field)
	if err == nil {
		err = jsonKeys(key)
	}

	if err != nil {
		return Cond{err: err}
	}

	return Cond{node: qb.JSONHasKey{Doc: doc, Path: keys, Key: key}, refs: model.Self()}
}

// JSONHas matches rows whose document holds the key a probe into a JSON
// column names, whatever its value. It tells a key that is missing from one
// that holds null, which IsNull does not:
//
//	ant.JSONHas(&Users.Meta.V.Nickname)                                  // the key is there
//	ant.And(ant.JSONHas(&Users.Meta.V.Nickname), ant.IsNull(&Users.Meta.V.Nickname)) // and is null
func JSONHas[V any](field *V) Cond { return jsonHas(pointerTo(field)) }

func jsonHas(field fieldPointer) Cond {
	f, model, err := readFieldOf(field)

	switch {
	case err != nil:
		return Cond{err: err}
	case f.JSONPath == nil || len(f.JSONPath.Keys) == 0:
		return Cond{
			err: fmt.Errorf(
				"%w: %s.%s is not a key inside a JSON column; use JSONHasKey with the key's name",
				ErrJSONPath,
				model.Type.Name(),
				f.Name,
			),
		}
	}

	keys := f.JSONPath.Keys

	return Cond{
		node: qb.JSONHasKey{
			Doc:  model.ColumnOf(f.JSONPath.Column),
			Path: keys[:len(keys)-1],
			Key:  keys[len(keys)-1],
		},
		refs: model.Self(),
	}
}

// JSONContains matches rows whose JSON value contains value, as PostgreSQL's
// @> decides it: an object contains the keys of value's object with values
// that contain theirs, an array contains every element of value's array, and a
// scalar equals value of the same JSON type, so the string "1" is not the
// number 1. An array also contains a scalar equal to one of its elements. value
// is written as encoding/json writes it:
//
//	ant.JSONContains(&Users.Meta.V.Tags, []string{"go"})           // the tags include "go"
//	ant.JSONContains(&Users.Meta, map[string]any{"plan": "pro"})   // the document has plan "pro"
//
// On MySQL and MariaDB a scalar inside a nested array also matches, as
// JSON_CONTAINS decides (see docs/databases.md).
func JSONContains[V any](field *V, value any) Cond {
	doc, keys, f, model, err := jsonDoc(pointerTo(field))
	if err != nil {
		return Cond{err: err}
	}

	text, err := json.Marshal(value)
	if err != nil {
		return Cond{err: err}
	}

	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()

	var tree any
	if err := decoder.Decode(&tree); err != nil {
		return Cond{err: err}
	}

	return Cond{
		node: qb.JSONContains{
			Doc:       doc,
			Path:      keys,
			Text:      string(text),
			Value:     tree,
			Sensitive: f.Sensitive,
		},
		refs: model.Self(),
	}
}
