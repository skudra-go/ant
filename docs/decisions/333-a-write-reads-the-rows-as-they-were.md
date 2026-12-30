---
id: 333
title: "A write reads the rows as they were"
area: dialects
status: active
tags: [mysql, mariadb, sqlite, Update, Delete, Upsert, SetExpr, SumRelated, self-read, error-1093, derived-table]
issues: []
related: [38, 85]
changed_by: []
code: [dialect/writes.go, dialect/render.go, dialect/syntax.go, qb/qb.go]
tests: [dialect/writes_test.go, tests/conformance/writing/rows_as_they_were_test.go, tests/property/query_test.go]
---

# 333. A write reads the rows as they were

**In short:** on MySQL, MariaDB and SQLite, the values and conditions of a bulk `Update`, `Delete` or upsert read each row as it was before the statement, as they do on PostgreSQL and SQL Server.

## Decision

In the SQL standard, an `UPDATE` reads the old rows only. Three databases differ, and the same call gave other values there, with no error:

- **MySQL and MariaDB run `SET` from left to right.** `Update(ctx, Inc(&Books, 1), SetExpr(&Before, Col(&Books)))` stored the new number in `Before`. `ON DUPLICATE KEY UPDATE` does the same.
- **On MySQL and SQLite, a subquery in `SET` sees rows the statement changed already**, as `SumRelated` over a relation of the model to itself does.
- **On MySQL, so does one in `WHERE`** if it refers to the row. Decision 85 puts it in a derived table, which MySQL fills again for each row. An `Update` skipped rows that matched, and a `Delete` kept some.

The renderer now watches the parts of a write on these databases, as it writes them, for the assigned columns and the table they read. A write that reads neither, as nearly all do, stays as it is. Otherwise:

- A value that reads a column goes before the assignment of that column.
- If no order works, as when two columns trade places, or a part reads the table, MySQL and MariaDB join the table to a derived one: `UPDATE t JOIN (SELECT t.id AS ant_k1, ... FROM t WHERE ... LIMIT ...) AS ant_rows ON t.id = ant_rows.ant_k1 SET ...`. It holds the keys of the rows and the values that need it, and is filled once, before the first write, with the rows locked. The `LIMIT` keeps it from being merged.
- SQLite works out every value first when the `UPDATE` has a `FROM`, so it gets `FROM (SELECT 1)`.
- An upsert has no row to join, so columns that trade places in one return `ErrUnsupported` on MySQL and MariaDB.

`qb.Update` and `qb.Delete` have `Keys` for this, which ant fills. A statement made by hand without them is written as decision 85 has it.

MySQL folds a literal `1 = 0`, which ant writes for an empty list, as it prepares the statement. If that drops a subquery which reads the table, it refuses the write with error 1093, whatever derived table is around it. So inside the derived table the constant is `CONNECTION_ID() = 0`, which MySQL learns only when the statement runs.

## Alternatives

- Wrap only subqueries that refer to the row: it takes knowing whose column a name in raw SQL is, and the join is right for all of them.
- `WHERE id IN (SELECT ...)` rather than a join: MySQL runs it as well as the join, but it cannot carry the values that `SET` needs, so there would be two forms.
- MariaDB's `SIMULTANEOUS_ASSIGNMENT` mode: it belongs to the connection, which is the application's, and MySQL has none.
