---
id: 304
title: "A date is the day a time shows, on every database"
area: values
status: active
tags: [utc, time, date, timestamp, time-zone, Past, Future, Today, Now, postgres, mysql, mariadb, sqlite, sqlserver]
issues: [765, 722]
related: [84, 268, 284, 303]
changed_by: []
code: [internal/valuer/day.go, internal/meta/meta.go, internal/meta/json.go, dialect/render.go, dialect/syntax.go, dialect/mysql/mysql.go, dialect/postgres/postgres.go, query_cond.go, table.go, exec.go]
tests: [tests/conformance/value_handling/local_days_test.go, tests/conformance/querying/dates_test.go, dialect/utc_test.go, internal/meta/key_test.go]
---

# 304. A date is the day a time shows, on every database

**In short:** a time for a column declared `date` is bound as the day it shows, at midnight, on all five databases. On PostgreSQL, `Past`, `Future` and `Today` on a column declared `timestamp` use the UTC clock.

## Decision

Decision 303 let a `date` keep its day on PostgreSQL. The other databases still stored the UTC day, so 2 January at midnight in Riga was 1 January there (#765). The rule now goes with `UTCTimes`, which every built-in dialect sets. MariaDB sets it too: its driver had put times in UTC, too late for ant to know which were dates.

The clock is dropped. MySQL and SQL Server compare a `date` column with the whole time they are given, so `Eq` with a time at noon found no row, and SQLite, which stores text, kept the clock in the column. A date is now midnight in UTC, which is also how it is read back. Keys follow the same rule, so `Find`, `DeleteByID` and the tracker agree on which row a local day names. The zero time stays the zero time in every zone.

`Past`, `Future` and `Today` compared a PostgreSQL `timestamp` column, which holds UTC, with `CURRENT_TIMESTAMP`, which such a comparison reads on the session's clock (#722). For a column the model declares `timestamp`, with or without a precision, they now use `CURRENT_TIMESTAMP AT TIME ZONE 'UTC'`, from `Syntax.NowWithoutZone`. It is still the transaction's clock. A `timestamptz` column is compared as before, and `Today` on it is the session's date.

## Consequences

A row written before this change by a process outside UTC keeps the day it was given, which on MySQL, MariaDB, SQL Server and SQLite may be the one before or after. A SQLite `date` column that holds a clock no longer equals its day. `UPDATE t SET day = date(day) || ' 00:00:00+00:00'` takes the clock off.

ant goes by the type the model declares. A `timestamp` column that a model does not declare, or one whose type is a domain, is still compared with the session's clock, and an argument of a raw query is still bound in UTC. A server that fills a `timestamp` column with `DEFAULT now()` writes the session's clock, so it needs a session in UTC, as on MySQL (decision 284).

## Alternatives

- **Keep the UTC day outside PostgreSQL, and document it.** The same program would then store different days on different databases, with no error.
- **Keep the clock and cast the column in conditions.** A cast on the column keeps the database from using its index.
- **Set the session's time zone to UTC on every PostgreSQL connection.** It would change what raw SQL returns in applications that set their own.
