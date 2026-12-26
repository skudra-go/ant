---
id: 302
title: "An ordered Include past one batch reads by parents"
area: relations
status: active
tags: [Include, IncludeOne, ManyToMany, HasManyThrough, HasOneThrough, OrderBy, loadBatch]
issues: [725]
related: [44, 263, 272]
changed_by: []
code: [relation_include.go]
tests: [tests/conformance/loading/include_order_test.go]
---

# 302. An ordered Include past one batch reads by parents

**In short:** when an ordered Include goes through a join table and its related keys take more than one statement, each statement reads all the rows of some parents, with the join table in a subquery, so the database orders each parent's rows as a whole.

## Decision

Such an Include reads the join table, then the related rows by their keys, up to 10,000 in a statement and fewer on SQL Server. Each statement came back in order, and the rows of one parent from several of them did not: `post.Tags[10000]` started again from the first name. `IncludeOne` took the first row of the first statement, which could be another row than the first of all.

Now the keys are counted once the join table is read. If they fit in one statement, or no order was asked for, nothing changes. If not, the parents are read in batches instead, with `key IN (SELECT ... FROM the join table WHERE parent IN (...))`. With a Limit, the subquery is the one that numbered the rows of each parent. The pairs read before still say which row belongs to which parent, so a row linked in between is left out, as it was.

A related row of parents in two batches is read twice.

## Rejected

- Sorting in Go. It can't follow the database's collation, or an order by an expression.
- Joining the join table in every Include. The related rows would repeat for each parent, and the common case, which fits in one statement, would pay for the rare one.
