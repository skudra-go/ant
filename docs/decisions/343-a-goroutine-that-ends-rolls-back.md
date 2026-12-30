---
id: 343
title: "A goroutine that ends in a transaction rolls it back"
area: transactions
status: active
tags: [Tx, Goexit, FailNow, testing, panic, savepoint, rollback]
issues: []
related: [310]
changed_by: []
code: [tx.go, track_unit.go]
tests: [tests/features/transactions/rollback_test.go]
---

# 343. A goroutine that ends in a transaction rolls it back

**In short:** `runtime.Goexit` inside `Tx`, a nested `Tx` or a write rolls back as a panic does. `t.FailNow` calls it, and so does every failed `require`.

## Decision

`Tx` rolled back when its function returned an error or panicked. A failed `require` does neither: it ends the goroutine, running its deferred calls, and `recover` returns nil there. The transaction stayed open with its connection and its locks, so instead of the failure a developer saw the next test wait, forever on SQLite and until a timeout elsewhere.

`orUndo` notes whether the function returned. If not, it undoes the work, whatever the reason. The panic isn't recovered and raised again, so its trace shows where it began.

`Begin` can't do this. A test that uses it needs `defer tx.Rollback()`.
