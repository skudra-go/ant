package migrate

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	_ "modernc.org/sqlite"

	"github.com/skudra-go/ant/schema"
)

// slowOutput takes its time over a message, and tells when one has begun.
type slowOutput struct {
	begun   chan struct{}
	written string
}

func (o *slowOutput) Write(p []byte) (int, error) {
	close(o.begun)
	time.Sleep(100 * time.Millisecond)

	o.written += string(p)

	return len(p), nil
}

// lateLock is had only once the message about waiting for it has begun.
type lateLock struct {
	schema.Runner
	begun chan struct{}
}

func (l lateLock) Lock(
	context.Context,
	*schema.Dialect,
	*sql.Conn,
	string,
) (func(context.Context) error, error) {
	<-l.begun

	return func(context.Context) error { return nil }, nil
}

// plainNames leaves names as they are.
type plainNames struct{ schema.Names }

func (plainNames) Quote(name string) string { return name }

// The message about waiting for another migrator is written whole before the
// caller has its output back, however late the lock comes.
func TestWaitingMessageIsWrittenBeforeReturning(t *testing.T) {
	pool, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	out := &slowOutput{begun: make(chan struct{})}
	d := &schema.Dialect{Names: plainNames{}, Runner: lateLock{begun: out.begun}}
	e := &engine{
		pool:    pool,
		d:       d,
		history: history{d: d},
		config:  Config{Out: out},
	}

	require.NoError(t, e.locked(t.Context(), func(*sql.Conn) error { return nil }))
	require.Equal(t, "Waiting for another migrator to finish...\n", out.written)
}
