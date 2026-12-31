package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

// Split separates a script into statements at the semicolons outside quotes,
// comments, and the BEGIN ... END body of a CREATE TRIGGER.
func (parts) Split(d *schema.Dialect, script string) []string {
	var out []string

	start := 0
	trigger, body, cases := false, 0, 0
	words := 0

	flush := func(end int) {
		statement := strings.TrimSpace(script[start:end])
		if len(tokens(statement)) > 0 {
			out = append(out, statement)
		}

		trigger, body, cases, words = false, 0, 0, 0
	}

	for i := 0; i < len(script); {
		c := script[i]

		switch {
		case c == '\'' || c == '"' || c == '`':
			i = skipQuoted(script, i, c)
		case c == '[':
			if end := strings.IndexByte(script[i:], ']'); end >= 0 {
				i += end + 1
			} else {
				i = len(script)
			}
		case strings.HasPrefix(script[i:], "--"):
			i = skipLine(script, i)
		case strings.HasPrefix(script[i:], "/*"):
			i = skipBlock(script, i)
		case c == ';' && body == 0:
			flush(i)
			i++
			start = i
		case isWord(c):
			end := i
			for end < len(script) && isWord(script[end]) {
				end++
			}

			word := strings.ToUpper(script[i:end])
			words++

			switch {
			case word == "TRIGGER" && words <= 4: // CREATE [TEMP] TRIGGER
				trigger = true
			case trigger && word == "BEGIN":
				body++
			case body > 0 && word == "CASE":
				cases++
			case body > 0 && word == "END" && cases > 0:
				cases--
			case body > 0 && word == "END":
				body--
			}

			i = end
		default:
			i++
		}
	}

	flush(len(script))

	return out
}

// ImplicitCommit is false: SQLite runs DDL in a transaction.
func (parts) ImplicitCommit(d *schema.Dialect, statement string) bool { return false }

// The migration lock is a row in a table of its own, as SQLite has no lock
// that lasts as long as a connection. The row is a lease: it says when it ends,
// and the holder moves the end on while it works, so a migrator that dies
// leaves a lock that others take once it has run out.
const (
	lockTable = "ant_migration_lock"
	lease     = 60 * time.Second
	renew     = 10 * time.Second
	lockPoll  = 200 * time.Millisecond
)

// Lock takes the lease named name, waiting while another migrator holds it,
// until ctx ends. The lease is renewed on conn every few seconds until release
// runs. A renewal that conn runs inside a migration's transaction commits with
// it, which is when another migrator could first see it: SQLite lets one
// writer at a time.
func (parts) Lock(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	name string,
) (func(context.Context) error, error) {
	_, err := execWaiting(ctx, conn, "CREATE TABLE IF NOT EXISTS "+d.Quote(lockTable)+
		" (name text NOT NULL PRIMARY KEY, owner text NOT NULL, expires_at integer NOT NULL)")
	if err != nil {
		return nil, err
	}

	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}

	owner := hex.EncodeToString(id[:])
	seconds := int64(lease / time.Second)

	take := "INSERT INTO " + d.Quote(
		lockTable,
	) + " (name, owner, expires_at) VALUES (?, ?, unixepoch() + ?) " +
		"ON CONFLICT (name) DO UPDATE SET owner = excluded.owner, expires_at = excluded.expires_at " +
		"WHERE " + d.Quote(
		lockTable,
	) + ".expires_at < unixepoch()"

	for {
		result, err := execWaiting(ctx, conn, take, name, owner, seconds)
		if err != nil {
			return nil, err
		}

		if n, err := result.RowsAffected(); err != nil {
			return nil, err
		} else if n == 1 {
			break
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}

	stop := make(chan struct{})
	stopped := make(chan struct{})

	go func() {
		defer close(stopped)

		ticker := time.NewTicker(renew)
		defer ticker.Stop()

		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				// A failed renewal leaves the lease to run out, which only
				// matters if the work outlasts it.
				_, _ = conn.ExecContext(
					context.WithoutCancel(ctx),
					"UPDATE "+d.Quote(
						lockTable,
					)+" SET expires_at = unixepoch() + ? WHERE name = ? AND owner = ?",
					seconds,
					name,
					owner,
				)
			}
		}
	}()

	return func(ctx context.Context) error {
		close(stop)
		<-stopped

		_, err := conn.ExecContext(
			ctx,
			"DELETE FROM "+d.Quote(lockTable)+" WHERE name = ? AND owner = ?",
			name,
			owner,
		)

		return err
	}, nil
}

