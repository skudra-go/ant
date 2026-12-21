---
id: 257
title: "A rollback after its context ended is not a failed ROLLBACK"
area: observability
status: active
tags: [Interceptor, transaction, ROLLBACK, context, rollback, metrics, otel]
issues: [571]
related: [226]
changed_by: []
code: [tx.go]
tests: [tests/conformance/developer_tooling/transaction_interceptor_test.go]
---

# 257. A rollback after its context ended is not a failed ROLLBACK

**In short:** When the context a transaction began with has ended, interceptors see its `ROLLBACK` as a rollback whatever the driver answered, since the driver closed the connection; a driver's `ROLLBACK` error while the context is live is still the `ROLLBACK`'s outcome.

## Decision

Decision 226 made `ROLLBACK` a statement to interceptors, with the driver's error as its outcome. A transaction whose context ended during a statement then reported a failed `ROLLBACK`, though it was rolled back and the caller had the context's error (#571). pgx closes the connection when a statement's context ends, and `database/sql`'s `Tx.Rollback` waits for the statement to let go of the connection before it runs the driver's rollback, so the connection is gone by then: the driver answers `conn closed`, or `failed to deallocate cached statement(s): conn closed`. Those are plain errors, which match no sentinel. Nothing could commit: the server rolled the transaction back with the connection. The caller already held the statement's error, so a count of errors by statement counted each timed-out transaction twice, once for the statement and once for the rollback. In seven runs of a deadline case, two reported the failed `ROLLBACK`.

`rollbackNow` now gives interceptors the driver's error as the `ROLLBACK` outcome only while the context the transaction began with is still live. Once that context has ended, the driver's error is dropped: the transaction still counts as rolled back, and interceptors see a `ROLLBACK` that succeeded. The context is read once the driver's call has returned, so a context that ends while `ROLLBACK` is in flight, which the driver answers the same way, counts too. It covers the rollback the context watcher performs, and the one a `Rollback` or `Commit` finds the context ended and performs on the caller's goroutine. A transaction from `UseTx` or `UseExecutor` began on `context.Background()`, so nothing changes for one.

Every rule of decision 226 holds: exactly one `ROLLBACK` per transaction, which the watcher records and the caller waits for; an interceptor's `Before` error still stops the control and is still reported; `ErrTxDone` was and is not an error of `rollbackNow`.

## Alternatives considered

- Document it, as the issue offered: an interceptor cannot tell a `ROLLBACK` that failed because the context ended from one that failed on the server, since the driver's error is a plain one; a dashboard of errors by statement would still count each timed-out transaction twice.
- Match `driver.ErrBadConn`, `sql.ErrConnDone` and the like only: pgx answers `conn closed`, a plain error, and so does `failed to deallocate cached statement(s): conn closed`; no sentinel covers them, and matching by message breaks with a driver update. The context is what ant knows: once it has ended, no error of the driver's rollback says anything about the transaction.
- A new `Outcome` field or sentinel for the dropped error: no caller can act on it. The connection is closed, the server rolled the transaction back, and the caller holds the statement's error.

## Consequences

A driver's `ROLLBACK` error that coincides with the context ending is not reported. Nothing could commit by then: the connection is gone, and `database/sql` releases it.
