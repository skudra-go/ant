---
id: 252
title: "A write and the SELECT that reads it back are one transaction"
area: writes
status: active
tags: [transaction, read-back, RETURNING, upsert, readonly, default, mysql, autotx]
issues: []
related: [122, 186]
changed_by: []
code: [track_unit.go, write_upsert.go]
tests: [tests/conformance/writing/failed_statement_test.go]
---
# 252. A write and the SELECT that reads it back are one transaction

**In short:** A write of one row opens a transaction when a second statement reads back what the database filled in.

## Decision

A write of one row ran with no transaction, as one statement needs none. Some such writes are two statements: an update of a model with read-only columns on every database, and on MySQL and MariaDB an upsert, and an insert that leaves a column to its default. If the read failed, as when the connection broke or the context ended between the two, the caller got an error for a row that was stored. Trying again inserted it twice, or failed with a conflict no one else caused, as the stored version had moved on. Decision 122 said the two run in one transaction, and they did only when something else opened it.

Such a write now opens one. Returning the row as it was written, with a nil error and the read-only fields out of date, was the other choice; it hides that the entity no longer matches its row.

## Consequences

- These writes send a `BEGIN` and a `COMMIT` more. A write that is one statement, such as an insert that only takes its key from `LastInsertId`, still sends none.
- Inside a transaction, an upsert on MySQL and MariaDB runs in a savepoint, as `Insert` does.
- `WithoutAutoTx` still turns it off.
- A test fails every statement of each kind of write in turn, and checks that nothing is stored and that the same write then succeeds.
