package meta

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The JSON path recorded on a Field is the path encoding/json writes for the
// same struct. The walk must accumulate the json prefix through every nested
// level instead of replacing it (review on #362, inline at meta.go:1823 and
// meta.go:1845).

// JSONPathGeo is the untagged anonymous level inside JSONPathAddr;
// encoding/json promotes its fields, so Zip sits directly under "addr".
type JSONPathGeo struct {
	Zip string `json:"zip"`
}

// JSONPathAddr embeds JSONPathGeo untagged and declares its own tagged City.
type JSONPathAddr struct {
	JSONPathGeo
	City string `json:"city"`
}

// JSONPathDeep puts the tagged anonymous Addr under the json name "addr".
type JSONPathDeep struct {
	ID           int64 `json:"id"`
	JSONPathAddr `json:"addr"`
}

// JSONPathHomeStreet is the struct behind an explicit ant:"embedded" named
// field that also carries a json tag.
type JSONPathHomeStreet struct {
	Street string `json:"street"`
}

// JSONPathHome names the embedded struct field Home; encoding/json nests it
// under "home" even though ant promotes its columns into the parent table.
type JSONPathHome struct {
	Home JSONPathHomeStreet `json:"home" ant:"embedded"`
}

// TestFieldJSONPathFollowsNesting asserts the recorded JSON names through the
// three-level tagged/untagged anonymous shape and the ant:"embedded" shape.
func TestFieldJSONPathFollowsNesting(t *testing.T) {
	cases := []struct {
		name  string
		model *Model
		want  map[string]string // leaf Go field name -> JSON path
		json  any               // a zero value to cross-check against encoding/json
	}{
		{
			name:  "three levels with an untagged middle embedding",
			model: Of[JSONPathDeep](),
			want: map[string]string{
				"ID":   "id",
				"Zip":  "addr.zip",
				"City": "addr.city",
			},
			json: JSONPathDeep{},
		},
		{
			name:  "explicit ant embedded named field keeps its json nesting",
			model: Of[JSONPathHome](),
			want: map[string]string{
				"Street": "home.street",
			},
			json: JSONPathHome{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.model.Err(); err != nil {
				t.Fatalf("model build failed: %v", err)
			}

			got := make(map[string]string, len(tc.model.Fields))

			for _, f := range tc.model.Fields {
				got[f.Short] = f.JSON
			}

			for short, wantJSON := range tc.want {
				if got[short] != wantJSON {
					t.Errorf(
						"Field %s JSON = %q, want %q (all: %v)",
						short,
						got[short],
						wantJSON,
						got,
					)
				}
			}

			// Oracle: the same paths must exist in encoding/json's output.
			var decoded map[string]any

			raw, err := json.Marshal(tc.json)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}

			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("json.Unmarshal %s: %v", raw, err)
			}

			for _, wantJSON := range tc.want {
				if !jsonPathExists(decoded, wantJSON) {
					t.Errorf("encoding/json output %s has no path %q", raw, wantJSON)
				}
			}
		})
	}
}

// jsonPathExists walks a decoded JSON object along a dotted path.
func jsonPathExists(v map[string]any, path string) bool {
	current := any(v)

	for _, segment := range splitJSONPath(path) {
		obj, ok := current.(map[string]any)
		if !ok {
			return false
		}

		next, ok := obj[segment]
		if !ok {
			return false
		}

		current = next
	}

	return true
}

// splitJSONPath splits a dotted JSON path. Paths in this test contain no
// escaped dots.
func splitJSONPath(path string) []string {
	var out []string

	start := 0

	for i := 0; i < len(path); i++ {
		if path[i] == '.' {
			out = append(out, path[start:i])
			start = i + 1
		}
	}

	return append(out, path[start:])
}

// A tag name encoding/json reads as written is the key. One with a character
// it reserves is refused, since encoding/json has read such a name more than
// one way, and so is one it escapes or one that starts with -, which databases
// read differently. The tags are built at run time: staticcheck reports
// them in a struct literal, which is what makes them worth testing (#521).
func TestJSONMemberTagNames(t *testing.T) {
	member := func(tag string) (string, bool, error) {
		sf := reflect.StructOf([]reflect.StructField{{
			Name: "F",
			Type: reflect.TypeFor[string](),
			Tag:  reflect.StructTag(tag),
		}}).Field(0)

		key, _, written, err := jsonMember(sf)

		return key, written, err
	}

	for tag, want := range map[string]string{
		`json:"a b.c"`:      "a b.c",
		`json:",omitempty"`: "F",
	} {
		key, written, err := member(tag)
		if err != nil || !written || key != want {
			t.Errorf("%s: got %q, %v, %v; want %q", tag, key, written, err, want)
		}
	}

	for _, tag := range []string{
		`json:"it's"`,
		`json:"back\\slash"`,
		`json:"-,"`,
		`json:"-1"`,
		`json:"a<b"`,
		`json:"a>b"`,
		`json:"a&b"`,
		"json:\"a\u2028b\"",
		"json:\"a\u2029b\"",
	} {
		if _, _, err := member(tag); err == nil {
			t.Errorf("%s: no error", tag)
		}
	}

	if _, written, _ := member(`json:"-"`); written {
		t.Errorf(`json:"-" is written`)
	}
}
