package ant

import (
	"bytes"
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDevelopmentCallerTrimmedFrames(t *testing.T) {
	module := func() string { return "myapp" }

	for _, name := range []string{"slices.Chunk[go.shape.[]example.com/app.Post]", "net/http.HandlerFunc.ServeHTTP"} {
		require.True(
			t,
			standardCaller(runtime.Frame{Function: name, File: "trimmed/file.go"}, module),
			name,
		)
	}

	for _, name := range []string{"main.main", "github.com/example/app/api.List", "myapp/repository.List"} {
		require.False(
			t,
			standardCaller(runtime.Frame{Function: name, File: "trimmed/file.go"}, module),
			name,
		)
	}
}

func TestDevelopmentColor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	require.False(t, developmentColor(new(bytes.Buffer)))

	reader, writer, err := os.Pipe()
	require.NoError(t, err)

	defer reader.Close()
	defer writer.Close()

	require.False(t, developmentColor(writer))

	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	require.NoError(t, err)

	defer device.Close()

	info, err := device.Stat()
	require.NoError(t, err)

	if info.Mode()&os.ModeCharDevice == 0 {
		t.Skip("null device is not reported as a character device")
	}

	require.True(t, developmentColor(device))
	t.Setenv("NO_COLOR", "1")
	require.False(t, developmentColor(device))
}
