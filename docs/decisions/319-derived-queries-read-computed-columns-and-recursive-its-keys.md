---
id: 319
title: "Derived queries read computed columns, and Recursive its keys"
area: queries
status: active
tags: [With, Column, Omit, From, FromCTE, Union, UnionAll, Intersect, Except, Recursive, RecursiveOne, Morph, computed, ErrNotImplemented]
issues: [780, 734]
related: [20, 36, 81, 88, 148, 305]
changed_by: []
code: [query.go, query_builder.go, query_plan.go]
tests: [tests/conformance/querying/set_operations_test.go, tests/conformance/querying/cte_test.go]
---

# 319. Derived queries read computed columns, and Recursive its keys

**In short:** `From`, `FromCTE`, set operations and `Recursive` read the fields their source filled `With`, by name. `Recursive` and `RecursiveOne` also read the model's key and the columns they follow the relation by, whatever `Column` and `Omit` say.

## Decision

A derived query took its source's stored columns and not its computed ones, so `q.Union(q)` gave rows whose computed field was zero, with no error (#780). It now reads each computed column from the derived table by its name. The expression runs once, in the source. A source that selects only computed columns gives only those.

SQL matches set members by position. `Union`, `UnionAll`, `Intersect` and `Except` put the second member's computed fields in the first member's order before paging. Different computed fields, or a computed field opposite a stored column, fail before SQL runs. Stored columns still match by position (#734).

The outer query has the last word, before or after `From`, as it has on stored columns (#734). `With` replaces the source's value, an explicit `Column` list leaves it out unless it names the field, and `Omit` leaves it out. A second `With` of one field replaces the first on every query, since a derived table cannot have two columns of one name.

`Recursive` joins each step on a column of the rows before it. When `Column` or `Omit` had left that column out, the statement failed. It now adds the relation's own side of the key and, for a many-to-one `Morph` relation, the type column. It adds the model's key as well: without it, SQL Server has no path of keys to end a cycle (decision 88), and `UNION` elsewhere makes one row of two that differ only in their key. Only a source that is a query without the key goes without it; `FromRaw` is taken to have it, as it is taken to have the other columns. The fields are filled in the results, as those `Include` matches rows by are. A `Column` after `Recursive` narrows them, and `Distinct` with it gives the rows that `UNION` alone gave before.

The steps of a recursive query read the table, which does not have a column that only the source of `From` or a set operation computed. `Recursive` on a query that reads such a column, named with `Column` or not, is `ErrNotImplemented`, and the error names the two ways out: `With` before `Recursive`, or `Omit`.

Rejected:

- Copying the source's expression to the outer query: it would run again, on the derived rows, and a count or a window function would give another value there.
- Leaving the computed field zero in `From(q).Recursive(...)`, as before: it is the silent loss the issue reports.
- Refusing `Recursive` after a `Column` list without the keys: ant knows which columns are missing, and `Include` adds its own.
