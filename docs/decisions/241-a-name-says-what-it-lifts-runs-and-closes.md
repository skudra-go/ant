---
id: 241
title: "AllRows, CountOf and Close do what their names say"
area: queries
status: amended
tags: [AllRows, Unfiltered, IgnoreFilters, CountOf, CountNonNull, SumOf, Close, Session, Begin, breaking]
issues: [402, 407, 562]
related: [23, 40, 230]
changed_by: [372]
code: [query.go, table.go, query_aggregate.go, query_expr.go, ant.go]
tests: [tests/features/writing/no_condition_guard_test.go, tests/features/lifecycle/filters_test.go, tests/features/querying/aggregates_test.go, tests/conformance/transactions/close_test.go]
---

# 241. AllRows, CountOf and Close do what their names say

**In short:** `AllRows` replaces `Unfiltered`, `CountOf` runs its query as `SumOf` does, and `Close` closes the pool only on the context that opened it.

> **Amended.** Decision 372 removes `Unfiltered`.

## Decision

Three names told a newcomer the wrong thing, and v0.9.0 starts the promise that names stay (decision 230), so they change before it.

**`AllRows`.** `Unfiltered` reads like GORM's `Unscoped`, and lifted only the guard against a bulk write with no condition. An admin view built with it showed one tenant (#402). The guard's opt-out is now `AllRows`, on `Table` and `Query`. `Unfiltered` stays as a deprecated alias. `IgnoreFilters` still lifts the model's filters, the soft delete's among them (decision 40).

**`CountOf`.** `SumOf`, `AvgOf`, `MinOf` and `MaxOf` take a ctx and a query and run it, and `CountOf` was an expression (#407). Now every `Of` helper runs: `CountOf(ctx, q, &F)` counts the rows where the column is not NULL. The expression is `CountNonNull(&F)`. There is no alias, since the name has a new meaning, and a call of the old form does not compile.

**`Close`.** On a session or a transaction it closed the pool the whole program shares, so a request's `defer s.Close()` broke the next request, far from the cause (#562). It now does nothing and returns nil on every context made from another: `Session`, `Begin`, `Tx`, `UseTx`, `UseConn` and `Diagnose`. The context from `Open` or `Wrap` closes its pool and its replicas.

## Rejected alternatives

- An error from `Close` on a derived context: a deferred `Close` drops it, and a caller who checks it has nothing to fix.
- `Close` rolling back an open transaction: the transaction has `Rollback`, and code that commits and then closes would depend on the order.
- Keeping `CountOf` as it was and documenting the exception: the compiler catches the wrong guess, but everyone makes it once.
