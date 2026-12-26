---
id: 288
title: "Length counts every character"
area: queries
status: active
tags: [Length, CHAR_LENGTH, LEN, REPLACE, trailing-spaces, characters, Fixed, padding]
issues: [646]
related: []
changed_by: []
code: [query_expr.go, qb/qb.go, dialect/syntax.go, dialect/render.go, dialect/mysql/mysql.go, dialect/sqlserver/sqlserver.go]
tests: [tests/conformance/querying/length_test.go]
---

# 288. Length counts every character

**In short:** `Length` is `CHAR_LENGTH` on MySQL and MariaDB, and `LEN(REPLACE(x, ' ', '.'))` on SQL Server, so it is the number of characters on every database. A column declared with `.Fixed(n)` keeps the plain `LEN`, which leaves out its padding.

## Decision

`LENGTH` counts bytes on MySQL and MariaDB, and SQL Server's `LEN` leaves out the spaces at the end (#646). `Length` now marks its `qb.Func` with `Chars`, and `Syntax.CharLength` says how a dialect counts characters. A `LENGTH` the application writes with `ant.Func` is its own, and is sent as it is.

SQL Server pads a `CHAR(n)` or `NCHAR(n)` column with spaces, which `LEN(REPLACE(...))` counts: `"ab"` in a `CHAR(10)` would be 10, and 2 on the other databases. `Length` marks a column the model declares with `.Fixed(n)` as `Fixed`, and `Syntax.FixedCharLength` counts it with the plain `LEN`. Spaces the application wrote at the end of such a column are not counted either, since they cannot be told from the padding.

A `CHAR` or `NCHAR` column the model does not declare with `.Fixed(n)` still counts its padding on SQL Server: the statement does not say what type the column has.

A column of bytes keeps the database's own length: it has no characters.

## Alternatives

- **`LEN(x + '.') - 1`.** SQL Server cuts the joined text at 8,000 bytes when the column is not a `MAX` type, so the longest texts come out one short.
- **`DATALENGTH(x) / 2`.** It is right for `nvarchar` only, and ant does not know the type of a column the application declared.
