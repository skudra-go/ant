---
id: 200
title: "A value is cast to an enum only where the enum is a type of its own"
area: dialects
status: active
tags: [Syntax.NoEnumTypes, Syntax.UntypedValues, qb.Cast, Case, SetExpr, InsertFrom, Values, enum]
issues: [305]
related: [172, 196]
changed_by: []
code: [write_assign.go, qb/qb.go, dialect/render.go, dialect/syntax.go, query_subquery.go]
tests: [dialect/enum_cast_test.go, tests/conformance/value_handling/enum_test.go]
---

# 200. A value is cast to an enum only where the enum is a type of its own

**In short:** a CASE set into an enum column casts its values to the enum's type, quoted, on PostgreSQL alone; and the values of a VALUES source are cast to their columns' types only where the database needs it.

## Decision

PostgreSQL reads a bound value inside a CASE as text, and text does not assign to an enum column, so `SetExpr` with a `Case` cast each value to the enum. It wrote `CAST(? AS name)` on every database, which MySQL, SQLite and SQL Server refuse as they have no such type, and it wrote the name unquoted, which PostgreSQL refuses for a name such as `"Shout Status"`.

`qb.Cast` has `Enum`, which marks a cast to an enum type. The renderer quotes its name, and leaves the cast off where `Syntax.NoEnumTypes` says the database holds an enum in a plain column (MySQL, MariaDB, SQLite, SQL Server).

A VALUES source (`InsertFrom`, `Values`) casts each bound value to its column's type for PostgreSQL, which would otherwise read it as text. Its cast to an enum is marked the same way, so the enum's name is quoted there too. Now that every database has column types, `Syntax.UntypedValues` says which take a value's type from the value (MySQL, MariaDB, SQLite), so they get no casts.
