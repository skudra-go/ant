package valuer_test

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/valuer"
)

type (
	stored  [16]byte
	pointed [16]byte
	failing [16]byte
	plain   [16]byte
	short   [8]byte
)

func (s stored) Value() (driver.Value, error)   { return s[:], nil }
func (p *pointed) Value() (driver.Value, error) { return p[:], nil }
func (failing) Value() (driver.Value, error)    { return nil, errors.New("no value") }
func (s short) Value() (driver.Value, error)    { return s[:], nil }

func TestBytes16(t *testing.T) {
	for want, types := range map[bool][]reflect.Type{
		true: {reflect.TypeFor[stored](), reflect.TypeFor[pointed]()},
		false: {
			reflect.TypeFor[uuid.UUID](),
			reflect.TypeFor[failing](),
			reflect.TypeFor[plain](),
			reflect.TypeFor[short](),
			reflect.TypeFor[string](),
		},
	} {
		for _, typ := range types {
			require.Equal(t, want, valuer.Bytes16(typ), typ.String())
		}
	}
}
