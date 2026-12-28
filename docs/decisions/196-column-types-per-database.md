---
id: 196
title: "Which column type each database gives a Go type"
area: migrations
status: active
tags: [Types, ColumnType, Facets, Facets.Long, varchar, nvarchar, uuid, decimal, time, bool, json]
issues: [373, 305]
related: [194, 195, 138]
changed_by: [317]
code: [dialect/mysql/migrations.go, dialect/sqlite/migrations.go, dialect/sqlserver/migrations.go, schema/dialect.go, migrate/history.go]
tests: [tests/conformance/migrations/dialect_support_test.go, tests/features/migrations/native_types_test.go]
---

# 196. Which column type each database gives a Go type

**In short:** each database gives a Go type the column that holds every value of it and reads back the same, and a string with no length gets a type with a limit where the database cannot index one without, unless `Facets.Long` asks for no limit.

## Decision

| Go | PostgreSQL | MySQL, MariaDB | SQLite | SQL Server |
|---|---|---|---|---|
| `string` | text | varchar(255) | text | nvarchar(255) |
| `string`, Long | text | longtext | text | nvarchar(max) |
| `bool` | boolean | tinyint(1) | boolean | bit |
| `time.Time` | timestamptz | datetime(6) | datetime | datetime2 |
| `decimal.Decimal` | numeric | decimal(65,30) | numeric | decimal(38,18) |
| `uuid.UUID` | uuid | char(36) | text | char(36) |
| `uint64` | numeric(20,0) | bigint unsigned | integer | decimal(20,0) |
| `int8` | smallint | tinyint | integer | smallint |
| `[]byte` | bytea | longblob | blob | varbinary(max) |
| JSON | jsonb | json | text | nvarchar(max) |

A string with no length is varchar(255) or nvarchar(255) where text has no index and no default: MySQL cannot index a text column without a prefix, and SQL Server's nvarchar(max) cannot be a key. A model sets a length, or a type, for more.

`Facets.Long` asks for a string with no practical limit. The history table's `error` column uses it, as a driver's message can be longer than 255 characters.

A UUID is char(36) on SQL Server, not uniqueidentifier: the driver reads uniqueidentifier in its own byte order, which a `uuid.UUID` scans scrambled (#373).

SQLite's integer is a signed 64-bit value, and its driver refuses a uint64 above the int64 range, so a larger value fails on write rather than wrapping. A uint64 key that the database generates is bigint everywhere ([decision 138](138-a-uint64-column-on-postgresql-is-numeric.md)).
