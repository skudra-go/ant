---
id: 334
title: "A transaction can be all or nothing"
area: transactions
status: active
tags: [AllOrNothing, Tx, savepoint, SaveChanges, ErrTxDone, ConcurrencyError, round-trips]
issues: []
related: [31, 106, 226, 289, 310]
changed_by: []
code: [tx.go, track_unit.go, exec.go, query.go, write_upsert.go]
tests: [tests/conformance/transactions/all_or_nothing_test.go, tests/features/transactions/all_or_nothing_test.go, tests/features/change_tracking/batched_updates_trigger_test.go]
---

# 334. A transaction can be all or nothing

**In short:** with `ant.AllOrNothing()`, writes in a `Tx` take no savepoint, and one that fails fails the transaction, even if the function goes on and returns nil.

## Decision

A write of several statements in a `Tx` takes a savepoint, so the function can handle its error and go on. Most functions return the first error they get, and pay two round trips per save for nothing: of the nine a checkout takes, `SAVEPOINT` and `RELEASE` were two.

ant can't tell the two kinds of function apart before the write, so the caller says which it is. A write that fails then marks the transaction as failed. Every later statement returns `ErrTxDone` with the reason, and `Tx` rolls back and returns it. That holds for writes of one statement too, so that what the option means does not depend on how ant writes something.

A nested `Tx` and `Begin` keep their savepoints: a caller asked for those. A failed write fails the innermost one, and the transaction around it can go on. `FirstOrCreate` keeps its own for the same reason, as it expects its insert to fail.

A shared `UPDATE` that missed a row (decision 289) can't be undone and run again. The save looks for the row instead: the ones the filters hide, if there are as many as it missed, or else the first that is not there. If neither tells, the `ConcurrencyError` has no key. An `UPDATE` that PostgreSQL refuses for its trigger (#630) fails, and the error says that ant writes such rows one by one without the option.

## Rejected alternatives

- **Making it the default.** Code that catches a unique violation inside `Tx` and goes on works today.
- **Sending `SAVEPOINT` together with the next statement.** Interceptors see it as a statement of its own (decision 226), and `database/sql` has no way to do it.
- **Keeping the savepoint for saves that may share an `UPDATE`.** A checkout that lowers the stock of three products is one, so the option would do nothing where it helps most.
