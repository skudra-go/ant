---
id: 346
title: "A bulk write of one statement opens no transaction"
area: writes
status: amended
tags: [InsertMany, UpdateMany, transaction, round-trips, savepoint, WithConflict, autocommit]
issues: []
related: [38, 186, 252, 334]
changed_by: [347, 348]
code: [tx.go, write_upsert.go, track_unit.go]
tests: [tests/conformance/writing/one_statement_test.go]
---

# 346. A bulk write of one statement opens no transaction

**In short:** `InsertMany` and `UpdateMany` send no `BEGIN` and `COMMIT` around a write that is a single statement, as that writes all of its rows or none by itself.

> **Amended.** Decision 347: with `pgxext`, a write that does need a transaction sends its `BEGIN` together with its first statement. Decision 348: only PostgreSQL goes without a transaction.

## Decision

Both always opened a transaction, for rows that may need several statements. Most calls fit in one, and paid two round trips for nothing. For 100 rows beside the database that was about a quarter of the time (an `UpdateMany` went from 2.2 to 1.7 ms, an upsert from 2.3 to 1.7), and it is more over a network.

A write now goes without one if all of this holds:

- **It is one statement.** The rows fit one batch, leave the same columns to their defaults, and for `UpdateMany` can share an `UPDATE`. What the model's filters bind can still make it too large, which only rendering it tells. The write then starts over with a transaction, before anything was sent.
- **Nothing can fail after it.** Where the database fills in keys or defaults, ant reads them back and checks that there is one for each row. A trigger that drops one of the rows leaves one too few. `InsertMany` returns an error then, and with no transaction the other rows would stay, and a retry would store them twice. So rows whose keys the database generates still take one.
- **The database stops a canceled statement.** MySQL and MariaDB finish it, so there only a transaction undoes it (#686).
- **It is not in a transaction already.** There a write takes a savepoint as before, since the caller may handle its error and go on. `ant.AllOrNothing()` spares that one.

## Rejected

- Going without for generated keys too, which are the most common. It would trade a write that is all or nothing for speed, in a case that is rare but stores rows ant said it did not.
- Sending `BEGIN` together with the statement. `database/sql` has no way to do it. With `pgxext` it could, and that would cover generated keys as well; it is a change to how ant runs every transaction, so it is not part of this one.
