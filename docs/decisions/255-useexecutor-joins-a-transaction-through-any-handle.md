---
id: 255
title: "UseExecutor joins a transaction through any handle"
area: transactions
status: active
tags: [UseTx, UseExecutor, external, transaction, framework]
issues: [370]
related: [121, 141]
changed_by: []
code: [tx.go]
tests: [tests/conformance/transactions/executor_test.go, tests/features/transactions/external_test.go]
---

# 255. UseExecutor joins a transaction through any handle

**In short:** `ant.UseExecutor(db, handle)` binds a context to a transaction that another library began and only lets others run statements in, through any value with `ExecContext` and `QueryContext`. It behaves as `UseTx`, except that ant cannot end a transaction it holds no `*sql.Tx` for.

## Decision

`UseTx` needs a `*sql.Tx`. Some frameworks keep theirs private and give other libraries a handle that runs statements in the current transaction instead (Laravel Go's `db.From(ctx)`, documented for sqlc). ant could not use it, so its writes in the framework's transaction callback ran on the pool and committed when the transaction rolled back (#370).

ant needs only two methods to run statements. `Executor` names them, and `UseExecutor` binds a context to one:

- Statements run through the handle, so they stand or fall with its transaction. ant begins nothing and commits nothing.
- A `Tx` or `Begin` inside is a savepoint made through the handle, ended by ant as in `UseTx`. The tracker and observers behave as for `UseTx` (decision 121): what ant saves is taken as saved, and observers do not run, since ant never sees the commit.
- `Commit` and `Rollback` on the context return `ErrUnsupported`, without touching the transaction or the tracker: the handle has no way to end it, and its owner does. `CurrentTx` returns nil; to share the transaction with a context of another type, pass the same handle to `UseExecutor` again.
- A `*sql.Tx` joins as `UseTx` joins it, with `Commit`, `Rollback` and `CurrentTx` as before.
- The pool (`*sql.DB`), a `*sql.Conn` and nil are refused with `ErrUnsupported`. The pool and a connection would run each statement outside any transaction, and savepoints on them would fail or leak. The context itself and `UseConn` already cover those.

## Alternatives considered

- **Widening `UseTx` to take the interface.** Source-compatible for callers that pass a `*sql.Tx`, but `UseTx`'s `Commit` and `CurrentTx` behaviour depends on having a `*sql.Tx`, and one function that works fully for one argument type and partly for others is harder to document than two.
- **Requiring `PrepareContext` and `QueryRowContext` too.** ant does not use them; asking for them would only exclude handles.
