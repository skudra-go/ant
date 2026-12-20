package sqlserver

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

	"github.com/skudra-go/ant/schema"
)

const (
	// lockPoll is how often Lock asks again for a lock another migrator holds.
	lockPoll = 200 * time.Millisecond
	// maxResource is the longest name sp_getapplock takes.
	maxResource = 255
)

// Lock takes an application lock of the session's, which lasts past any
// commit, until sp_releaseapplock or the end of the session.
func (parts) Lock(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	name string,
) (func(context.Context) error, error) {
	if len(name) > maxResource {
		sum := sha256.Sum256([]byte(name))
		name = name[:maxResource-17] + "_" + hex.EncodeToString(sum[:8])
	}

	for {
		var result int64

		err := conn.QueryRowContext(
			ctx,
			"DECLARE @ant_result int\n"+
				"EXEC @ant_result = sp_getapplock @Resource = @p1, @LockMode = 'Exclusive', @LockOwner = 'Session', @LockTimeout = 0\n"+
				"SELECT @ant_result",
			name,
		).Scan(&result)
		if err != nil {
			return nil, err
		}

		// 0 is granted, 1 granted after a wait; below 0 not granted.
		if result >= 0 {
			return func(ctx context.Context) error {
				_, err := conn.ExecContext(
					ctx,
					"EXEC sp_releaseapplock @Resource = @p1, @LockOwner = 'Session'",
					name,
				)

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

// DeferForeignKeys is an error: no change ant makes needs it, as SQL Server
// alters a table in place.
func (parts) DeferForeignKeys(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
) (func(context.Context, schema.Querier) error, func(context.Context) error, error) {
	return nil, nil, schema.NoDeferral(d)
}

// Explain has nothing to add: the driver gives a line in the batch, which is
// the statement, and up already names the statement's line in the file.
func (parts) Explain(d *schema.Dialect, err error) schema.Failure { return schema.Failure{} }

// IsMissingTable reports error 208, an object name that does not exist.
func (parts) IsMissingTable(d *schema.Dialect, err error) bool {
	var e interface{ SQLErrorNumber() int32 }

	return errors.As(err, &e) && e.SQLErrorNumber() == 208
}

// SessionReset is "": a migration's SET lasts until the connection closes, or
// the pool resets it.
func (parts) SessionReset(d *schema.Dialect) string { return "" }

// LockTimeout sets LOCK_TIMEOUT, which is the session's and outlives a
// transaction. It goes back to the server's default, which is no limit.
func (parts) LockTimeout(
	d *schema.Dialect,
	timeout time.Duration,
	inTx bool,
) (set, restore string) {
	return fmt.Sprintf(
		"SET LOCK_TIMEOUT %d",
		max(timeout.Milliseconds(), 1),
	), "SET LOCK_TIMEOUT -1"
}

// Database returns the database the connection uses.
func (parts) Database(ctx context.Context, d *schema.Dialect, q schema.Querier) (string, error) {
	var name string

	err := queryRow(ctx, q, []any{&name}, "SELECT DB_NAME()")

	return name, err
}

// Guarded runs the scripts only if condition holds, all of them or none: in a
// transaction that an error rolls back before it is thrown again. Each
// statement of a script runs in an EXEC of its own, a batch of its own, as up
// runs them one by one: so a statement can make a view or a procedure, and two
// can declare the same variable.
func (p parts) Guarded(d *schema.Dialect, condition string, scripts ...string) (string, error) {
	var b strings.Builder

	b.WriteString("IF " + condition + "\nBEGIN\n")
	b.WriteString("    BEGIN TRY\n        BEGIN TRANSACTION\n")

	for _, script := range scripts {
		for _, statement := range p.Split(d, script) {
			b.WriteString("        EXEC(" + literal(statement) + ")\n")
		}
	}

	b.WriteString("        COMMIT TRANSACTION\n    END TRY\n")

	b.WriteString(
		"    BEGIN CATCH\n        IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION;\n        THROW;\n    END CATCH\n",
	)

	b.WriteString("END")

	return b.String(), nil
}

// Wipe drops what is in each schema, the default one included: the foreign
// keys that point into it, its views, routines, tables, sequences and types.
// A schema is kept, and made if it is missing. The statements run in order on
// q's connection.
func (parts) Wipe(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	schemas []string,
) ([]string, error) {
	var out []string

	for _, name := range schemas {
		if name != "" {
			out = append(
				out,
				"IF SCHEMA_ID("+literal(
					name,
				)+") IS NULL EXEC("+literal(
					"CREATE SCHEMA "+d.Quote(name),
				)+")",
			)
		}

		statements, err := wipeSchema(ctx, d, q, name)
		if err != nil {
			return nil, err
		}

		out = append(out, statements...)
	}

	return out, nil
}

// wipeObjects lists what a schema holds, in the order it is dropped. The
// schema is a parameter, or the default one when it is NULL.
const wipeObjects = `
SELECT 1, QUOTENAME(SCHEMA_NAME(t.schema_id)) + '.' + QUOTENAME(t.name), fk.name, ''
FROM sys.foreign_keys fk
JOIN sys.tables t ON t.object_id = fk.parent_object_id
JOIN sys.tables r ON r.object_id = fk.referenced_object_id
WHERE r.schema_id = SCHEMA_ID(coalesce(@p1, SCHEMA_NAME())) OR t.schema_id = SCHEMA_ID(coalesce(@p1, SCHEMA_NAME()))
UNION ALL
SELECT 2, QUOTENAME(SCHEMA_NAME(o.schema_id)) + '.' + QUOTENAME(o.name), '', o.type
FROM sys.objects o
WHERE o.schema_id = SCHEMA_ID(coalesce(@p1, SCHEMA_NAME())) AND o.is_ms_shipped = 0
	AND o.type IN ('V', 'P', 'FN', 'IF', 'TF', 'U', 'SO')
	AND o.parent_object_id = 0
UNION ALL
SELECT 3, QUOTENAME(SCHEMA_NAME(t.schema_id)) + '.' + QUOTENAME(t.name), '', 'TYPE'
FROM sys.types t
WHERE t.is_user_defined = 1 AND t.schema_id = SCHEMA_ID(coalesce(@p1, SCHEMA_NAME()))
ORDER BY 1`

func wipeSchema(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	name string,
) ([]string, error) {
	var param any

	if name != "" {
		param = name
	}

	rows, err := q.QueryContext(ctx, wipeObjects, param)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var keys, views, routines, tables, rest []string

	for rows.Next() {
		var (
			step                  int
			object, key, objectOf string
		)

		if err := rows.Scan(&step, &object, &key, &objectOf); err != nil {
			return nil, err
		}

		switch strings.TrimSpace(objectOf) {
		case "":
			keys = append(keys, "ALTER TABLE "+object+" DROP CONSTRAINT "+d.Quote(key))
		case "V":
			views = append(views, "DROP VIEW "+object)
		case "P":
			routines = append(routines, "DROP PROCEDURE "+object)
		case "FN", "IF", "TF":
			routines = append(routines, "DROP FUNCTION "+object)
		case "U":
			tables = append(tables, "DROP TABLE "+object)
		case "SO":
			rest = append(rest, "DROP SEQUENCE "+object)
		case "TYPE":
			rest = append(rest, "DROP TYPE "+object)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return slices.Concat(keys, views, routines, tables, rest), nil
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
		return fmt.Errorf("sqlserver: %w", err)
	}

	return rows.Close()
}
