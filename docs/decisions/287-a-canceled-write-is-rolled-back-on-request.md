---
id: 287
title: "A canceled write is rolled back on request"
area: transactions
status: active
tags: [WithRollbackOnCancel, context, deadline, cancel, MySQL, MariaDB, KILL]
issues: [686]
related: [252, 257]
changed_by: []
code: [options.go, tx.go, exec.go, query.go, track_unit.go, dialect/syntax.go, dialect/mysql/mysql.go]
tests: [tests/conformance/transactions/canceled_write_test.go, tests/features/transactions/rollback_on_cancel_test.go]
---

# 287. A canceled write is rolled back on request

**In short:** With `ant.WithRollbackOnCancel()`, a write of one statement runs in a transaction on MySQL and MariaDB when its context can end, so the server undoes it if it does.

## Decision

go-sql-driver closes the connection when a context ends and tells the server nothing. The server finishes the statement and, outside a transaction, commits it, after ant returned the error (#686). A caller that tries again can apply the write twice. A write of several statements had no such gap, since no `COMMIT` followed.

The option gives a write of one statement a transaction as well. It is asked in one place, `rollsBackCanceled`, and only where it helps: on a dialect with `Syntax.FinishesCanceled`, outside a transaction, and for a context that can end. `WithoutAutoTx` still turns off every transaction ant opens by itself. `Raw` is left alone, as ant does not know what it holds, and so is `Truncate`, which these databases commit by itself.

The guarantee is for a statement whose `COMMIT` was not sent yet. ant begins the transaction without the caller's cancellation, and `Commit` takes no context, so the DSN's `readTimeout` and `writeTimeout` are what bound them. `Prune` commits each batch, and a transaction begun with raw SQL under `UseConn` is committed by ant's `START TRANSACTION`, since ant cannot see it.

It is an option, not the default, because it adds two round trips to nearly every write of a web service, whose contexts all can end.

## Alternatives

- **`KILL QUERY` from another connection.** It would stop a slow `SELECT` too, but it needs a spare connection and the connection's ID, and the statement may have finished by then, so it narrows the gap and does not close it.
- **Only document it.** The doc comments do, and a caller can use `Tx`; a service that wants it everywhere had to change every write.
