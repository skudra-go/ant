---
id: 280
title: "A statement a migration made stale runs again"
area: errors
status: active
tags: [KindOf, IsRetryable, Attempts, WithRetry, SQLState, postgres, pgx, prepared-statements, migrations]
issues: [693]
related: [45, 180]
changed_by: []
code: [internal/exec/stale.go, internal/exec/exec.go, dialect/postgres/violation.go, errors_kind.go]
tests: [tests/features/transactions/stale_statement_test.go, internal/exec/stale_test.go, dialect/postgres/violation_test.go]
---

# 280. A statement a migration made stale runs again

**In short:** on PostgreSQL, a statement that a connection prepared before a migration changed a column's type fails once. Outside a transaction ant runs it again. In one, the error is `KindRetry` and `IsRetryable`, so `Attempts` and `WithRetry` run the transaction again.

## Decision

pgx prepares each statement once per connection and keeps it. PostgreSQL refuses a kept statement whose result would now have other types (`0A000`, "cached plan must not change result type"), and one with a parameter of a type that is gone, such as an enum `migrate diff` made again without a value (`XX000`, "cache lookup failed for type"). pgx forgets the statement with the error, so each open connection fails once for each statement, and a running app answered with errors after such a deploy (#693).

**Outside a transaction** the statement did nothing, so running it again is safe for a write too. Each failure prepares one connection, and one opened after the migration has nothing stale, so the statement runs again at most once for each open connection. That happens under the interceptors, which see one statement.

**In a transaction** the failure ends the transaction, and what ran before it has to run again too. Only the caller knows if that is safe, so nothing runs again without `Attempts` or `WithRetry`. A transaction meets its stale statements one at a time, so one with several needs as many attempts. A context from `UseConn` counts as in a transaction, since its connection may hold one.

**Recognizing it.** Both codes stand for other errors too. Decision 45 rules out reading the error's text, which is also translated. PostgreSQL sends the name of the routine that raised an error as a field of its own, and `RevalidateCachedQuery` raises `0A000` for this only. pgjdbc and Rails check the same field. The names are PostgreSQL's internals: if a version renames one, the error comes back as it did before, and the feature test fails on that version.

**Not covered:** a parameter keeps the type it was prepared with, so after `integer` becomes `bigint`, pgx refuses the first value over 2,147,483,647 on each connection before sending it. That error is the same as for a value that really does not fit, so ant does not run it again. Only a Go field wider than its column can hold such a value, and ant checks it against the column's width first where the model declares one.

**Rejected:** turning off pgx's cache, which costs every statement a round trip or its parameters' types. Clearing a connection's whole cache after the first failure was rejected too: it would let a transaction get by with one retry, but needs pgx's own connection, which the core does not import.
