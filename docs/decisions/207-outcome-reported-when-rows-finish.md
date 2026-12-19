---
id: 207
title: "A statement's outcome is reported when its rows finish, not when QueryContext returns"
area: observability
status: active
tags: [interceptor, outcome, rows, error, metrics, tracing, logging, RETURNING, OUTPUT]
issues: [423]
related: [46, 141]
changed_by: []
code: [internal/exec/exec.go, internal/exec/observe.go, internal/scan/scan.go, exec.go, query.go, query_raw.go, tx.go, model_schema.go, tooling_intercept.go, query_aggregate.go]
tests: [tests/features/developer_tooling/late_rows_error_test.go, tests/features/developer_tooling/error_outcome_reach_test.go, tests/features/developer_tooling/ensure_created_tx_test.go, tests/features/developer_tooling/ensure_created_bypass_test.go, internal/exec/observe_rows_test.go]
---

# 207. A statement's outcome is reported when its rows finish, not when QueryContext returns

**In short:** `Observed.QueryContext` used to call the interceptor `After` as soon as the driver returned a `*sql.Rows`, before the rows were read. A driver that reports an error while the rows are read therefore reached the caller but not the interceptors: MariaDB's `RETURNING` and SQL Server's `OUTPUT` report a duplicate-key failure while the read-back rows are fetched, and PostgreSQL can raise an error on a later row. Metrics counted the statement as successful, the logger wrote the debug "ant: statement" line instead of the error line, and the OpenTelemetry span ended OK (#423). The outcome is now finalized when the wrapped rows close, carrying the terminal `rows.Err()` or a scan error; the reported duration still ends when the database answers, as the metrics docs state.

## Decision

`internal/exec` gains a small `Rows` interface (`Next`, `Scan`, `Close`, `Err`, `Columns`) that `*sql.Rows` satisfies. `Executor.QueryContext` returns `Rows` instead of the concrete `*sql.Rows`, so the observing executor can return an `observedRows` wrapper. The wrapper records an error from `Next` (the terminal `Rows.Err()`) and from `Scan`, and its `Close` finalizes the single `After` once (guarded by `sync.Once`) with that error, falling back to `Rows.Err()` and then the close error. The duration is pinned at the moment `QueryContext` returns the rows (`answered`) and reused for the delayed outcome, so fetch time is not added to the statement duration.

The wrapper is transparent to reading: it embeds the inner `Rows` and only overrides `Next`, `Scan`, `Columns` and `Close`. A `Columns` failure is recorded too, so a caller that closes after `Columns` fails still finalizes `After` with that error (and `checkColumns` joins the close error rather than dropping the close). Nested observing executors (a session executor over a transaction executor) compose: each layer wraps and finalizes its own `After`, and the error is captured at every layer.

The root query layer and `internal/scan` accept the `Rows` interface rather than `*sql.Rows`; the concrete database/sql handles are adapted at the few boundaries that pass one as an `exec.Executor` (`exec.DB`, `exec.Tx`, `exec.Conn`). The public `schema.Querier` seam is intentionally left returning `*sql.Rows`, so migration and dialect introspection signatures stay concrete. `EnsureCreated`'s two introspection reads need that concrete handle: `state.schemaQuerier(ctx)` selects the transaction handle the context runs in (`state.txOf`, covering the context-bound transaction), then `state.conn`, then the pool `state.db`. Reading the schema from the pool inside a transaction that has just created a table cannot see the uncommitted DDL, so a second `EnsureCreated` would issue `CREATE TABLE` again and fail with duplicate relation (PostgreSQL 42P07); selecting the bound handle preserves the transaction/connection binding. These introspection reads are bootstrap metadata reads rather than application statements, so they do not go through the observing executor and are not intercepted; `TestEnsureCreatedIntrospectionBypassesInterceptors` pins that boundary (the DDL still is observed). The same concrete-handle selection skips the guarded stream check and replica routing that the observing path applies, which is acceptable for bootstrap introspection.

## Why not defer inside the existing `*sql.Rows`

`*sql.Rows` is a concrete struct and cannot be wrapped while the method still returns `*sql.Rows`, so observing close requires an interface return. The change is confined to the internal `exec` package and the unexported query helpers; `schema.Querier` and every migration/dialect signature stay concrete.

## Tests

`tests/features/developer_tooling/late_rows_error_test.go` pins the contract on every configured database via `testdb.ForOnly`:

- `TestInterceptorReportsErrorsArrivingDuringRows` — a `SELECT 'not-an-int'` scanned into an int fails while reading on all dialects, and a PostgreSQL `generate_series` division-by-zero fails on a later row; both must leave an `Outcome` with a non-nil error.
- `TestInterceptorReportsLateWriteError` — a duplicate email insert must report the error to `After` on MariaDB (RETURNING) and SQL Server (OUTPUT); it also guards PostgreSQL/MySQL/SQLite where the error is returned directly.
- `TestInterceptorReportsErrorsOnWriteReaches` — a paired recorder ties each outcome to its SQL, proving `InsertMany`, tracked `SaveChanges`, and an insert inside `Tx` all finalize the failing `INSERT` with an error on every dialect.
- `TestEnsureCreatedTwiceInTransaction` (PostgreSQL) — guards the transaction/connection binding of introspection: two consecutive `EnsureCreated` calls inside one transaction both succeed and it fails with 42P07 if introspection reads the pool instead of the bound handle. It is a pre-existing behavior that also passes on `main`, so it evidences the binding fix rather than the late-row outcome.
- `TestEnsureCreatedIntrospectionBypassesInterceptors` (PostgreSQL) — pins the documented boundary above: the `CREATE TABLE` DDL is observed, while the catalog introspection `SELECT`s do not reach the interceptor.
- `internal/exec/observe_rows_test.go` — the wrapper delivers a `Columns` error, a `Scan` error, and a clean close to `After` exactly once.

The value fast path in `internal/scan` reuses one one-element `[]any` across rows: a variadic `Scan(dst)` reached through the `Rows` interface otherwise allocates a fresh argument slice per row, which the `TestRowAllocationBudgets` gate counts (the `insert_many` budget is 7.1 allocs/row; measured 7.04). The pre-existing interceptor, session-interceptor, logging, Each/stream and InsertMany read-back suites stay green, as do the in-tree `metrics` and `contrib/otel` tests that consume `Outcome`.
