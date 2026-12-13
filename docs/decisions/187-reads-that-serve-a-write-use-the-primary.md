---
id: 187
title: "Reads that serve a write use the primary"
area: transactions
status: active
tags: [WithReplicas, replica, OnPrimary, FirstOrCreate, FirstOrNew, Reload, read-write-split]
issues: [425]
related: [48]
changed_by: []
code: [write_upsert.go, table.go]
tests: [tests/conformance/transactions/replicas_test.go]
---

# 187. Reads that serve a write use the primary

**In short:** `FirstOrCreate`, `FirstOrNew` and `Reload` read from the primary, never from a replica, inside a transaction or not. Decision 48 still sends every other plain read outside a transaction to the replicas.

## Decision

Decision 48 sends plain reads outside a transaction to replicas, and a replica lags the primary. Three reads exist only to serve a write, and a lagging replica turns them wrong (#425):

- `FirstOrCreate` looked the row up on the replica, didn't find a row the primary already had, inserted, hit the unique key, then read the replica again to return the other writer's row and found nothing, so it returned the unique violation for a row that exists.
- `FirstOrNew` returns "not found" for the same row, and the caller's save then hits the same unique key.
- `Reload` is how an entity is refreshed after a version conflict; from a replica it got the old row and version, so the retry conflicted again until the replica caught up.

Each now reads with `OnPrimary`. They cost the primary one read each, which a caller who wanted the replica's answer never had a reason to want. Inside a transaction they already read the primary, so nothing changes there.

Rejected: leaving it to the caller to pass `OnPrimary(ctx)`. Nothing in these calls' names says they may read stale data, and `WithStickyWrites` doesn't help the first call of a request, which made no write yet.
