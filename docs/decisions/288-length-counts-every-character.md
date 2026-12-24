---
id: 288
title: "Length counts every character"
area: queries
status: active
tags: [Length, CHAR_LENGTH, LEN, REPLACE, trailing-spaces, characters]
issues: [646]
related: []
changed_by: []
code: [query_expr.go, qb/qb.go, dialect/syntax.go, dialect/render.go, dialect/mysql/mysql.go, dialect/sqlserver/sqlserver.go]
tests: [tests/conformance/querying/length_test.go]
---

# 288. Length counts every character

**In short:** `Length` is `CHAR_LENGTH` on MySQL and MariaDB, and `LEN(REPLACE(x, ' ', '.'))` on SQL Server, so it is the number of characters on every database.

## Decision

`LENGTH` counts bytes on MySQL and MariaDB, and SQL Server's `LEN` leaves out the spaces at the end (#646). `Length` now marks its `qb.Func` with `Chars`, and `Syntax.CharLength` says how a dialect counts characters. A `LENGTH` the application writes with `ant.Func` is its own, and is sent as it is.

A column of bytes keeps the database's own length: it has no characters.

## Alternatives

- **`LEN(x + '.') - 1`.** SQL Server cuts the joined text at 8,000 bytes when the column is not a `MAX` type, so the longest texts come out one short.
- **`DATALENGTH(x) / 2`.** It is right for `nvarchar` only, and ant does not know the type of a column the application declared.
