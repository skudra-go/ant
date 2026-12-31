package mysql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

// lockPoll is how often Lock asks again for a lock another migrator holds.
const lockPoll = 200 * time.Millisecond

// Lock takes the named lock of GET_LOCK, which lasts as long as conn's
// session, past any commit, and goes when the session ends. A name longer than
// the 64 characters GET_LOCK takes is shortened with a hash.
func (parts) Lock(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	name string,
) (func(context.Context) error, error) {
	if len(name) > maxIdentifier {
		sum := sha256.Sum256([]byte(name))
		name = name[:maxIdentifier-17] + "_" + hex.EncodeToString(sum[:8])
	}

	for {
		var locked sql.NullInt64
		if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", name).
			Scan(&locked); err != nil {
			return nil, err
		}

		if locked.Int64 == 1 {
			return func(ctx context.Context) error {
				_, err := conn.ExecContext(ctx, "SELECT RELEASE_LOCK(?)", name)

				return err
			}, nil
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

// DeferForeignKeys is an error: SET FOREIGN_KEY_CHECKS = 0 lets rows that
// break a key in, and nothing checks them afterwards. No change ant makes needs
// it, as MySQL alters a table in place.
func (parts) DeferForeignKeys(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
) (func(context.Context, schema.Querier) error, func(context.Context) error, error) {
	return nil, nil, schema.NoDeferral(d)
}

// Explain has nothing to add: the error's message already quotes the SQL near
// the failure, and gives its line.
func (parts) Explain(d *schema.Dialect, err error) schema.Failure { return schema.Failure{} }

// IsMissingTable reports a table that does not exist, error 1146.
func (parts) IsMissingTable(d *schema.Dialect, err error) bool {
	return dialect.StateOf(err) == "42P01"
}

// SessionReset is "": MySQL has no statement that undoes every setting, and a
// migration's SET lasts until the connection closes.
func (parts) SessionReset(d *schema.Dialect) string { return "" }

// LockTimeout sets how long a statement waits for a table's metadata lock, which
// is a year by default, and for a row's. They are the session's, in whole
// seconds, and go back to what they were.
func (parts) LockTimeout(
	d *schema.Dialect,
	timeout time.Duration,
	inTx bool,
) (set, restore string) {
	seconds := max(int64((timeout+time.Second-1)/time.Second), 1)

	return fmt.Sprintf(
			"SET @ant_lock_wait = @@SESSION.lock_wait_timeout, @ant_row_wait = @@SESSION.innodb_lock_wait_timeout, "+
				"SESSION lock_wait_timeout = %d, SESSION innodb_lock_wait_timeout = %d",
			seconds,
			seconds,
		),
		"SET SESSION lock_wait_timeout = @ant_lock_wait, SESSION innodb_lock_wait_timeout = @ant_row_wait"
}

// HasSchema looks the schema up, which MySQL calls a database. It lists only
// those the user has a right on.
func (parts) HasSchema(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	name string,
) (bool, error) {
	var found bool

	err := queryRow(
		ctx,
		q,
		[]any{&found},
		"SELECT EXISTS (SELECT 1 FROM information_schema.schemata WHERE schema_name = "+
			literal(name)+")",
	)

	return found, err
}

// Database returns the database the connection uses.
func (p parts) Database(ctx context.Context, d *schema.Dialect, q schema.Querier) (string, error) {
	var name sql.NullString
	if err := queryRow(ctx, q, []any{&name}, "SELECT DATABASE()"); err != nil {
		return "", err
	}

	if !name.Valid {
		return "", errors.New(
			"mysql: the connection has no database: name one in the data source name",
		)
	}

	return name.String, nil
}

// Wipe drops each named schema, which MySQL calls a database, and makes it
// again. The default one is the connection's own, which it keeps: its tables,
// views, routines and events are dropped one by one, with foreign key checks
// off, and then as they were. That is so when it is named as well, since a
// connection whose database is dropped has none after it. The checks are off
// for the other schemas too, as a key can point from one into another. The
// statements must run in order on q's connection, as the setting is the
// session's.
func (p parts) Wipe(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	schemas []string,
) ([]string, error) {
	var (
		checks     int64
		current    sql.NullString
		ignoreCase bool
	)

	err := queryRow(
		ctx,
		q,
		[]any{&checks, &current, &ignoreCase},
		"SELECT @@foreign_key_checks, DATABASE(), @@lower_case_table_names <> 0",
	)
	if err != nil {
		return nil, err
	}

	out := []string{"SET FOREIGN_KEY_CHECKS = 0"}
	wiped := false

	for _, name := range schemas {
		own := name == "" || current.Valid &&
			(name == current.String || ignoreCase && strings.EqualFold(name, current.String))

		if !own {
			out = append(
				out,
				"DROP SCHEMA IF EXISTS "+d.Quote(name),
				"CREATE SCHEMA "+d.Quote(name),
			)

			continue
		}

		if wiped {
			continue
		}

		wiped = true

		statements, err := p.wipeCurrent(ctx, d, q)
		if err != nil {
			return nil, err
		}

		out = append(out, statements...)
	}

	return append(out, fmt.Sprintf("SET FOREIGN_KEY_CHECKS = %d", checks)), nil
}

func (p parts) wipeCurrent(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT 'table', table_name, table_type FROM information_schema.tables
		WHERE table_schema = DATABASE()
		UNION ALL
		SELECT 'routine', routine_name, routine_type FROM information_schema.routines
		WHERE routine_schema = DATABASE()
		UNION ALL
		SELECT 'event', event_name, '' FROM information_schema.events
		WHERE event_schema = DATABASE()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var views, tables, others []string

	for rows.Next() {
		var kind, name, what string
		if err := rows.Scan(&kind, &name, &what); err != nil {
			return nil, err
		}

		switch {
		case kind == "event":
			others = append(others, "DROP EVENT IF EXISTS "+d.Quote(name))
		case kind == "routine":
			others = append(
				others,
				"DROP "+what+" IF EXISTS "+d.Quote(name),
			) // PROCEDURE or FUNCTION
		case what == "VIEW":
			views = append(views, "DROP VIEW IF EXISTS "+d.Quote(name))
		case what == "SEQUENCE": // MariaDB's
			others = append(others, "DROP SEQUENCE IF EXISTS "+d.Quote(name))
		default:
			tables = append(tables, "DROP TABLE IF EXISTS "+d.Quote(name))
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return slices.Concat(views, tables, others), nil
}

func queryRow(ctx context.Context, q schema.Querier, into []any, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}

		return sql.ErrNoRows
	}

	if err := rows.Scan(into...); err != nil {
		return err
	}

	return rows.Close()
}
