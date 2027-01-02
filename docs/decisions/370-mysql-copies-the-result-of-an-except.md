---
id: 370
title: "MySQL copies the result of an EXCEPT"
area: dialects
status: active
tags: [mysql, Except, set-operation, derived-table, Delete, Update, InSub, JoinSub]
issues: []
related: [85, 333]
changed_by: []
code: [dialect/render.go, dialect/syntax.go, dialect/mysql/mysql.go]
tests: [dialect/syntax_test.go, tests/conformance/querying/set_operations_test.go]
---

# 370. MySQL copies the result of an EXCEPT

**In short:** on MySQL, ant reads the result of `Except` through one more derived table, because the server otherwise loses a row.

## Context

MySQL 8.0.46 and 8.4.13 give no row for this, where book 1 exists and is not book 2:

```sql
SELECT id FROM books WHERE id IN (
  SELECT id FROM (SELECT * FROM books WHERE id = 1 EXCEPT (SELECT * FROM books WHERE id = 2)) AS d)
```

It happens when the server knows that the first side is at most one row, as with a primary key or `LIMIT 1`, and something looks a value up in the result: `IN`, `EXISTS` or an outer join. Read alone, the same `EXCEPT` is right, and so are `UNION`, `INTERSECT` and every form on MariaDB.

ant writes an `Update` or `Delete` of such a query as `id IN (...)`, so `db.Books.Where(ant.Eq(&Books.ID, 1)).Except(other).Delete(ctx)` deleted nothing and returned `0, nil`. The random queries of `tests/property` found it.

## Decision

Where a derived table holds an `EXCEPT`, MySQL gets `(SELECT * FROM (... EXCEPT ...) AS ant_except LIMIT 18446744073709551615)`. The `LIMIT` keeps the server from merging the two. The rows are copied once more, which the other databases, MariaDB included, don't pay.

## Alternatives considered

- Write it only where a value is looked up in the result. Whether the server does that is its own choice: it turns an `EXISTS` into a join, and a join into a lookup.
- Write it only when the first side is at most one row. ant would have to know which conditions the server finds to be unique.
- The hint `NO_SEMIJOIN` helps `IN` only, not an outer join.
