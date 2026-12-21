---
id: 259
title: "FirstOrCreate shares the lock InnoDB already took"
area: writes
status: active
tags: [FirstOrCreate, ForShare, FOR UPDATE, mysql, mariadb, deadlock, LOCK IN SHARE MODE]
issues: [379]
related: [79, 187]
changed_by: []
code: [write_upsert.go, dialect/syntax.go, dialect/render.go, dialect/mysql/mysql.go]
tests: [tests/concurrency/sessions_test.go, tests/features/querying/locks_test.go]
---

# 259. FirstOrCreate shares the lock InnoDB already took

**In short:** In a transaction on MySQL and MariaDB, `FirstOrCreate` reads the row that stopped its insert with a shared lock, which its failed insert holds already. The other databases with row locks keep `FOR UPDATE`.

## Decision

An insert that fails on a unique key leaves its transaction a shared lock on the row that stopped it, and rolling back to a savepoint keeps that lock. With `FOR UPDATE` in the read that follows, each transaction that lost the race waited for the shared locks of the others, so the server rolled back all of them but one, with error 1213, or 1020 on MariaDB (#379). With six racing, five failed, though each only wanted to read the row.

A shared lock asks for nothing new. It also reads the newest row, past the transaction's snapshot, which is why the read locks at all. MariaDB has no `FOR SHARE`, so it is written `LOCK IN SHARE MODE` there, which gives MariaDB `ForShare` too.

PostgreSQL's failed insert leaves no lock, so it keeps `FOR UPDATE`, which leaves the row ready to change.

## Alternatives considered

- A plain read: under `REPEATABLE READ` the snapshot does not show the row.
- `INSERT ... ON DUPLICATE KEY UPDATE` that changes nothing: neither the affected rows nor MariaDB's `RETURNING` tells an insert from a conflict.

## Consequences

MariaDB's `innodb_snapshot_isolation`, on by default since 11.6, refuses any lock on a row committed after the transaction's snapshot, with error 1020. A transaction that loses the race there still fails, but once: the retry's snapshot holds the row, so `ant.Attempts(2)` is enough, where the deadlock could come again on each retry.

Two transactions that lost the same race and then both change the row still deadlock on MySQL and MariaDB, at the change rather than at the read. That error is retryable, so run such a transaction with `ant.Attempts`.
