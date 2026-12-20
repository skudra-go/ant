---
id: 249
title: "MySQL and MariaDB spell the model's expressions themselves for drift"
area: migrations
status: active
tags: [drift, Canonical, mysql, mariadb, generated, check, default, temporary-table, SHOW CREATE TABLE]
issues: [464]
related: [57]
changed_by: []
code: [dialect/mysql/canonical.go, dialect/mysql/inspect.go]
tests: [tests/features/migrations/mysql_spelling_test.go]
---

# 249. MySQL and MariaDB spell the model's expressions themselves for drift

**In short:** `drift` makes each model table with an expression in it as a temporary table, and compares what the server says of that with the database.

## Decision

Both servers rewrite the expressions they store: MariaDB keeps `lower(a)` as `lcase(a)`, and both keep `position('a' in a)` as `locate('a',a)`. A model with a common function drifted right after `up` (#464). A list of synonyms would never be complete, as some rewrites change the expression's shape, so the server spells both sides, as PostgreSQL's does.

`information_schema` says nothing of temporary tables, so the expressions are read from `SHOW CREATE TABLE`. A scratch table in a schema was the other choice. It would commit the caller's transaction, show up for others, and stay behind after a crash.

## Consequences

- `drift` needs the `CREATE TEMPORARY TABLES` privilege on those databases. Without it the model's own spelling is compared, as before, so it can report a difference that is none.
