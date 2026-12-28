---
id: 317
title: "A value fits the column ant made for it"
area: values
status: active
tags: [ColumnType, ulid, "[16]byte", net.IP, varbinary, binary, uint, sql.Null, NullUUID, NullDecimal, nil slice, ErrNoColumnType]
issues: []
related: [134, 138, 196, 258]
changed_by: []
code: [internal/valuer/valuer.go, dialect/postgres/ddl.go, dialect/mysql/migrations.go, dialect/sqlserver/migrations.go, dialect/bind.go, internal/meta/json.go, internal/meta/read.go, model_schema.go]
tests: [tests/conformance/value_handling/round_trip_test.go, tests/features/migrations/native_types_test.go, internal/valuer/bytes16_test.go]
---

# 317. A value fits the column ant made for it

**In short:** a `[16]byte` that stores its bytes, such as `ulid.ULID`, and a `net.IP` get a binary column, a `uint` past an `int64` is never stored negative, a nil named slice is `NULL`, and an `sql.Null` works for whatever its plain type does, or is refused by `Open`.

## Decision

Each of these passed `Open`, got a column from `EnsureCreated` and migrations, and then lost its value or failed on the first write or read.

- **A `[16]byte` that stores its bytes.** ant took every 16-byte array for a UUID. `google/uuid` stores its text, and `oklog/ulid` stores its bytes, which a `uuid` column gave back as text that `ULID.Scan` refuses. ant now asks the zero value: one that stores `[]byte` is `bytea` on PostgreSQL and `binary(16)` on MySQL, MariaDB and SQL Server.
- **`net.IP` on MySQL, MariaDB and SQL Server** was a text column, and the driver writes the address's bytes. It is `varbinary(16)`.
- **A `uint` past `math.MaxInt64`.** `database/sql` converts a `uint` to an `int64` with no check, so SQLite and SQL Server stored -1, and every later read of the table failed. It is bound as a `uint64` there, which the driver refuses, as it does a `uint64` field.
- **`sql.Null` on PostgreSQL.** Its `Value` turns a duration into a number, and pgx could not encode it, a `net.IP` or a large `uint64`. ant binds what is in it, so the `sql.Null[uint64]` that decision 138 left out works. An `sql.Null` of a slice or a map can't be read by any driver, and `Open` refuses it: a nil slice or map is already `NULL`.
- **`uuid.NullUUID` and `decimal.NullDecimal`** have the column their plain types have. Decision 134 left `NullDecimal` out, and `NullUUID` failed as a type with no column.
- **A nil slice of a named type** was stored as an empty array, where a nil `[]string` is `NULL`, so `IsNull` missed the row. A write to a column makes it `NULL`. An argument of raw SQL is as it was: a nil `[]Status` in `<> ALL(?)` is still an empty list.

SQLite keeps its column types: it stores bytes in a `TEXT` column as bytes, so both types worked there.

## Upgrading

The next `diff` changes the columns of these types. MySQL and MariaDB convert a text column of `net.IP` with its bytes kept. SQL Server refuses to convert `nvarchar` to `varbinary` without a cast, and PostgreSQL to turn `uuid` into `bytea`; the values in such a column could not be read, so drop and add it. `.Type("nvarchar(45)")` and `.Type("uuid")` keep a column as it is.

## Alternatives

- **Bind `net.IP` as text.** People keep addresses in `varbinary` columns they made themselves, and ant can't tell at that point which column a value is for. Every such row would stop matching.
- **Refuse a ULID and ask for a type.** One call would settle it, but the type says how it is stored when asked.
- **Read an `sql.Null` of a slice.** It would need a reader of ant's for each type, for something a nil slice says already.
