package secure

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

type Patient struct {
	SSN Value[string]
}

func TestSecureFormatting(t *testing.T) {
	p := Patient{SSN: New("123-45")}

	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d"} {
		got := fmt.Sprintf(format, p)
		assert.NotContains(t, got, "123-45", "format %s leaked plaintext: %s", format, got)
	}
}
