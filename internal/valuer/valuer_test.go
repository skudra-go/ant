package valuer

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

type byValue string

func (b byValue) Value() (driver.Value, error) { return "v:" + string(b), nil }

type byPointer string

func (b *byPointer) Value() (driver.Value, error) {
	if b == nil {
		return "none", nil
	}

	return "p:" + string(*b), nil
}

type failing struct{}

var errFailing = errors.New("failing")

func (failing) Value() (driver.Value, error) { return nil, errFailing }

type unguarded struct{ s *string }

func (u *unguarded) Value() (driver.Value, error) { return *u.s, nil }

func TestOf(t *testing.T) {
	v, p := byValue("a"), byPointer("b")

	for _, c := range []struct{ given, want any }{
		{nil, nil},
		{7, 7},
		{(*int)(nil), (*int)(nil)},
		{v, "v:a"},
		{&v, "v:a"},
		{(*byValue)(nil), nil},
		{&p, "p:b"},
		{(*byPointer)(nil), "none"}, // its method takes a nil pointer
		{p, p},                      // only its pointer converts itself
	} {
		got, err := Of(c.given)
		require.NoError(t, err)
		require.Equal(t, c.want, got, "%#v", c.given)
	}

	_, err := Of(failing{})
	require.ErrorIs(t, err, errFailing)
}

func TestOfZero(t *testing.T) {
	for _, c := range []struct {
		given any
		want  any
		says  bool
	}{
		{byValue(""), "v:", true},
		{byPointer(""), "p:", true},
		{7, nil, false},
		{failing{}, nil, false},
		{unguarded{}, nil, false}, // its method panics on it
	} {
		got, says := OfZero(reflect.TypeOf(c.given))
		require.Equal(t, c.says, says, "%#v", c.given)
		require.Equal(t, c.want, got, "%#v", c.given)
	}
}
