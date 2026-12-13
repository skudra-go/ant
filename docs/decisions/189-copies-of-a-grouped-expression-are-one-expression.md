---
id: 189
title: "Copies of a grouped expression are one expression to the database"
area: queries
status: active
tags: [GroupByExpr, Having, Order, Project, placeholders, only_full_group_by]
issues: [434]
related: [147]
changed_by: []
code: [dialect/render.go, dialect/syntax.go, dialect/mysql/mysql.go]
tests: [tests/conformance/querying/group_by_test.go]
---

# 189. Copies of a grouped expression are one expression to the database

**In short:** when a query is grouped by an expression that binds values, such as `Coalesce(&Customers.Region, "none")`, and the same expression is selected, filtered in `Having` or ordered by, ant writes every copy so that the database sees one expression. On PostgreSQL and SQL Server, every copy repeats the same numbered placeholders. On MySQL and MariaDB, `GROUP BY` names the selected copy by its position, and `HAVING` and `ORDER BY` name it by its alias. SQLite needs nothing.

## Decision

Each copy used to bind its values apart, as `$1` in `SELECT` and `$2` in `GROUP BY`. The database couldn't tell the two were the same, so PostgreSQL (42803), MySQL (1055) and SQL Server (8120) refused the select list. The same happened in `HAVING` and `ORDER BY`, where MariaDB refused too (1054) (#434). A plain column, or an expression whose constants sit in its SQL text, was fine.

While the select list, `GROUP BY`, `HAVING` and `ORDER BY` of one `SELECT` are written, the renderer compares each expression with the `GROUP BY` expressions that aren't plain columns, using `reflect.DeepEqual` on the nodes:

- Where placeholders are numbered, the first copy's SQL is kept and written again for each later copy, so the values are bound once. PostgreSQL and SQL Server both accept a repeated placeholder as the same expression.
- MySQL and MariaDB have only `?`, so a copy can't repeat a value (`Syntax.GroupsBySelected`). `GROUP BY` writes the position of the select item that holds the expression, and `HAVING` and `ORDER BY` write that item's alias. On both databases an alias in `HAVING` and `ORDER BY` names the select item even when a column of the table has the same name, and the test checks this.
- SQLite matches copies with different placeholders by itself, and it resolves a name in `HAVING` to a column before an alias. So it keeps the old SQL.

A nested `SELECT` has its own grouping and doesn't see the outer one's.

Not covered: on MySQL and MariaDB, an expression that is grouped by but not selected has no copy to name. So `HAVING` on it still fails there, and `ORDER BY` on it fails on MySQL. Selecting it as well makes both work.

Rejected: writing the values into the SQL text as literals. That would mean escaping that has to be right for each database and each value type, which is exactly what bound values avoid. Also rejected: wrapping the query in a derived table that computes the expression once. Every column the query names would have to be written again.