// execWaiting runs a statement, and runs it again while SQLite reports that the
// database is busy, until ctx ends. A migration that holds the write lock for
// longer than busy_timeout fails every write of the others, the lease's too (#736).
func execWaiting(
	ctx context.Context,
	conn *sql.Conn,
	query string,
	args ...any,
) (sql.Result, error) {
	for {
		result, err := conn.ExecContext(ctx, query, args...)
		if err == nil || state(err) != "40001" { // busy
			return result, err
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

// DeferForeignKeys turns foreign keys off on conn, which SQLite allows only
// outside a transaction, and check runs PRAGMA foreign_key_check, which lists
// the rows that break one. restore turns them back on if they were.
func (parts) DeferForeignKeys(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
) (func(context.Context, schema.Querier) error, func(context.Context) error, error) {
	var on bool
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil {
		return nil, nil, err
	}

	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return nil, nil, err
	}

	check := func(ctx context.Context, q schema.Querier) error {
		if !on {
			return nil
		}

		return foreignKeyCheck(ctx, q)
	}

	restore := func(ctx context.Context) error {
		if !on {
			return nil
		}

		_, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = ON")

		return err
	}

	return check, restore, nil
}

// foreignKeyCheck fails if a row breaks a foreign key, and names the first few.
func foreignKeyCheck(ctx context.Context, q schema.Querier) error {
	rows, err := q.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()

	var broken []string

	for rows.Next() {
		var (
			table, parent string
			rowid         sql.NullInt64
			key           int64
		)

		if err := rows.Scan(&table, &rowid, &parent, &key); err != nil {
			return err
		}

		if len(broken) < 5 {
			broken = append(
				broken,
				fmt.Sprintf(
					"a row of %s (rowid %d) points at no row of %s",
					table,
					rowid.Int64,
					parent,
				),
			)
		} else if len(broken) == 5 {
			broken = append(broken, "and more")
		}
	}

	if err := rows.Err(); err != nil {
		return err
	}

	if len(broken) > 0 {
		return errors.New(strings.Join(broken, "; "))
	}

	return nil
}

// Explain has nothing to add: SQLite's errors give no position.
func (parts) Explain(d *schema.Dialect, err error) schema.Failure { return schema.Failure{} }

// IsMissingTable reports SQLite's "no such table". The text alone is enough: err
// is what a statement of a migration failed with, and some drivers, such as
// libSQL's, give nothing else.
func (parts) IsMissingTable(d *schema.Dialect, err error) bool {
	return err != nil &&
		(dialect.StateOf(err) == "42P01" || strings.Contains(err.Error(), "no such table"))
}

// SessionReset is "": a migration's PRAGMA lasts, but SQLite has no statement
// that undoes them all.
func (parts) SessionReset(d *schema.Dialect) string { return "" }

// Database returns the database's file, or :memory:.
func (parts) Database(ctx context.Context, d *schema.Dialect, q schema.Querier) (string, error) {
	rows, err := q.QueryContext(ctx, "SELECT file FROM pragma_database_list WHERE name = 'main'")
	if err != nil {
		return "", err
	}
	defer rows.Close()

	file := ""

	for rows.Next() {
		if err := rows.Scan(&file); err != nil {
			return "", err
		}
	}

	if err := rows.Err(); err != nil {
		return "", err
	}

	if file == "" {
		return ":memory:", nil
	}

	return file, nil
}

// Wipe drops every table, view and trigger, as SQLite cannot drop a schema,
// but the migration lock's, whose lease the reset that wipes holds.
// Tables that others refer to are dropped after them. Tables that refer to
// each other in a circle are dropped with foreign keys off, and then on again
// if they were.
func (parts) Wipe(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	schemas []string,
) ([]string, error) {
	for _, name := range schemas {
		if name != "" {
			return nil, unsupported("schemas, so schema " + name + " cannot be wiped")
		}
	}

	objects, err := listObjects(ctx, q)
	if err != nil {
		return nil, err
	}

	var out []string

	for _, o := range objects {
		switch o.kind {
		case "view":
			out = append(out, "DROP VIEW IF EXISTS "+d.Quote(o.name))
		case "trigger":
			out = append(out, "DROP TRIGGER IF EXISTS "+d.Quote(o.name))
		}
	}

	// refers[t] are the tables t's foreign keys point at.
	refers := map[string][]string{}

	var tables []string

	for _, o := range objects {
		// The lock's table holds the lock of the reset that wipes.
		if o.kind != "table" || o.name == lockTable {
			continue
		}

		tables = append(tables, o.name)

		for _, k := range parseTable(o.sql).keys {
			if k.refTable != o.name {
				refers[o.name] = append(refers[o.name], k.refTable)
			}
		}
	}

	ordered, circle := childrenFirst(tables, refers)

	if circle {
		var on bool
		if err := queryRow(ctx, q, []any{&on}, "PRAGMA foreign_keys"); err != nil {
			return nil, err
		}

		if on {
			out = append(out, "PRAGMA foreign_keys = OFF")
		}

		for _, t := range ordered {
			out = append(out, "DROP TABLE IF EXISTS "+d.Quote(t))
		}

		if on {
			out = append(out, "PRAGMA foreign_keys = ON")
		}

		return out, nil
	}

	for _, t := range ordered {
		out = append(out, "DROP TABLE IF EXISTS "+d.Quote(t))
	}

	return out, nil
}

// childrenFirst orders tables so that each comes before the tables it refers
// to. circle reports tables that refer to each other, which no order serves.
func childrenFirst(tables []string, refers map[string][]string) (out []string, circle bool) {
	state := map[string]int{} // 1 visiting, 2 done

	var visit func(t string)

	// A table is placed after every table that refers to it: walk the
	// reverse graph, and place a table once all that refer to it are placed.
	referredBy := map[string][]string{}

	for t, parents := range refers {
		for _, p := range parents {
			referredBy[p] = append(referredBy[p], t)
		}
	}

	visit = func(t string) {
		switch state[t] {
		case 1:
			circle = true

			return
		case 2:
			return
		}

		state[t] = 1

		for _, child := range referredBy[t] {
			visit(child)
		}

		state[t] = 2

		out = append(out, t)
	}

	for _, t := range tables {
		visit(t)
	}

	return out, circle
}

type object struct {
	kind, name, table, sql string
}

// listObjects reads the tables, views, triggers and indexes in sqlite_master,
// leaving out SQLite's own.
func listObjects(ctx context.Context, q schema.Querier) ([]object, error) {
	rows, err := q.QueryContext(
		ctx,
		"SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite\\_%' ESCAPE '\\' ORDER BY name",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []object

	for rows.Next() {
		var o object
		if err := rows.Scan(&o.kind, &o.name, &o.table, &o.sql); err != nil {
			return nil, err
		}

		out = append(out, o)
	}

	return out, rows.Err()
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
