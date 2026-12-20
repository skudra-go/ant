package meta_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/qb"
)

type jsonGeo struct {
	Lat float64 `json:"lat"`
}

type jsonTagged struct {
	Code string `json:"code"`
}

type jsonNode struct {
	Name string    `json:"name"`
	Next *jsonNode `json:"next"`
}

type jsonDoc struct {
	jsonGeo
	jsonTagged `json:"tagged"`
	*jsonNode

	Spaced   int64 `json:"a b.c"`
	Untagged bool
	When     time.Time `json:"when"`
	Raw      []byte    `json:"raw"`
	Nick     *string   `json:"nick"`
	Inner    struct {
		Deep uint8 `json:"deep"`
	} `json:"inner"`
	Skipped string `json:"-"`
	Count   int    `json:"count,string"`
}

type jsonModel struct {
	ID    int64
	Doc   ant.JSON[jsonDoc]
	Maybe ant.JSON[*jsonGeo]
	Extra *ant.JSON[jsonTagged]
}

// The path of a probe into a JSON column is the one encoding/json writes the
// value under: promoted fields of an untagged embedded struct, a tagged one's
// name, a tag name it ignores replaced by the Go name, and pointers followed.
func TestJSONProbePaths(t *testing.T) {
	p := meta.Probe[jsonModel]()

	cases := []struct {
		name string
		ref  meta.Ref
		keys []string
		as   qb.JSONType
	}{
		{"promoted", resolve(&p.Doc.V.Lat), []string{"lat"}, qb.JSONFloat},
		{"tagged embedded", resolve(&p.Doc.V.Code), []string{"tagged", "code"}, qb.JSONText},
		{"embedded pointer", resolve(&p.Doc.V.Name), []string{"name"}, qb.JSONText},
		{"space and dot", resolve(&p.Doc.V.Spaced), []string{"a b.c"}, qb.JSONInteger},
		{"untagged", resolve(&p.Doc.V.Untagged), []string{"Untagged"}, qb.JSONBool},
		{"time", resolve(&p.Doc.V.When), []string{"when"}, qb.JSONTime},
		{"bytes", resolve(&p.Doc.V.Raw), []string{"raw"}, qb.JSONText},
		{"pointer", resolve(&p.Doc.V.Nick), []string{"nick"}, qb.JSONText},
		{
			"anonymous struct",
			resolve(&p.Doc.V.Inner.Deep),
			[]string{"inner", "deep"},
			qb.JSONInteger,
		},
		{
			"recursive",
			resolve(&p.Doc.V.Next.Next.Name),
			[]string{"next", "next", "name"},
			qb.JSONText,
		},
		{"the value", resolve(&p.Doc.V), nil, qb.JSONDocument},
		{"a value behind a pointer", resolve(&p.Maybe.V.Lat), []string{"lat"}, qb.JSONFloat},
		{"a column behind a pointer", resolve(&p.Extra.V.Code), []string{"code"}, qb.JSONText},
		{"an object", resolve(&p.Doc.V.Inner), []string{"inner"}, qb.JSONDocument},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.NoError(t, c.ref.Err)
			require.NotNil(t, c.ref.Field)
			require.NotNil(t, c.ref.Field.JSONPath)
			require.Equal(t, c.keys, c.ref.Field.JSONPath.Keys)
			require.Equal(t, c.as, c.ref.Field.JSONPath.As)

			require.Contains(
				t,
				[]string{"doc", "maybe", "extra"},
				c.ref.Field.JSONPath.Column.Column,
			)
		})
	}

	t.Run("the keys are the ones encoding/json writes", func(t *testing.T) {
		text, err := json.Marshal(jsonDoc{jsonNode: &jsonNode{}})
		require.NoError(t, err)

		for _, key := range []string{`"lat"`, `"tagged":{"code"`, `"name"`, `"a b.c"`, `"Untagged"`} {
			require.Contains(t, string(text), key)
		}
	})

	t.Run("the column itself is the column", func(t *testing.T) {
		ref := resolve(&p.Doc)
		require.Nil(t, ref.Field.JSONPath)
	})

	t.Run("resolving twice gives the same field", func(t *testing.T) {
		require.Same(t, resolve(&p.Doc.V.Lat).Field, resolve(&p.Doc.V.Lat).Field)
	})

	t.Run("refused", func(t *testing.T) {
		for name, ref := range map[string]meta.Ref{
			`json:"-"`:       resolve(&p.Doc.V.Skipped),
			`json:",string"`: resolve(&p.Doc.V.Count),
		} {
			require.Error(t, ref.Err, name)
			require.Nil(t, ref.Field, name)
		}

		require.ErrorContains(t, resolve(&p.Doc.V.Skipped).Err, "Doc.V.Skipped")
	})

	t.Run("a recursive type ends", func(t *testing.T) {
		n := p.Doc.V.jsonNode

		depth := 0

		for n != nil {
			depth++
			n = n.Next
		}

		require.Less(t, depth, 10)
		require.Positive(t, depth)
	})

	t.Run("a pointer the probe follows is not a column", func(t *testing.T) {
		ref := resolve(&p.Doc.V.Next)
		require.NoError(t, ref.Err)
		require.Equal(t, qb.JSONDocument, ref.Field.JSONPath.As)
		require.True(t, strings.HasSuffix(ref.Field.Name, ".Next"), ref.Field.Name)
	})
}

func resolve[V any](ptr *V) meta.Ref {
	ref, _ := meta.Resolve(ptr)

	return ref
}
