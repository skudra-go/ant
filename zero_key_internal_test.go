package ant

import (
	"errors"
	"strings"
	"testing"
	"unsafe"

	"github.com/google/uuid"

	"github.com/skudra-go/ant/internal/meta"
)

type (
	zeroUUID struct {
		ID uuid.UUID
	}
	zeroText struct {
		ID string
	}
	zeroArray struct {
		ID [16]byte
	}
	zeroCode struct {
		ID code
	}
	code string
)

// The message names the field and its type once, and suggests a generator that
// fits the type: a UUID that sorts by time for a 16-byte key or a string, and a
// function of the key's type otherwise (#354).
func TestZeroKeyMessageFitsTheKey(t *testing.T) {
	for _, c := range []struct {
		name  string
		err   error
		field string
		fn    string
	}{
		{
			"uuid.UUID",
			zeroKeyOf(&zeroUUID{}),
			"zeroUUID.ID is the zero uuid.UUID",
			"ant.GenerateKey(b, &<probe>.ID, ids.UUIDv7[uuid.UUID])",
		},
		{
			"string",
			zeroKeyOf(&zeroText{}),
			"zeroText.ID is the zero string",
			"ant.GenerateKey(b, &<probe>.ID, ids.UUID)",
		},
		{
			"[16]byte",
			zeroKeyOf(&zeroArray{}),
			"zeroArray.ID is the zero [16]uint8",
			"ant.GenerateKey(b, &<probe>.ID, ids.UUIDv7[[16]uint8])",
		},
		{
			"another type",
			zeroKeyOf(&zeroCode{}),
			"zeroCode.ID is the zero ant.code",
			"ant.GenerateKey(b, &<probe>.ID, fn), where fn returns a new ant.code",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !errors.Is(c.err, ErrZeroKey) {
				t.Fatalf("got %v, want ErrZeroKey", c.err)
			}

			message := c.err.Error()

			for _, want := range []string{c.field, c.fn, "default=gen_random_uuid()"} {
				if !strings.Contains(message, want) {
					t.Errorf("%q\nlacks %q", message, want)
				}
			}

			if n := strings.Count(message, "nothing generates it"); n != 1 {
				t.Errorf("%q\nsays \"nothing generates it\" %d times", message, n)
			}

			if strings.Contains(message, "uuid.New") {
				t.Errorf("%q\nsuggests a random UUID", message)
			}
		})
	}
}

func zeroKeyOf[T any](entity *T) error {
	return zeroKey(meta.Of[T](), unsafe.Pointer(entity))
}
