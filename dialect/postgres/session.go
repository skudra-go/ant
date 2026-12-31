package postgres

import (
	"context"
	"database/sql"
	"errors"
	"hash/fnv"
	"net"
	"reflect"
	"time"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

// lockPoll is how often a waiting migrator tries for the lock.
const lockPoll = 200 * time.Millisecond

// Lock takes a session advisory lock on conn. It polls, rather than blocking in
// the server, so that a cancelled ctx leaves the connection usable. The lock ends
// with the session too, so a migrator that dies cannot hold it forever. A pooler in
// transaction mode, such as PgBouncer, breaks session locks, so run migrations on
// a direct connection.
func (parts) Lock(
	ctx context.Context,
	d *schema.Dialect,
	conn *sql.Conn,
	name string,
) (func(context.Context) error, error) {
	h := fnv.New64a()
	h.Write([]byte(name))
	key := int64(h.Sum64())

	for {
		var locked bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", key).
			Scan(&locked); err != nil {
			return nil, err
		}

		if locked {
			return func(ctx context.Context) error {
				_, err := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", key)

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

// Explain reads the driver error's extra fields. There is no interface for them,
// and the dialect must not import a driver, so it looks them up by name. pgx calls
// them Position, Detail, and Hint.
func (parts) Explain(d *schema.Dialect, err error) schema.Failure {
	var driverError interface{ SQLState() string }
	if !errors.As(err, &driverError) {
		return schema.Failure{}
	}

	v := reflect.Indirect(reflect.ValueOf(driverError))
	if v.Kind() != reflect.Struct {
		return schema.Failure{}
	}

	text := func(name string) string {
		if f := v.FieldByName(name); f.IsValid() && f.Kind() == reflect.String {
			return f.String()
		}

		return ""
	}
	out := schema.Failure{Detail: text("Detail"), Hint: text("Hint")}

	if position := v.FieldByName("Position"); position.IsValid() && position.CanInt() {
		out.Offset = int(position.Int())
	}

	return out
}

// SessionReset returns settings to what the connection started with, which keeps
// any search_path in the DSN.
func (parts) SessionReset(d *schema.Dialect) string { return "RESET ALL" }

// Summary reads the server version and each table's estimated rows and size.
func (parts) Summary(
	ctx context.Context,
	d *schema.Dialect,
	q schema.Querier,
) (*schema.Summary, error) {
	out := new(schema.Summary)

	err := queryRow(
		ctx,
		q,
		[]any{&out.Version, &out.Name, &out.Size},
		`SELECT current_setting('server_version'), current_database(), pg_size_pretty(pg_database_size(current_database()))`,
	)
	if err != nil {
		return nil, err
	}

	if out.Tables, err = relations(ctx, q, "'r', 'p'"); err != nil {
		return nil, err
	}

	// A materialized view holds rows, as a table does (#232).
	if out.MaterializedViews, err = relations(ctx, q, "'m'"); err != nil {
		return nil, err
	}

	return out, nil
}

// relations summarizes the relations of the given pg_class kinds in the current
// schema.
func relations(ctx context.Context, q schema.Querier, kinds string) ([]schema.TableSummary, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT c.relname, GREATEST(c.reltuples, 0)::bigint, pg_size_pretty(pg_total_relation_size(c.oid))
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN (`+kinds+`) AND n.nspname = current_schema()
		ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}

	var out []schema.TableSummary

	err = each(rows, func() error {
		var t schema.TableSummary
		if err := rows.Scan(&t.Name, &t.Rows, &t.Size); err != nil {
			return err
		}

		out = append(out, t)

		return nil
	})

	return out, err
}

// IsMissingTable reports undefined_table.
func (parts) IsMissingTable(d *schema.Dialect, err error) bool {
	return dialect.StateOf(err) == "42P01"
}

// HasSchema looks the schema up in the catalog, which every user can read.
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
		"SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_namespace WHERE nspname = "+literal(name)+")",
	)

	return found, err
}

// Database returns the name of the connected database.
func (parts) Database(ctx context.Context, d *schema.Dialect, q schema.Querier) (string, error) {
	var name string

	err := queryRow(ctx, q, []any{&name}, "SELECT current_database()")

	return name, err
}

// ServerAddress returns the peer of the PostgreSQL connection's socket.
// Drivers without a reachable socket leave the address unavailable.
func (impl) ServerAddress(conn *sql.Conn) (net.Addr, error) {
	var address net.Addr

	err := conn.Raw(func(raw any) error {
		// As in Explain, look up pgx's concrete accessors without importing a driver.
		driver := reflect.ValueOf(raw)
		if !driver.IsValid() || (driver.Kind() == reflect.Pointer && driver.IsNil()) {
			return nil
		}

		connection := driverPointer(driver.MethodByName("Conn"), "github.com/jackc/pgx/v5", "Conn")
		if !connection.IsValid() {
			return nil
		}

		wire := driverPointer(
			connection.MethodByName("PgConn"),
			"github.com/jackc/pgx/v5/pgconn",
			"PgConn",
		)

		if !wire.IsValid() {
			return nil
		}

		if pg, ok := wire.Interface().(interface{ Conn() net.Conn }); ok {
			if socket := pg.Conn(); socket != nil {
				address = socket.RemoteAddr()
			}
		}

		return nil
	})

	return address, err
}

// driverPointer calls a no-argument accessor for a specific driver type.
func driverPointer(method reflect.Value, packagePath, typeName string) reflect.Value {
	if !method.IsValid() {
		return reflect.Value{}
	}

	signature := method.Type()
	if signature.NumIn() != 0 || signature.NumOut() != 1 {
		return reflect.Value{}
	}

	resultType := signature.Out(0)
	if resultType.Kind() != reflect.Pointer {
		return reflect.Value{}
	}

	element := resultType.Elem()
	if element.PkgPath() != packagePath || element.Name() != typeName {
		return reflect.Value{}
	}

	result := method.Call(nil)[0]
	if result.IsNil() {
		return reflect.Value{}
	}

	return result
}
