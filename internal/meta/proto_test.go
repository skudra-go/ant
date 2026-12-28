package meta

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The well-known types are told by their package, which ant doesn't import.
func TestAdviceForWellKnownMessages(t *testing.T) {
	for _, c := range []struct{ pkg, name, want string }{
		{"timestamppb", "Timestamp", "time.Time"},
		{"durationpb", "Duration", "time.Duration"},
		{"wrapperspb", "StringValue", "*string"},
		{"wrapperspb", "UInt32Value", "*uint32"},
		{"wrapperspb", "DoubleValue", "*float64"},
		{"wrapperspb", "FloatValue", "*float32"},
		{"wrapperspb", "BytesValue", "[]byte"},
		{"structpb", "Struct", "ant.JSON"},
		{"", "Address", "a model of your own"},
	} {
		require.Contains(t, adviceFor(c.pkg, c.name), c.want, c.name)
	}
}
