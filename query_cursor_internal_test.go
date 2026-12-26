package ant

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/meta"
)

type (
	cursorBytes struct{ raw string } // scans bytes, stores text
	cursorBlind struct{ n int64 }    // its Scan loses the value
	cursorAt    struct{ at time.Time }
)

func (c cursorBytes) Value() (driver.Value, error) { return c.raw, nil }

func (c *cursorBytes) Scan(src any) error {
	raw, ok := src.([]byte)
	if !ok {
		return errors.New("bytes only")
	}

	c.raw = string(raw)

	return nil
}

func (c cursorBlind) Value() (driver.Value, error) { return c.n, nil }
func (c *cursorBlind) Scan(any) error              { return nil }

func (c cursorAt) Value() (driver.Value, error) { return c.at, nil }

func (c *cursorAt) Scan(src any) error {
	c.at, _ = src.(time.Time)

	return nil
}

func TestCursorValue(t *testing.T) {
	at := time.Date(2026, 12, 25, 1, 2, 3, 456789000, time.FixedZone("", 7200))

	// The common types keep the text they always had, so a cursor given out before
	// an update is still read.
	for _, tt := range []struct {
		value any
		text  string
	}{
		{int64(7), `7`},
		{"a", `"a"`},
		{1.5, `1.5`},
		{(*string)(nil), `null`},
		{at, `"2026-12-25T01:02:03.456789+02:00"`},
		{cursorBytes{"b"}, `{"ant_bytes":"Yg=="}`},
		{&cursorBytes{"b"}, `{"ant_bytes":"Yg=="}`},
		{cursorAt{at}, `{"ant_time":"2026-12-25T01:02:03.456789+02:00"}`},
	} {
		f := &meta.Field{Short: "F", Type: reflect.TypeOf(tt.value)}

		text, err := cursorValue(f, tt.value)
		require.NoError(t, err)
		require.JSONEq(t, tt.text, string(text))

		back, err := parseCursorValue(f, text)
		require.NoError(t, err)
		require.True(t, sameStored(f, tt.value, back), "%#v", back)
	}

	_, err := cursorValue(
		&meta.Field{Short: "F", Type: reflect.TypeFor[cursorBlind]()},
		cursorBlind{3},
	)
	require.ErrorIs(t, err, ErrCursor)
	require.ErrorContains(t, err, "F is a ant.cursorBlind")

	_, err = parseCursorValue(
		&meta.Field{Short: "F", Type: reflect.TypeFor[int64]()},
		json.RawMessage(`{"ant_int":3}`))
	require.Error(t, err, "only a type that scans has a database form")
}
