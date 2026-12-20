package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"time"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/schema"
)

// lockTimeoutVariable sets the lock timeout where a command's flags are out of
// reach, as in a deployment.
const lockTimeoutVariable = "ANT_LOCK_TIMEOUT"

// readLockTimeout returns the Config.LockTimeout that the flag asks for, or the
// variable, or the program's own.
func readLockTimeout(given string, configured time.Duration) (time.Duration, error) {
	source := "--lock-timeout"

	if given == "" {
		source, given = lockTimeoutVariable, os.Getenv(lockTimeoutVariable)
	}

	if given == "" {
		return configured, nil
	}

	timeout, err := time.ParseDuration(given)
	if err != nil || timeout < 0 {
		return 0, fmt.Errorf(
			"%s is %q: give a time with its unit, such as 30s or 2m, or 0 for no limit",
			source,
			given,
		)
	}

	if timeout == 0 {
		return -1, nil
	}

	return timeout, nil
}

// lockLimit returns how long a statement waits for a lock, or 0 for no limit. A
// migration in a transaction has a limit by default, since it rolls back and can
// run again. One outside would be left partway, for a person to finish, so it
// has only a limit that was asked for.
func (e *engine) lockLimit(inTx bool) time.Duration {
	switch timeout := e.config.LockTimeout; {
	case timeout > 0:
		return timeout
	case timeout == 0 && inTx:
		return DefaultLockTimeout
	}

	return 0
}

// lockTimeout returns the statements that set the limit and take it off, or
// none if there is no limit, or the dialect has no such setting.
func (e *engine) lockTimeout(inTx bool) (set, restore string) {
	runner, ok := e.d.Runner.(schema.LockTimeouter)
	limit := e.lockLimit(inTx)

	if !ok || limit == 0 {
		return "", ""
	}

	return runner.LockTimeout(e.d, limit, inTx)
}

// limitLocks sets the limit for a migration that runs outside a transaction, and
// returns what takes it off conn again after any migration, as conn goes back to
// the application's pool.
func (e *engine) limitLocks(
	ctx context.Context,
	conn *sql.Conn,
	plain bool,
) (release func() error, err error) {
	set, restore := e.lockTimeout(!plain)

	if plain && set != "" {
		if _, err := conn.ExecContext(ctx, set); err != nil {
			return nil, fmt.Errorf("ant: set the lock timeout: %w", err)
		}
	}

	return func() error {
		if restore == "" {
			return nil
		}

		// It runs whatever happened, and even once the context has ended.
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), restore); err != nil {
			return fmt.Errorf("ant: take the lock timeout off: %w", err)
		}

		return nil
	}, nil
}

// lockAdvice adds to the error of a statement that gave up on a lock how long it
// waited, and what changes that.
func (e *engine) lockAdvice(err error, inTx bool) error {
	set, _ := e.lockTimeout(inTx)
	if set == "" || ant.SQLState(err) != "55P03" {
		return err
	}

	return fmt.Errorf(
		"%w\n\n  It waited %s for a lock that another session holds. Run up again once that session is done, "+
			"or set how long to wait: --lock-timeout 1m, or 0 for no limit (%s, or Config.LockTimeout in code)",
		err,
		e.lockLimit(inTx),
		lockTimeoutVariable,
	)
}
