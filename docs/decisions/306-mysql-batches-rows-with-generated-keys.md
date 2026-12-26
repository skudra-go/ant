---
id: 306
title: "MySQL batches rows with generated keys"
area: writes
status: active
tags: [LastInsertId, auto_increment_increment, InsertMany, SaveChanges, KeyStep, generated-keys, batch, InnoDB, trigger, mysql]
issues: [751]
related: [63, 75, 122, 186]
changed_by: []
code: [write_upsert.go, track_unit.go, dialect/syntax.go, dialect/mysql/mysql.go]
tests: [tests/conformance/writing/batch_keys_test.go]
---

# 306. MySQL batches rows with generated keys

**In short:** on MySQL, `InsertMany` and `SaveChanges` write rows whose keys the database makes in batches, as on the other databases. The keys of a batch are `LastInsertId` and the ones after it, `@@auto_increment_increment` apart.

## Decision

MySQL has no `RETURNING`, and `LastInsertId` reports one key per statement, so decision 75 sent one `INSERT` per row. That was correct and about 240 times slower than a batch: 10,000 rows took 13 seconds on the same machine (#751).

InnoDB reserves all the keys of an `INSERT ... VALUES` at once, in every `innodb_autoinc_lock_mode`, because the statement says how many rows it has. So the keys are consecutive whatever other connections insert, and `LastInsertId` is the first. This was tested on 8.0 and 8.4 in lock mode 2, with eight connections inserting 500 rows a statement, some with a step of 7: tables with foreign keys, partitions, and triggers that insert elsewhere or read the table all kept to it.

The step is a session's own setting, and 7 by default under Group Replication. So `Syntax.KeyStep` asks for it on the connection that inserts, in the same transaction, once for each call and table. The answer is not kept for later calls, since the table can change between them, and a wrong key is worse than one more read.

The same query says no for the tables the rule may not hold for, and their rows go in one at a time as before:

- one with a `BEFORE INSERT` trigger, which can set `NEW.id`. Whether it does is in the trigger's text, and ant doesn't guess from text;
- one of another engine, a view, or a temporary table, which `information_schema` does not list as an InnoDB table.

Fewer than five rows go in one at a time too, without the question: it takes about as long as three inserts, so it would make a small save slower.

A user without the `TRIGGER` privilege does not see the triggers of a table. With one that sets the key, the structs would get wrong keys, so `docs/databases.md` says to grant the privilege or to use `BatchSize(1)`.

Rows with other columns the database fills are read back in one `SELECT` for the batch, by the keys worked out, as decision 186 does for keys the application gives.

Rejected: reading the keys back with a `SELECT` over a range, since rows of other connections can be in it. Counting the rows at the keys worked out, after each batch, would find a trigger that sets keys, but costs a statement for every batch and reports the mistake only after it happened.
