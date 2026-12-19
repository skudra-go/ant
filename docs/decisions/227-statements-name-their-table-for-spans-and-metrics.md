---
id: 227
title: "Statements name their table for spans and metrics"
area: observability
status: active
tags: [Statement, Table, otel, metrics, db.collection.name, db.namespace, db.system.name, pool]
issues: [433]
related: [46, 97, 107, 108, 206]
changed_by: []
code: [internal/exec/observe.go, exec.go, track_unit.go, write_upsert.go, query.go, contrib/otel/otel.go, metrics/metrics.go]
tests: [tests/conformance/developer_tooling/statement_table_test.go, exec_internal_test.go, contrib/otel/attributes_test.go, metrics/metrics_test.go]
---

# 227. Statements name their table for spans and metrics

**In short:** `ant.Statement.Table` holds the one table a statement reads or writes, from the model ant built it for; `contrib/otel` adds `db.collection.name`, `db.operation.name`, `db.namespace` and `db.system.name`, and `metrics` gains an opt-in `table` label and the pool's statistics.

## Decision

Spans and metrics could only be grouped by the kind of statement, so finding which table was slow meant parsing `db.query.text` (#433). Ant knows the table of every statement it builds, so it says so: `Statement.Table` is the table of a `SELECT` with one source and no join, set operation or common table expression, and the target of an `INSERT`, `UPDATE`, `DELETE`, `MERGE` or `TRUNCATE`. A statement over several tables, raw SQL, and transaction controls leave it empty, as OpenTelemetry asks for `db.collection.name`: set only for one collection, and never parsed from the query text. A filter that reads another table in a subquery, such as `Has` or `InSub`, keeps the table it filters.

The table travels to the interceptors on the context of the one call that runs the statement, set only when the context has interceptors, so a context without them allocates nothing more (decision 107). The `Executor` interface stays `database/sql`'s.

`contrib/otel` sets `db.collection.name` from `Statement.Table`, `db.operation.name` from the statement's kind (left out for a statement it cannot name), `db.system.name` next to the older `db.system` (`microsoft.sql_server` for SQL Server, where `db.system` keeps `mssql`), and `db.namespace` from `WithNamespace`, because an interceptor is not told the database it talks to (decision 97). Span names stay `db.<operation>`. Values stay out of spans, and errors keep `SafeErrorText` (decision 206).

`metrics.New` takes options. `ByTable` adds a `table` label, bounded by the number of models; it is opt-in, so existing series keep their labels. `WithPool` writes `sql.DB.Stats`: open, in-use, idle and maximum connections, and the count and seconds of waits for one, the usual sign of a pool that is too small.
