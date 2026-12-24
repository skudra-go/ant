---
id: 279
title: "A table named like a type is read for its columns' types"
area: tracking
status: active
tags: [SaveChanges, UpdateMany, batch, UPDATE FROM, VALUES, postgres, pg_catalog]
issues: [625]
related: [265]
changed_by: []
code: [dialect/builtin_types.go, dialect/render.go]
tests: [dialect/rows_test.go, tests/conformance/change_tracking/save_changes_test.go]
---

# 279. A table named like a type is read for its columns' types

**In short:** on PostgreSQL, changed rows of a table called `line`, `money` or another built-in type take their types from `(SELECT "column" FROM "table" LIMIT 0)`, which needs `SELECT` on those columns. Every other table keeps the cast to its row type.

## Decision

Decision 265 types the values of a shared `UPDATE` with `(NULL::"table")."column"`. PostgreSQL looks a type up in `pg_catalog` before the rest of the `search_path`, so for a table called `line`, `path`, `money`, `name` or `interval` it found the built-in type, and saving two changed rows failed while saving one worked (#625).

A name in `FROM` is always a relation, so such a table is now read for its columns' types. `LIMIT 0` returns no rows, which makes each value NULL and keeps its type. A table with a schema keeps the cast, since its name can mean only one type.

**The list.** ant has the names of the types in `pg_catalog` of PostgreSQL 14 to 19. Each table and view there has a row type, and most types an array type, which is the name with an underscore before it. A test compares the list with `pg_type` of the server it runs on, so a type that a new version adds is noticed.

**Rejected:** the subquery for every table, which needs no list. It reads the columns, so PostgreSQL asks for `SELECT` on each of them, and a role that has `UPDATE` on a table but `SELECT` on its key only could no longer save two rows. With the list, only saves that failed before need it. Adding a schema to the cast was rejected too: a model often names none, and ant does not know which one the `search_path` leads to.
