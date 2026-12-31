package ant

import (
	"database/sql"
	"database/sql/driver"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsNull(t *testing.T) {
	var (
		nilBytes []byte
		addr     netip.Addr
		prefix   netip.Prefix
	)

	validAddr := netip.MustParseAddr("10.0.0.1")
	validPrefix := netip.MustParsePrefix("10.0.0.0/24")

	cases := []struct {
		name string
		v    any
		want bool
	}{
		{"nil interface", nil, true},
		{"nil pointer", (*int)(nil), true},
		{"nil byte slice", nilBytes, true},
		{"named nil byte slice", namedBytes(nil), true},
		{"empty non-nil byte slice is a value", []byte{}, false},
		{"non-nil byte slice", []byte("abc"), false},
		{"zero netip.Addr", addr, true},
		{"valid netip.Addr", validAddr, false},
		{"zero netip.Prefix", prefix, true},
		{"valid netip.Prefix", validPrefix, false},
		{"pointer to a zero netip.Addr", &addr, true},
		{"pointer to a valid netip.Addr", &validAddr, false},
		{"nil pointer to a netip.Addr", (*netip.Addr)(nil), true},
		{"pointer to a zero netip.Prefix", &prefix, true},
		{"pointer to a valid netip.Prefix", &validPrefix, false},
		{"invalid sql.Null of an address", sql.Null[netip.Addr]{V: validAddr}, true},
		{"sql.Null of a zero netip.Addr", sql.Null[netip.Addr]{Valid: true}, true},
		{"sql.Null of a valid netip.Addr", sql.Null[netip.Addr]{V: validAddr, Valid: true}, false},
		{"sql.Null of a pointer to a zero", sql.Null[*netip.Addr]{V: &addr, Valid: true}, true},
		{"sql.Null of a zero netip.Prefix", sql.Null[netip.Prefix]{Valid: true}, true},
		{
			"sql.Null of a pointer to a prefix",
			sql.Null[*netip.Prefix]{V: &validPrefix, Valid: true},
			false,
		},
		{"nil map", map[string]any(nil), true},
		{"empty map is a value", map[string]any{}, false},
		{"nil []string", []string(nil), true},
		{"nil slice that converts itself", JSON[[]string]{}, false},
		{"nil slice whose pointer converts itself", pointerParts(nil), true},
		{"nil byte slice whose pointer converts itself", pointerBytes(nil), false},
		{"string is a value", "x", false},
		{"int is a value", 0, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isNull(tc.v))
		})
	}
}

type namedBytes []byte

type pointerParts []string

func (p *pointerParts) Value() (driver.Value, error) { return strings.Join(*p, ","), nil }

type pointerBytes []byte

func (p *pointerBytes) Value() (driver.Value, error) { return string(*p), nil }
