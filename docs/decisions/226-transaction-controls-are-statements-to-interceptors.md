---
id: 226
title: "Transaction controls are statements to interceptors"
area: observability
status: active
tags: [Interceptor, transaction, BEGIN, COMMIT, ROLLBACK, metrics, otel]
issues: [401]
related: [46, 106, 154]
changed_by: []
code: [tx.go, internal/exec/observe.go, tooling_diagnostics.go, metrics/operation.go, contrib/otel, skills/ant/SKILL.md]
tests: [tests/conformance/developer_tooling/transaction_interceptor_test.go, tests/features/change_tracking/concurrent_use_test.go, tests/features/developer_tooling/interceptor_test.go, tests/features/developer_tooling/diagnostics_test.go, metrics/operation_test.go, contrib/otel/otel_test.go]
---

# 226. Transaction controls are statements to interceptors

**In short:** Interceptors see a synthetic `BEGIN`, `COMMIT`, or `ROLLBACK` around every top-level transaction ant owns, with its error and duration; savepoints stay as the real statements they already were, and a transaction from `UseTx` keeps its outer boundary outside ant.

## Decision

`database/sql` begins, commits, and rolls back through methods on `DB`, `Conn`, and `Tx`, so those controls did not pass the executor where decision 46 observes statements. A trace showed writes without whether they committed, metrics missed failed commits, and nothing measured how long a transaction held its connection (#401). Ant now runs each top-level control through the same interceptor order and error reporting as an executed statement, named `BEGIN`, `COMMIT`, or `ROLLBACK`. The metrics operation set names `begin` and `commit` separately instead of folding them into `query`; `rollback` was already known for savepoints.

This applies to closure transactions, `Begin`, automatic multi-statement writes, retries, panics, `DryRun`, and the rollback that follows context cancellation. A cancellation races with an explicit end, so the context watcher records the rollback it performs and the caller waits for it instead of reporting a second `ROLLBACK` that only returns `sql.ErrTxDone`. A nested `Tx` or `Begin` remains a savepoint and emits only its existing `SAVEPOINT`, `RELEASE`, or `ROLLBACK TO` statement. `UseTx` does not emit the outer boundary because its caller, not ant, owns it; savepoints ant opens inside it are still intercepted. `Commit` and `Rollback` of a `Begin` transaction give interceptors the context `Begin` received, so a commit span keeps its parent.

An interceptor error still stops a transaction control. If it stops `COMMIT` or `ROLLBACK`, ant performs an unobserved raw rollback to release the connection while returning and reporting the interceptor's error. The rollback that follows a cancelled context has no caller, so its interceptor error is only reported, and a later `Rollback` returns nil. If an interceptor panics during a control, ant rolls the transaction back and releases the connection before the panic goes on. A driver error is reported as the control's outcome and keeps its classification through wrapping.

`DryRun` returns the enclosing `BEGIN` and `ROLLBACK` in its statement list. It promises every statement it runs, and leaving those out hid the boundary this decision makes observable.
