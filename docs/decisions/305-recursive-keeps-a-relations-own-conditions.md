---
id: 305
title: "Recursive keeps a relation's own conditions"
area: queries
status: active
tags: [Recursive, RecursiveOne, Where, Morph, Latest, Oldest, ManyToMany, HasManyThrough, ErrNotImplemented, scope]
issues: [727]
related: [36, 65, 163]
changed_by: []
code: [query.go]
tests: [tests/conformance/querying/cte_test.go]
---

# 305. Recursive keeps a relation's own conditions

**In short:** each step of `Recursive` and `RecursiveOne` applies the relation's `Where` conditions and its `Morph` type. A relation through a join table, or with `Latest` or `Oldest`, is `ErrNotImplemented`.

## Decision

The step was built from the key and the model's filters alone, so a relation that leaves out archived folders still brought them back, with everything under them (#727). A many-to-many relation of a model with itself was joined on the model's own key, as if it had no join table.

The relation's scope now goes into the step's WHERE clause. A row it leaves out ends its branch, as a row the model's filters leave out does. The rows the query starts from are not reached through the relation, so the scope does not touch them.

A relation through a join table is refused, as is one that picks a row.

Rejected:

- Joining the join table in the step: a graph can hold cycles, and SQL Server and the path of keys need their own answer for them. It can come later without breaking anyone.
- Applying the scope to the starting rows too: `Where` already says which those are.
