---
id: 24
title: "Raw SQL arguments"
area: queries
status: active
tags: [Raw, Bind, placeholder, slice-expansion, In, named-args]
issues: [615]
related: []
changed_by: []
code: [dialect/bind.go, query_raw.go]
tests: [dialect/bind_test.go, tests/features/querying/raw_arguments_test.go, tests/features/querying/raw_test.go]
---

# 24. Raw SQL arguments

**In short:** Raw SQL binds ? only with no $n and one ? per argument, expands slices only inside IN lists, and turns an empty slice into NULL.

## Decision

The rules are in the `dialect.Bind` documentation. PostgreSQL has a `?` jsonb operator, so `?` is only a placeholder when the query has no `$n` and exactly one `?` per argument. On PostgreSQL and SQL Server, whose own placeholders are numbered, a query with arguments, a `?` and no `$1` or `@p1` is refused if the two counts differ, as an `SQLCond` is: the database called it a syntax error near whatever followed the `?`. Where `?` is the database's own placeholder, the driver counts. A slice expands only when it fills an `IN (...)` list, so `= ANY(@ids)` keeps passing an array. A query can use one name both ways, and then binds the array and the elements apart. An empty slice becomes `NULL`, so `NOT IN (?)` with an empty slice matches nothing, unlike `ant.NotIn`.

What a quote or a comment is comes from the dialect's `Syntax`, since the databases disagree: `[` opens a name on SQL Server and an array's index on PostgreSQL, and `#` a comment on MySQL and an operator on PostgreSQL. A `?` or an `@name` inside one was bound, which changed the name or failed the query (#615).
