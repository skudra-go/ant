package value_handling

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Sheet holds any document.
type Sheet struct {
	ID   int64
	Body ant.JSON[any]
}

func (Sheet) Configure(b *ant.ModelBuilder[Sheet]) { b.Table("conf_sheets") }

type SheetDB struct {
	ant.Context
	Sheets ant.Table[Sheet]
}

var Sheets = ant.Fields[Sheet]()

// holds is what JSONContains promises, which is PostgreSQL's @>: an object holds
// an object whose members it holds, an array holds an array each of whose
// elements one of its own holds, and a scalar holds an equal one. Top is the
// document itself, where an array also holds a scalar that is an element of it.
//
// With loose set it is JSON_CONTAINS of MySQL and MariaDB, where an array at any
// depth holds what one of its elements does, unless that is an array too
// (decision 218).
func holds(loose bool, doc, want any, top bool) bool {
	if _, isArray := want.([]any); loose && !isArray {
		if array, ok := doc.([]any); ok {
			return anyHolds(loose, array, want)
		}
	}

	switch want := want.(type) {
	case map[string]any:
		object, ok := doc.(map[string]any)
		if !ok {
			return false
		}

		for k, v := range want {
			if member, ok := object[k]; !ok || !holds(loose, member, v, false) {
				return false
			}
		}

		return true
	case []any:
		array, ok := doc.([]any)
		if !ok {
			return false
		}

		for _, v := range want {
			if !anyHolds(loose, array, v) {
				return false
			}
		}

		return true
	}

	if array, ok := doc.([]any); ok {
		return top && anyHolds(loose, array, want)
	}

	return doc == want
}

func anyHolds(loose bool, array []any, want any) bool {
	for _, element := range array {
		if holds(loose, element, want, false) {
			return true
		}
	}

	return false
}

// JSONContains finds the documents it promises on every database, however deep
// the arrays and objects in them are.
func TestJSONContainsAgrees(t *testing.T) {
	documents := []string{
		`{}`,
		`[]`,
		`{"a": 1}`,
		`{"a": "1"}`,
		`{"a": null}`,
		`{"a": true, "b": false}`,
		`{"a": [1, 2, "x"]}`,
		`{"a": [[1, 2], [3]]}`,
		`{"a": [{"b": 1}, {"b": 2, "c": [1, {"d": "x"}]}]}`,
		`{"a": {"b": {"c": [true, null]}}}`,
		`{"a": [[{"b": [5]}], []]}`,
		`[1, "x", true, null]`,
		`[[1, 2], {"a": 1}]`,
		`[{"a": [{"b": "x"}, {"b": "y"}]}]`,
		`{"k.1": {"it's": ["q\"", "\\"]}}`,
	}

	wanted := []string{
		`{}`,
		`[]`,
		`1`,
		`"1"`,
		`"x"`,
		`true`,
		`false`,
		`null`,
		`2`,
		`{"a": 1}`,
		`{"a": "1"}`,
		`{"a": null}`,
		`{"a": true}`,
		`{"b": false}`,
		`{"c": 1}`,
		`{"a": {}}`,
		`{"a": []}`,
		`{"a": [1]}`,
		`{"a": ["x", 2]}`,
		`{"a": [[1]]}`,
		`{"a": [[2, 1], [3]]}`,
		`{"a": [[4]]}`,
		`{"a": [{"b": 1}]}`,
		`{"a": [{"b": 1, "c": []}]}`,
		`{"a": [{"b": 2, "c": [{"d": "x"}]}]}`,
		`{"a": [{"c": [{"d": "y"}]}]}`,
		`{"a": {"b": {"c": [null]}}}`,
		`{"a": {"b": {"c": [false]}}}`,
		`{"a": [[{"b": [5]}]]}`,
		`{"a": [[{"b": [6]}]]}`,
		`[1]`,
		`["x", true]`,
		`[null]`,
		`[false]`,
		`[[2]]`,
		`[{"a": 1}]`,
		`[{"a": [{"b": "y"}]}]`,
		`[{"a": [{"b": "x"}, {"b": "z"}]}]`,
		`{"k.1": {"it's": ["q\""]}}`,
		`{"k.1": {"it's": ["\\"]}}`,
		`{"k.1": {"it's": ["q"]}}`,
	}

	decode := func(text string) any {
		var out any
		require.NoError(t, json.Unmarshal([]byte(text), &out), text)

		return out
	}

	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		_, err := target.DB.ExecContext(
			ctx,
			fmt.Sprintf(
				"CREATE TABLE conf_sheets (id BIGINT PRIMARY KEY, body %s NOT NULL)",
				ant.JSON[any]{}.ColumnType(target.Name),
			),
		)
		require.NoError(t, err)

		db, err := ant.Open[SheetDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		sheets := make([]*Sheet, len(documents))

		for i, text := range documents {
			sheets[i] = &Sheet{ID: int64(i + 1), Body: ant.JSON[any]{V: decode(text)}}
		}

		_, err = db.Sheets.InsertMany(ctx, sheets)
		require.NoError(t, err)

		loose := target.Name == "mysql" || target.Name == "mariadb"

		for _, text := range wanted {
			if target.Name == "mariadb" && text == `{"a": [[1]]}` {
				continue // MariaDB finds it in {"a": [1]} as well
			}

			want := decode(text)

			var expected []string

			for _, doc := range documents {
				if holds(loose, decode(doc), want, true) {
					expected = append(expected, doc)
				}
			}

			ids, err := ant.Pluck(
				ctx,
				db.Sheets.Where(ant.JSONContains(&Sheets.Body, want)).OrderBy(&Sheets.ID),
				&Sheets.ID,
			)
			if err != nil {
				t.Errorf("%s: %v", text, err)

				continue
			}

			var got []string

			for _, id := range ids {
				got = append(got, documents[id-1])
			}

			if fmt.Sprint(expected) != fmt.Sprint(got) {
				t.Errorf("documents that contain %s:\n  got  %q\n  want %q", text, got, expected)
			}
		}
	})
}
