---
id: 268
title: "Date predicates use a clock with matching precision"
area: queries
status: amended
tags: [Past, Future, Now, utc, time-zone, precision]
issues: []
related: [76, 235]
changed_by: [284, 304]
code: [dialect/render.go, dialect/mysql/mysql.go, dialect/sqlite/sqlite.go, dialect/sqlserver/sqlserver.go, query_cond.go]
tests: [dialect/sqlite/sqlite_test.go, tests/conformance/querying/dates_test.go]
---

# 268. Date predicates use a clock with matching precision

**In short:** `Past` and `Future` use a clock that can be compared with the stored timestamp without losing its time zone or precision.

> **Amended.** `Today` no longer uses the database's current date on MySQL and MariaDB, but the UTC one (decision 284). On PostgreSQL, a column declared `timestamp` is compared with the UTC clock (decision 304).

## Decision

`Past` and `Future` compare timestamps against `UTC_TIMESTAMP(6)` on MySQL and MariaDB and `SYSUTCDATETIME()` on SQL Server. `CURRENT_TIMESTAMP` can be coarser than the column and uses the local server or session zone on those databases. A fresh timestamp can otherwise fail `Past` or match `Future`.

SQLite's clock functions provide milliseconds, but ant stores more precise text. For SQLite, bind one UTC host timestamp per rendered statement in the stored layout. SQLite runs in the same process as ant; using the host clock avoids losing precision or changing stored values. A query rendered again gets a fresh timestamp, and all current-time expressions in one rendering share the same value. A custom dialect's explicit `Syntax.Now` still takes precedence.

PostgreSQL keeps `CURRENT_TIMESTAMP`, including its transaction-start semantics. `Today` still uses the database's current date.
