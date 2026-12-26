---
id: 293
title: "A condition on a picked has-one is about the picked row"
area: queries
status: active
tags: [HasOne, Join, LeftJoin, Latest, Oldest, HasOneThrough, Morph, IgnoreFilters, ErrNotImplemented, has-one]
issues: [718]
related: [65, 163]
changed_by: []
code: [relation_joined.go, query_cond.go, query_builder.go, qb/qb.go]
tests: [tests/conformance/relations/has_picked_test.go]
---

# 293. A condition on a picked has-one is about the picked row

**In short:** `HasOne`, `Join` and `LeftJoin` through a relation with `Latest` or `Oldest` read the row that `IncludeOne` loads, not all of the rows it is picked from.

## Decision

[Decision 65](065-scoped-relations-use-the-same-filter-path.md) says that `Latest` and `Oldest` apply wherever the relation is used, and [decision 163](163-includejoined-applies-the-relations-own-conditions.md) made that true for `IncludeJoined`. The other two still matched any row: "customers whose last order is paid" found everyone who ever paid, and a join returned a customer once per order (#718).

They now add the same condition, `related.key = (SELECT key ... ORDER BY <pick>, key LIMIT 1)`.

- `HasOne` with no conditions leaves it out. If there is any row, there is a picked one.
- A join through another table adds it to the table in between as well. Otherwise a left join keeps a row for each of that table's rows, with no target.
- The subquery applies the filters the join applies, so `IgnoreFilters` lifts them in both.
- A target with no single-column key can't be named this way: `ErrNotImplemented`, as for `IncludeJoined`. Before, the answer was wrong with no error.

A `Morph` type on the owner is read from the owner here too, also where the relation is to the owner's own table.

## Alternatives

- **`NOT EXISTS` a better row.** It needs no key, but "better" must be written for each placement of NULLs and each tie, and MySQL runs it for every pair of rows.
- **A new helper, with `HasOne` left as it was.** The relation is declared as one row. Two answers to "what is the last order" is the bug.
