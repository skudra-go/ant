---
id: 261
title: "up refuses tables it has no record of"
area: migrations
status: amended
tags: [adopt, baseline, up, status, ErrNotBaselined, data loss]
issues: [469]
related: [194]
changed_by: [308]
code: [migrate/existing.go, migrate/engine.go, migrate/cli.go, migrate/config.go]
tests: [tests/features/migrations/adopt_test.go]
---

# 261. up refuses tables it has no record of

**In short:** When no migration is recorded and the database already has a table the first one creates, `status` says to run `baseline`, and `up` refuses with `ErrNotBaselined`.

> **Amended.** Decision 308 looks for an unqualified table in the first schema the file's `SET search_path` resolves to, and adds the advice to remove what a failed run made.

## Decision

After `adopt`, a database that has the schema needs `baseline`. `status` called the baseline pending there and said to run `up`. `up` then stopped at the first `CREATE TABLE`, or, with a baseline made from a MySQL dump, dropped every table first and emptied them (#469). `adopt` leaves those `DROP` statements out now, but baselines written before that still have them, and `up` should not start on such a database at all.

The check reads the tables the first migration creates out of its SQL, so it needs no marker in the file and covers projects that adopted ant earlier. It runs only when the history holds no versioned migration. A table made with `IF NOT EXISTS` does not count, as it is no conflict. The database's list of tables narrows the names down, and a query with the name as the file writes it settles which schema it is in.

## Consequences

- A first migration that drops a table and makes it again, on a database that has that table and no history, is refused. Write it with `IF NOT EXISTS`, or drop the table before `up`.
- A migration written in Go is not checked, as ant can't read what it creates.
