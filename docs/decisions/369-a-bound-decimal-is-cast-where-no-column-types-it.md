---
id: 369
title: "A bound decimal is cast where no column types it"
area: dialects
status: active
tags: [decimal, Case, Coalesce, Inc, MariaDB, ValueType, FloatText]
related: [205, 235]
code: [dialect/decimal.go, dialect/render.go, dialect/syntax.go, dialect/postgres/ddl.go, dialect/mysql/mysql.go, internal/valuer/decimal.go, write_assign.go]
tests: [tests/conformance/querying/expr_decimal_test.go, query_subquery_internal_test.go]
---

# 369. A bound decimal is cast where no column types it

**In short:** the drivers send a `decimal.Decimal` as text, so ant casts one that is a result of `Case` or the fallback of `Coalesce`, and on MariaDB one that is added, subtracted or multiplied.

## Decision

A database reads the text as a number beside a column. Anywhere else it stays text, and the results were wrong with no error: a `Case` of decimals ordered 100 before 9 and was over no number on all five databases, and a `Coalesce` of a price did the same on MariaDB, where one text makes the whole result text, and on SQLite, where every text is above every number. On PostgreSQL such a `Case` could not be written to a `numeric` column either.

- The value's type decides, as in decision 205, and a type with a `Value` of its own that gives something other than decimal text, such as whole cents, is left alone.
- The type is the one `Values` casts its rows to (`valuer.DecimalType`): wide, since what the result is compared with can have more digits. A value that no decimal of the database holds is a `RangeError`.
- PostgreSQL gives a value beside a column its type, so only a `Case` of nothing but values is cast there, through `Syntax.ValueType`, as for the other types it can't tell.
- A `Case` written to a column that holds text keeps the text. As a number it would come with thirty zeros after the point.
- MariaDB reads text in arithmetic as a float, so `Inc(&Accounts.Balance, 0.01)` on 12345678901234567.89 stored 12345678901234568 (`Syntax.FloatText`). There the cast is as wide as the value and no wider, since a product has the digits of both sides. A division is left alone: of two decimals it keeps four more places than the left side has, and as a float 15 digits.

## Rejected

Registering a type with each driver that sends a decimal as a number: only pgx can, and the others would still need the cast.
