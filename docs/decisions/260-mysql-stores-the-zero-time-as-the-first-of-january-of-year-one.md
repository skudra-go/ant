---
id: 260
title: "MySQL stores the zero time as 1 January of year 1"
area: values
status: active
tags: [time, zero time, mysql, mariadb, NO_ZERO_DATE, sql_mode, ZeroTime]
issues: [389]
related: [25, 192, 235]
changed_by: []
code: [dialect/syntax.go, dialect/render.go, dialect/mysql/mysql.go]
tests: [tests/conformance/value_handling/times_test.go]
---

# 260. MySQL stores the zero time as 1 January of year 1

**In short:** On MySQL a zero `time.Time` is bound as `0001-01-01 00:00:00`, since the server's default `sql_mode` refuses the `0000-00-00` its driver writes. MariaDB keeps `0000-00-00`.

## Decision

A `time.Time` that is set later is zero when its row is first saved. The driver writes that as `0000-00-00`, which strict mode with `NO_ZERO_DATE`, MySQL's default, refuses, so the insert failed with error 1292 (#389). The other databases store the zero time as what it is. MySQL's `DATETIME` can hold that date too, and it reads back as a time whose `IsZero` is true.

The dialect names the text in `Syntax.ZeroTime`, and every bound value goes through it: writes, conditions, arguments of raw queries, and a time inside a pointer, `sql.Null` or a secret.

MariaDB accepts `0000-00-00`, and rows hold it. Binding another value there would stop a condition from finding them.

## Alternatives considered

- An error that names the field and suggests `*time.Time`: the same model works on the other four databases, and the zero time has a value MySQL can store.

## Consequences

- A `TIMESTAMP` column on MySQL starts in 1970 and still refuses the zero time. ant's own columns are `datetime(6)`.
- A MySQL database whose `sql_mode` allows `0000-00-00` can hold rows with it. They still read as the zero time, but a condition on the zero time no longer finds them.
