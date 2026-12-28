---
id: 313
title: "An enum on a slice is an array of the enum on PostgreSQL"
area: models
status: active
tags: [postgres, enum, ColumnBuilder.Enum, array, Values, InsertFrom, "42846"]
issues: [781]
related: [134, 200, 248, 312]
changed_by: []
code: [model_schema.go, query_subquery.go, model_config.go, internal/exec/rows.go, dialect/postgres/pgxext/read.go, internal/valuer/pgarray.go, schema/diff.go, dialect/postgres/ddl.go]
tests: [tests/features/migrations/enum_array_test.go, tests/conformance/value_handling/enum_test.go, dialect/postgres/ddl_test.go]
---

# 313. An enum on a slice is an array of the enum on PostgreSQL

**In short:** `.Enum("tag_kind", ...)` on a `[]string` makes the column `tag_kind[]`, as a `[]string` without it is `text[]`.

## Decision

`.Enum` gave every column the enum's own type. On a `[]string` that was a column that holds one value: a `text[]` could not change to it (`cannot cast type text[] to tag_kind`), and in a new table every insert failed (#781).

The column is now an array of the enum when the field would be an array without `.Enum`. So a slice that says itself how it is stored, such as one that is a `Valuer`, keeps the enum's own type, and `postgres.Array[string]` gets an array. The casts of a `Values` or `InsertFrom` source use the same type.

When the PostgreSQL type is unknown to the driver, named string slices and slices of a named string read its array text on both driver paths. They need no registration for each enum's array type. Known types keep the driver's decoder. Writes and SQL expressions still use the native database type.

Refusing the model was the other choice. It was rejected because the array already worked when the model named it, with `.Enum("tag_kind", ...).Type("tag_kind[]")`, and only the type ant chose was wrong.

A flag on `Types.Enum` that asks the dialect for the array was rejected too, as every part a project wrote itself would stop compiling. The dialect still decides: the column is an array only where its own `ColumnType` gives the Go type one.

## Consequences

- A project whose snapshot has a scalar enum for a slice gets a type change in its next `diff`. Each stored label becomes a one-element array; `NULL` stays `NULL`.
- Changing an array to an array of another enum converts through `text[]`. Labels absent from the new enum still stop the migration.
- On the other databases `Open` refuses a plain slice, with or without `.Enum`, as before.
