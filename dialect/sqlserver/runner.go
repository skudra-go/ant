package sqlserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/skudra-go/ant/dialect"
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

// IsMissingTable reports an object name that does not exist, error 208.
func (parts) IsMissingTable(d *schema.Dialect, err error) bool {
	return dialect.StateOf(err) == "42P01"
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

// HasSchema asks for the schema's number, which one that isn't there has not.
func (parts) HasSchema(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	name string,
) (bool, error) {
	var id sql.NullInt64

	err := queryRow(ctx, q, []any{&id}, "SELECT SCHEMA_ID("+literal(name)+")")

	return id.Valid, err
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
// keys that point into it, its views, routines, tables, synonyms, sequences and
// types. A schema is kept, and made if it is missing. The statements run in
// order on q's connection.
//
// All the schemas are read before anything is dropped, and an object can be
// found from two of them: a key between them, or anything in the default one
// when it is also named. Each is dropped once. SQL Server refuses to drop what
// something else is bound to, so that goes first, whichever schema it is in.
func (parts) Wipe(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	schemas []string,
) ([]string, error) {
	var schemasMade, before, objects, last []string

	found := map[int64]string{}

	var ids []int64

	for _, name := range schemas {
		if name != "" {
			schemasMade = append(
				schemasMade,
				"IF SCHEMA_ID("+literal(name)+") IS NULL EXEC("+
					literal("CREATE SCHEMA "+d.Quote(name))+")",
			)
		}

		dropped, err := wipeSchema(ctx, d, q, name)
		if err != nil {
			return nil, err
		}

		for _, o := range dropped {
			switch {
			case o.step == wipeBefore:
				before = appendNew(before, o.statement)
			case o.step == wipeLast:
				last = appendNew(last, o.statement)
			case found[o.id] == "":
				found[o.id] = o.statement
				ids = append(ids, o.id)
			}
		}
	}

	boundTo, err := bindings(ctx, q)
	if err != nil {
		return nil, err
	}

	// An object is dropped once all that are bound to it are.
	done := map[int64]bool{}

	var visit func(id int64)

	visit = func(id int64) {
		if done[id] || found[id] == "" {
			return
		}

		done[id] = true

		for _, user := range boundTo[id] {
			visit(user)
		}

		objects = append(objects, found[id])
	}

	for _, id := range ids {
		visit(id)
	}

	return slices.Concat(schemasMade, before, objects, last), nil
}

func appendNew(statements []string, statement string) []string {
	if slices.Contains(statements, statement) {
		return statements
	}

	return append(statements, statement)
}

// The steps of a Wipe.
const (
	wipeBefore = 1 // what ties tables to others: constraints, and system versioning
	wipeObject = 2 // views, routines and tables, by what is bound to what
	wipeLast   = 3 // what only those use
)

// wipeObjects lists what a schema holds. The schema is a parameter, or the
// default one when it is NULL. A check or default that calls a function is
// dropped by itself, as a foreign key is: its table can be in another schema,
// and the function can read the table.
const wipeObjects = `
DECLARE @schema int = SCHEMA_ID(coalesce(@p1, SCHEMA_NAME()));
SELECT 1 AS step, 0 AS id, QUOTENAME(SCHEMA_NAME(t.schema_id)) + '.' + QUOTENAME(t.name) AS name, fk.name AS part, 'F' AS type
FROM sys.foreign_keys fk
JOIN sys.tables t ON t.object_id = fk.parent_object_id
JOIN sys.tables r ON r.object_id = fk.referenced_object_id
WHERE r.schema_id = @schema OR t.schema_id = @schema
UNION
SELECT 1, 0, QUOTENAME(SCHEMA_NAME(t.schema_id)) + '.' + QUOTENAME(t.name), c.name, 'C'
FROM sys.sql_expression_dependencies e
JOIN sys.objects c ON c.object_id = e.referencing_id AND c.type IN ('C', 'D')
JOIN sys.tables t ON t.object_id = c.parent_object_id
JOIN sys.objects r ON r.object_id = e.referenced_id AND r.type IN ('FN', 'SO')
WHERE r.schema_id = @schema OR t.schema_id = @schema
UNION
SELECT 1, 0, QUOTENAME(SCHEMA_NAME(t.schema_id)) + '.' + QUOTENAME(t.name), '', 'VERSIONED'
FROM sys.tables t
WHERE t.schema_id = @schema AND t.temporal_type = 2
UNION
SELECT CASE WHEN o.type IN ('SO', 'SN') THEN 3 ELSE 2 END, o.object_id, QUOTENAME(SCHEMA_NAME(o.schema_id)) + '.' + QUOTENAME(o.name), '', o.type
FROM sys.objects o
WHERE o.schema_id = @schema AND o.is_ms_shipped = 0
	AND o.type IN ('V', 'P', 'FN', 'IF', 'TF', 'U', 'SO', 'SN')
	AND o.parent_object_id = 0
UNION
SELECT 3, 0, QUOTENAME(SCHEMA_NAME(t.schema_id)) + '.' + QUOTENAME(t.name), '', 'TYPE'
FROM sys.types t
WHERE t.is_user_defined = 1 AND t.schema_id = @schema
ORDER BY step, type DESC, name, part`

// wiped is a statement of a Wipe, and the object it drops.
type wiped struct {
	step      int
	id        int64
	statement string
}

func wipeSchema(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
	name string,
) ([]wiped, error) {
	var param any

	if name != "" {
		param = name
	}

	rows, err := q.QueryContext(ctx, wipeObjects, param)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []wiped

	for rows.Next() {
		var (
			w                wiped
			object, part, of string
		)

		if err := rows.Scan(&w.step, &w.id, &object, &part, &of); err != nil {
			return nil, err
		}

		switch strings.TrimSpace(of) {
		case "F", "C":
			w.statement = "ALTER TABLE " + object + " DROP CONSTRAINT " + d.Quote(part)
		case "VERSIONED":
			w.statement = "ALTER TABLE " + object + " SET (SYSTEM_VERSIONING = OFF)"
		case "V":
			w.statement = "DROP VIEW " + object
		case "P":
			w.statement = "DROP PROCEDURE " + object
		case "FN", "IF", "TF":
			w.statement = "DROP FUNCTION " + object
		case "U":
			w.statement = "DROP TABLE " + object
		case "SO":
			w.statement = "DROP SEQUENCE " + object
		case "SN":
			w.statement = "DROP SYNONYM " + object
		case "TYPE":
			w.statement = "DROP TYPE " + object
		}

		out = append(out, w)
	}

	return out, rows.Err()
}

// bindings returns, for each object, the views, routines and tables that keep
// it from being dropped: those made WITH SCHEMABINDING, and a table with a
// computed column that calls a function.
func bindings(ctx context.Context, q schema.Querier) (map[int64][]int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT e.referenced_id, o.object_id
		FROM sys.sql_expression_dependencies e
		JOIN sys.objects o ON o.object_id = e.referencing_id AND o.parent_object_id = 0
		WHERE e.is_schema_bound_reference = 1 AND e.referenced_class = 1 AND e.referenced_id <> o.object_id
		ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int64][]int64{}

	for rows.Next() {
		var object, user int64
		if err := rows.Scan(&object, &user); err != nil {
			return nil, err
		}

		out[object] = append(out[object], user)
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
		return fmt.Errorf("sqlserver: %w", err)
	}

	return rows.Close()
}
