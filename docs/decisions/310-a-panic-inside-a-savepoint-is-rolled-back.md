---
id: 310
title: "A panic inside a savepoint is rolled back"
area: transactions
status: active
tags: [savepoint, panic, recover, SaveChanges, Tx, interceptor, generated-key, ErrTxDone]
issues: [779]
related: [31, 106, 226, 252]
changed_by: []
code: [tx.go, track_unit.go]
tests: [tests/conformance/transactions/savepoints_test.go]
---

# 310. A panic inside a savepoint is rolled back

**In short:** a write or nested `Tx` that panics rolls back to its savepoint, and a save takes back its generated keys and stamps, before the panic goes on, so a caller that recovers commits none of that work.

## Decision

A panic from a hook, an interceptor or a `Valuer` left the savepoint it happened in neither released nor rolled back. A caller that recovered inside `Tx` and returned nil then committed half of the write, and the tracker held generated keys and stamps for rows it had not recorded as saved (#779).

A savepoint now treats a panic as it treats an error: it returns to the savepoint, undoes the tracker's changes since, and lets the same panic go on. `SaveChanges` clears generated keys and stamps as after an error, so saving again writes the same rows. The rest of the transaction can go on.

An interceptor sees the `ROLLBACK TO SAVEPOINT` too (decision 226) and may panic there as well. The transaction may then still hold the work, so it is marked lost: later statements return `ErrTxDone`, and it can only be rolled back.

Rejected:

- Turning the panic into an error: it would hide a bug in the caller's code, and `Tx` already lets a panic through.
- Marking the transaction lost on every panic: the savepoint is there to make returning possible, as after an error.
