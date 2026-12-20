---
id: 226
title: "Transaction controls are statements to interceptors"
area: observability
status: amended
tags: [Interceptor, transaction, BEGIN, COMMIT, ROLLBACK, metrics, otel]
issues: [401]
related: [46, 106, 154]
changed_by: [257]
code: [tx.go, internal/exec/observe.go, tooling_diagnostics.go, tooling_intercept.go, internal/exec/operation.go, contrib/otel, skills/ant/SKILL.md]
tests: [tests/conformance/developer_tooling/transaction_interceptor_test.go, tx_internal_test.go, tests/features/change_tracking/concurrent_use_test.go, tests/features/developer_tooling/interceptor_test.go, tests/features/developer_tooling/diagnostics_test.go, internal/exec/operation_test.go, metrics/operation_test.go, contrib/otel/otel_test.go]
---

# 226. Transaction controls are statements to interceptors

**In short:** Interceptors see a synthetic `BEGIN`, `COMMIT`, or `ROLLBACK` around every top-level transaction ant owns, with its error and duration; savepoints stay as the real statements they already were, and a transaction from `UseTx` keeps its outer boundary outside ant.

> **Amended.** Decision 257: the `ROLLBACK` that follows an ended context is reported as a rollback whatever the driver answered, since the driver closed the connection; the driver's error is the `ROLLBACK`'s outcome only while that context is live.

## Decision

`database/sql` begins, commits, and rolls back through methods on `DB`, `Conn`, and `Tx`, so those controls did not pass the executor where decision 46 observes statements. A trace showed writes without whether they committed, metrics missed failed commits, and nothing measured how long a transaction held its connection (#401). Ant now runs each top-level control through the same interceptor order and error reporting as an executed statement, named `BEGIN`, `COMMIT`, or `ROLLBACK`. The metrics operation set names `begin` and `commit` separately instead of folding them into `query`; `rollback` was already known for savepoints.

This applies to closure transactions, `Begin`, automatic multi-statement writes, retries, panics, `DryRun`, and the rollback that follows context cancellation. A cancellation races with an explicit end, so the context watcher records the rollback it performs and the caller waits for it instead of reporting a second `ROLLBACK` that only returns `sql.ErrTxDone`. A nested `Tx` or `Begin` remains a savepoint and emits only its existing `SAVEPOINT`, `RELEASE`, or `ROLLBACK TO` statement. `UseTx` does not emit the outer boundary because its caller, not ant, owns it; savepoints ant opens inside it are still intercepted. `Commit` and `Rollback` of a `Begin` transaction give interceptors the context `Begin` received, so a commit span keeps its parent.

An interceptor error still stops a transaction control. If it stops `COMMIT` or `ROLLBACK`, ant performs an unobserved raw rollback to release the connection while returning and reporting the interceptor's error. The rollback that follows a cancelled context has no caller, so its interceptor error is only reported, and a later `Rollback` returns nil. If an interceptor panics during a control, ant settles the transaction by what the driver did, releases the connection, and lets the panic go on: a panic before the driver call rolls back, and a panic in `After(COMMIT)` of `Tx` or `Begin` keeps the commit, its tracker changes and its observers, with no `ROLLBACK` reported. Ant does not recover a panic in user code, so one in the rollback that follows a cancelled context, which runs on its own goroutine, ends the process. That rollback gives its interceptors a context without the tracker claim of the operation that began the transaction, and an interceptor must not commit or roll back the transaction it sees. `COMMIT` checks the transaction's context again after its interceptors' `Before`, so a context that ends there rolls back instead. A driver error is reported as the control's outcome and keeps its classification through wrapping.

`DryRun` previews the statements `fn` runs, without its own enclosing `BEGIN` and `ROLLBACK`; interceptors set on the database still see those.
