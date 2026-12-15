---
id: 225
title: "A retry puts back the values of entities tracked before the transaction"
area: transactions
status: active
tags: [Attempts, retry, tracker, serialization-failure]
issues: [149]
related: [99, 121]
changed_by: []
code: [tx.go]
tests: [tests/features/transactions/retry_test.go]
---

# 225. A retry puts back the values of entities tracked before the transaction

**In short:** Before an `Attempts` retry, every entity tracked before the transaction gets back the values it held when the failed attempt began, so `acc.Score += 10` in the body adds 10 once, however many attempts run.

## Decision

Decision 99 left an entity tracked before the transaction with the failed attempt's edit, because telling the attempt's edits apart meant copying every entity at each attempt, and said `f` should load what it changes. `Attempts` reads as "run this until it commits", and a body that changed an entity loaded outside it added twice on a retry, with no error (#149). Each attempt that can be retried now takes a shallow copy of every tracked entity's value first, and puts them back after the rollback, before the next attempt. The rollback already restores the tracker's view of what was saved and forgets what the attempt began tracking (decision 121), so the entity, its snapshot and its state agree again.

## Consequences

- The copy costs one value copy per tracked entity per retryable attempt, and nothing when `Attempts` is 1 or on the last attempt.
- The copy is shallow: an append to a slice field is taken back, a change to a slice element or map entry in place is not. Loading inside `f` stays the safest shape.
- A plain rollback (no retry) is unchanged: an entity tracked before keeps its changes, pending again, as decision 79 says.
