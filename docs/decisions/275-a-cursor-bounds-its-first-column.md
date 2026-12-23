---
id: 275
title: "A cursor bounds its first column, so an index finds the page"
area: queries
status: active
tags: [After, ChunkByKey, keyset, cursor, index, performance, paging]
issues: []
related: [171]
changed_by: []
code: [query_paging.go]
tests: [tests/conformance/performance/keyset_plan_test.go]
---

# 275. A cursor bounds its first column, so an index finds the page

**In short:** the condition of `After`, and of `ChunkByKey` on a composite key, starts with `a >= x`, so the database seeks to the page in an index instead of reading every row before it.

## Decision

`After` wrote only `(a > x) OR (a = x AND id > y)`. PostgreSQL, SQLite and SQL Server cannot turn that `OR` into one place in an index on `(a, id)`. They read the index from its start and dropped the rows before the page, which is what `OFFSET` does. The doc comment said that a page costs the same however deep it is, and that was true on MySQL and MariaDB alone.

The condition is now `a >= x AND ((a > x) OR (a = x AND id > y))`. The bound adds nothing to the meaning. A page after 350,000 of 400,000 rows, in ms:

| | `OR` | with the bound | `(a, id) > (x, y)` |
|---|---:|---:|---:|
| PostgreSQL | 47 | 1 | 1 |
| SQLite | 13 | under 1 | under 1 |
| SQL Server | 116 | 1 | not supported |
| MySQL | 2 | 2 | 395 |
| MariaDB | 2 | 2 | 311 |

A descending column takes `<=`. A NULL that goes last bounds the column with `IS NULL`, since only NULLs follow it. There is no bound where the rows after the cursor are not one range of the column: after a value with `NullsLast`, where the NULLs follow all values, and after a NULL with `NullsFirst`. Those pages cost what they did.

Rows that share the first column's value are still read from the first of them, so an ordering by a column with few values, such as a status, gets less from this: 16 ms instead of 38 for 100,000 rows of one value on PostgreSQL.

The key stays an ascending tie-breaker after a descending column. MySQL, MariaDB and SQL Server then have to sort, as no index read backwards gives `a DESC, id`. `ThenByDesc` on the key avoids that, and the doc comment says so. Turning the tie-breaker around for everyone would change the order of rows that apps already page through.

## Rejected

- A row comparison, `(a, id) > (x, y)`. It handles ties best, but reads the whole table on MySQL and MariaDB, SQL Server has none, and it needs one direction for all columns and none that can be NULL. It could be added for PostgreSQL and SQLite alone, as a new kind of condition in `qb` and a dialect setting, if a case with many ties asks for it.
