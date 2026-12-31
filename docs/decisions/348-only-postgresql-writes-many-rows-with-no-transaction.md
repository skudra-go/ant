---
id: 348
title: "Only PostgreSQL writes many rows with no transaction"
area: writes
status: active
tags: [InsertMany, UpdateMany, transaction, round-trips, trigger, WholeStatements]
issues: [838]
related: [38, 346]
changed_by: []
code: [tx.go, dialect/syntax.go, dialect/postgres/postgres.go]
tests: [tests/conformance/writing/one_statement_test.go]
---

# 348. Only PostgreSQL writes many rows with no transaction

**In short:** an `InsertMany` or `UpdateMany` that is one statement goes without `BEGIN` and `COMMIT` on PostgreSQL alone, since elsewhere a statement can fail and leave some of its rows.

## Decision

Decision 346 took for granted that a statement which fails writes nothing, on every database that stops a canceled one. Two of them don't promise it:

- **SQL Server** keeps the whole statement when a trigger reports with `RAISERROR` and doesn't roll back. The driver returns the error, and all of the rows are stored.
- **SQLite** keeps the rows it wrote before the one a trigger fails with `RAISE(FAIL)`. A constraint declared with `ON CONFLICT FAIL` does the same.

The caller then sees an error, and a retry stores the rows twice or fails on their keys. With a transaction, ant rolls them back.

`Syntax.WholeStatements` says that a dialect does promise it, and only PostgreSQL sets it. It names the promise and not its absence, so a dialect from outside ant that knows nothing of it gets the transaction.

This costs little. On SQLite `BEGIN` and `COMMIT` cross no network, and on SQL Server an `UpdateMany` always was a statement per row.

A write of one row, such as `Insert`, still has no transaction, as before. With such a trigger on SQL Server the row stays although `Insert` returned the error. A trigger that uses `THROW` or rolls back leaves nothing.

## Rejected

- Asking the database whether the table has such a trigger. It is a query more for each table, and what the trigger's code does can't be told from it.
- `SET XACT_ABORT ON` on SQL Server. It doesn't apply to `RAISERROR`.
