---
id: 188
title: "Load keeps generated keys ahead of the rows it writes"
area: testing
status: active
tags: [anttest, Load, fixtures, sequence, identity, IDENTITY_INSERT]
issues: [428, 448]
related: []
changed_by: []
code: [anttest/anttest.go]
tests: [tests/conformance/testing/anttest_test.go]
---

# 188. Load keeps generated keys ahead of the rows it writes

**In short:** when a fixture file gives the keys the database would generate, `anttest.Load` makes sure the next row a test inserts gets a key past them. On PostgreSQL it moves the column's sequence or identity forward to the largest value in the table. On SQL Server it writes those rows with `IDENTITY_INSERT` on. MySQL, MariaDB and SQLite already do this themselves.

## Decision

Fixtures name their keys so that other files can point at them (`posts.json` gives `"user_id": 1`). Before this change, two databases broke the first insert a test made afterwards (#428):

- PostgreSQL doesn't move a sequence when a row gives its own value, so the next insert took key 1 and failed with a duplicate key.
- SQL Server refuses a value for an `IDENTITY` column unless `IDENTITY_INSERT` is on for that table, so `Load` itself failed with error 544.

On SQL Server, `Load` now finds the table's identity column and writes each row that sets it as one batch: `SET IDENTITY_INSERT ... ON`, the `INSERT`, then `SET IDENTITY_INSERT ... OFF`. Being one batch keeps all three on one connection, both outside a transaction and in `Isolate`. SQL Server moves the identity seed past explicit values by itself.

On PostgreSQL, after a file's rows are written, each column that `pg_get_serial_sequence` reports as backed by a sequence gets `setval` to the table's largest value. The same happens before a row that leaves out a column the rows before it gave, so that row's generated key comes after theirs (#448). This only happens when that value is past where the sequence stands; a sequence that's already further on stays where it is, so a test sharing the database never sees a key handed out twice.

A sequence never goes back, and a rollback doesn't undo `setval` or a moved identity seed. So `Isolate`'s rollback removes the rows but leaves the sequence where `Load` put it. This only costs some unused key values.

Rejected: telling users to leave keys out of fixtures. Files that refer to each other need fixed keys. Also rejected: resetting the sequence after the test. That would hand the same keys out again to tests running in parallel on the same database.
