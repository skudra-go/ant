---
id: 303
title: "PostgreSQL binds times in UTC, and a date keeps its day"
area: values
status: amended
tags: [utc, time, timestamp, timestamptz, date, postgres, arrays, raw-query, Batch]
issues: [721]
related: [76, 84]
changed_by: [304]
code: [dialect/bind.go, dialect/render.go, dialect/syntax.go, dialect/postgres/postgres.go, dialect/postgres/pgxext/pgxext.go, internal/meta/json.go, internal/valuer/day.go, write_assign.go, query_expr.go]
tests: [dialect/utc_test.go, tests/conformance/value_handling/local_times_test.go, tests/features/lifecycle/local_times_test.go]
---

# 303. PostgreSQL binds times in UTC, and a date keeps its day

**In short:** on PostgreSQL ant now binds every time in UTC, as on the other databases, so a `timestamp` column gives back the instant it was given. A column declared `date` keeps the day the time shows.

> **Amended.** A `date` keeps its day on every database, and it is bound without its clock (decision 304). `KeepsDay` is gone.

## Decision

pgx writes a time to a `timestamp` column as the clock it shows and drops its zone, and reads that clock back as UTC. In a process that is not in UTC, `time.Now()` came back hours off, beside a `CreatedAt` that was right, and a condition with a local time did not find a row saved with the same instant in UTC (#721). ant's own tables use `timestamptz` and were not affected. Tables taken over from another framework often have `timestamp`.

Times are now bound in UTC there, whatever holds them, as decision 84 says for SQLite and SQL Server. Arrays are included: the elements of a `[]time.Time` are converted in a copy. So are the arguments of `Raw` and of `pgxext.Batch`, and the rows of `pgxext.Copy`. A `timestamptz` column holds the same instant as before.

A `date` has no instant. A local midnight east of Greenwich is the day before in UTC, so a value for a column declared `date` or `date[]` keeps the day it shows, as it did before this change. The mark is put on where the field is known: writes, conditions on a field or on an expression that gives one of its values, and keys. The dialect takes it off when it binds the value (`KeepsDay`).

Rows that were saved with a local clock stay as they are. An application that saved local times to `timestamp` columns has to move the old rows to UTC once, with `SET at = at AT TIME ZONE 'Europe/Riga' AT TIME ZONE 'UTC'`.

## Consequences

An argument of a raw query has no column, so a local midnight for a `date` there becomes the day before. Give it a time in UTC, or text. A column whose type is a domain over `date` is not known to be one either.

MySQL, MariaDB and SQL Server still store the UTC day in a `date` column (#765).

## Alternatives

- **Convert only fields declared `timestamp`.** Raw queries, and models that do not declare the type, would stay wrong, and those are common on tables from another framework.
- **Look at the parameter's type.** The server says whether a parameter is a `timestamp` or a `date`, but only to pgx, after `database/sql` has the value, and ant's core does not import pgx.
- **Leave it and document it.** The error is silent, and shows only when a process runs outside UTC.
