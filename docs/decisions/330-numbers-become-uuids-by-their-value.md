---
id: 330
title: "Numbers become UUIDs by their value"
area: migrations
status: active
tags: [uuid, primary-key, foreign-key, ALTER, warning]
issues: []
related: [11]
changed_by: []
code: [schema/change.go, dialect/postgres/ddl.go, dialect/mysql/ddl.go]
tests: [dialect/mysql/uuid_test.go, dialect/postgres/ddl_test.go, tests/features/migrations/key_to_uuid_test.go]
---

# 330. Numbers become UUIDs by their value

**In short:** a migration that changes a whole number to a UUID writes 42 as `00000000-0000-0000-0000-00000000002a`, on PostgreSQL, MySQL and MariaDB.

## Decision

An application that outgrows numbered keys changes `ID int64` to `ID uuid.UUID`, and the foreign keys with it. PostgreSQL refused the change, as it has no cast from `bigint` to `uuid`. MySQL kept the digits, `'42'`, in a `char(36)`, which no longer scans as a UUID.

The UUID is now made from the number, padded with zeros, so that a key and the foreign keys that refer to it, in other tables and other migrations, still match. The migration carries a warning that says so.

SQLite stores a UUID as text and has no types to change, so a row keeps `'1'`. SQL Server refuses to change an `IDENTITY` column, and ant says what to do instead.

## Alternatives

- A random UUID per row: the foreign keys would need a table of old and new keys, which a statement per column cannot have.
- Leave the change to the user: each table needs the same expression, and one that is missed breaks a foreign key.
