---
id: 368
title: "A time read from a SQL Server datetime finds its row"
area: values
status: active
tags: [datetime, datetime2, sqlserver, bind, DateTimeSteps, After, cursor, token, drift, adopting]
issues: [842]
related: [76, 294, 303, 304]
changed_by: []
code: [dialect/render.go, dialect/syntax.go, dialect/sqlserver/sqlserver.go, internal/valuer/day.go, internal/meta/json.go, write_assign.go, write_merge.go, query_expr.go, query_subquery.go, relation_include.go, relation_pivot.go, track_unit.go, migrate/operate.go]
tests: [tests/conformance/value_handling/datetime_column_test.go, tests/conformance/value_handling/datetime_join_column_test.go, tests/conformance/performance/datetime_cursor_test.go, tests/conformance/migrations/undeclared_datetime_test.go, dialect/utc_test.go]
---

# 368. A time read from a SQL Server datetime finds its row

**In short:** a time for a column declared `datetime` binds as the text of that datetime, when it is a time that the driver reads from one. `drift` says to declare the column where a model leaves it out.

## Decision

SQL Server keeps a `datetime` in steps of a 300th of a second. The driver reads .0033333 as .003 and binds a time as a `datetimeoffset`. To compare the two, the server widens the column to .0033333, so the time just read equaled no row (#842). `Eq` and `In` missed it, `After` with the newest first gave the same page forever, and `SaveChanges` returned a `ConcurrencyError` for an unchanged row with a `datetime` in its key or as a token.

Text beside a column takes the column's type, so `2026-01-02T10:00:00.003` becomes the `datetime` it was read from. That layout means the same in every session language. ant knows the column's type only from the model, so this needs `b.Column(&X.At).Type("datetime")`, which adopting such a table asks for anyway. Without it `drift` reports the column, and now says what comes of it.

Only a time that the driver can read from a `datetime` binds so: from year 1753, in milliseconds that end in 0, 3 or 7. Any other binds as before. Rounded to a step, the bound in `at <= 23:59:59.999` is the next midnight, and its rows would match. SQL Server refuses text before 1753 or with more than three decimals.

A key that relates two models binds for the column it is compared with, not for the one it was read from: the foreign key in `Include`, `Related` and `SaveChanges`, and the join table's column in `Link`, `Unlink`, `SyncLinks` and a relation through another. The model of a join table says what its columns are, also when it has no filters; without one they have the types of the keys they refer to, as ant creates them. Text beside a `date` takes that type and loses its clock, so a `datetime` key bound by its own type was the whole day, and `Unlink` deleted the day's links. Where two models of one join table declare it differently, the key binds as before. The value read stays the one that pairs rows in Go.

`Values` and `Coalesce` bind times, not text. No column stands beside the value there, so text would make the expression an `nvarchar`, which a `Scan` that takes a time refuses, or a `datetime` only when the time is a step. The type of an expression must not hang on the time bound in it: `DATEADD` of a millisecond to .003 gives .004 in one type and .003 in the other.

`PrepareBulk` gives times, not text, since a bulk loader converts them itself.

## Consequences

- A column of `Values` is a `datetimeoffset`, so a `Merge` or a join that matches it with a `datetime` finds no row for a time such as .003, as before this change. So does a comparison with a `Coalesce` of such a column. A cast to `datetime` would round a time between the steps and fail for the zero time.
- `Link` sends its keys to SQL Server in one list. One target whose key was given between the steps, and not read since, makes the whole list a `datetimeoffset`, and a pair already linked is then inserted again, which the primary key refuses, as before this change.
- A row written with a time between the steps, such as `time.Now()`, holds the step in the database and the time given in memory. Until it is read again, a condition or a save that compares that time, as a key or a token, finds no row, as before this change.
- An argument of a raw query has no column, and binds as before.
- `smalldatetime` and `datetime2(n)` hold what the driver reads from them, and need nothing.

## Rejected alternatives

- **`CAST(@p AS datetime)` around the value.** It rounds every time, with the wrong midnight above, and fails for the zero time.
- **The driver's `mssql.DateTime1`.** It rounds too, and ant does not import the driver.
- **Reading the column types when a context opens.** It would work with no declaration, at the cost of a query and a right to read the catalog for every application.
