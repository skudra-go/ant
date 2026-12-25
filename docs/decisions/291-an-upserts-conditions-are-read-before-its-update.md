---
id: 291
title: "An upsert's conditions are about the row as it was, on MySQL and MariaDB too"
area: writes
status: active
tags: [Upsert, InsertMany, InsertFrom, WithConflict, global-filter, version, mysql, mariadb, on-duplicate-key, user-variable]
issues: [715]
related: [91, 204, 208, 271]
changed_by: []
code: [write_upsert.go]
tests: [tests/conformance/writing/upsert_filter_test.go, write_upsert_internal_test.go]
---

# 291. An upsert's conditions are about the row as it was, on MySQL and MariaDB too

**In short:** On MySQL and MariaDB an upsert's update is written whole or not at all, even when it changes a column that the model's filters or its version check read, and a row it writes outside the filters is still a write.

## Decision

`ON DUPLICATE KEY UPDATE` takes no `WHERE`, so `guardSet` puts the model's filters (decision 208) and a copy's version (decision 91) into each assignment as a `CASE`. The database runs the assignments in order, and each sees what those before it set. Decision 91 put the version's assignment last for that reason. A filter's column had no such care: once `status` was set to a value the filter `status <> 'closed'` leaves out, every assignment after it kept the stored value. `InsertMany` and `InsertFrom` stored half a row and returned no error.

Now one place handles both kinds of condition:

- **One assigned column that the conditions read** goes last, as the version did. The SQL is otherwise as before. This is the common case, such as a tenant filter.
- **Otherwise** the first assignment keeps the answer in a user variable, `(@ant_guard := CASE WHEN ... THEN 1 ELSE 0 END) = 1`, and the others test `@ant_guard = 1`. That is for two such columns, for a moved assignment whose value reads other columns, which would then see their new values, and for conditions whose columns ant can't list, as in raw SQL and subqueries. Every row's first assignment sets the variable before anything reads it, so nothing is left over from another row or statement.

A filter is built once for an upsert's update, rather than once for each assignment.

`Upsert` then reads the row back with a `SELECT`, which carried the filters as well. A row written outside them was not found, so `Upsert` undid the write and returned `false` with no error. The filters are there for a conflict on a hidden row, which the update leaves alone and which counts no changed row. So the `SELECT` carries them only when the count is zero.

## Alternatives

- **The variable always.** It needs no look at the conditions. But MySQL 8 deprecates setting a variable inside an expression, and some proxies pin the session or refuse it, so ant uses it only where order can't do the work.
- **`ErrUnsupported` where order isn't enough.** PostgreSQL and SQLite accept the same call.
- **A locking `SELECT` first.** It costs a round trip, and `InsertMany` would need it for every batch.
- **Reading back through the filters and returning an error when nothing is found.** The write is one the caller asked for, and PostgreSQL makes it.
