---
id: 240
title: "Bulk writes validate by default"
area: writes
status: active
tags: [Validate, b.Validate, WithoutValidation, WithoutHooks, Update, UpdateMany, InsertMany, Set, Conflict, Merge, ValidationError, breaking]
issues: [550]
related: [47, 157, 181]
changed_by: []
code: [lifecycle_validate.go, lifecycle_hooks.go, query.go, write_upsert.go, write_merge.go, model_config.go]
tests: [tests/conformance/lifecycle/bulk_validation_test.go, tests/features/lifecycle/validate_test.go]
---

# 240. Bulk writes validate by default

**In short:** `Update`, `UpdateMany` and `InsertMany` check a model's rules before they send anything, and `ant.WithoutValidation(ctx)` opts out.

## Decision

A rule on a model reads as a promise about what the table holds. `Insert`, `Upsert` and `SaveChanges` kept it, and the bulk writes did not: `Update(ctx, ant.Set(&Users.Age, 999))` stored 999 with no error, so the promise depended on every caller remembering to check first (#550).

- **`Update`**, with `UpdateReturning` and `UpdateSQL`, runs the field rules on each value given with `ant.Set`. It has no entity, so the model's `Validate` method does not run.
- **`UpdateMany`** runs the rules of the columns it names on every entity, then its `Validate` method.
- **`InsertMany`** runs every rule on every entity, then its `Validate` method. A zero left to a column's default is not checked, as on `Insert` (decision 157), unless a conflict's update can write it.
- **A value given with `Set` to a `Conflict` or a `Merge`** is checked as one given to `Update` is. Both stored it unchecked, `Upsert` included.

Everything is checked before the first statement, so a refused write changes nothing and needs no transaction to undo. The error is the first bad entity's, with all of its failing fields, and says which entity it is. A declared integer width is checked with the rules, as on `Insert`.

`Validate` gets a ctx bound to the transaction the call was made in, if any, as it does from `Insert`. Outside one, no transaction is open yet when it runs.

`ant.WithoutValidation(ctx)` skips the rules and `Validate` on every write, and keeps the other hooks. `ant.WithoutHooks(ctx)` still skips both, so seeding is unchanged.

Not checked, since the value is not known in Go or the rows are not ant's to send: `Inc` and `Dec`, `SetExpr` of an expression, the rows `InsertFrom` and `Merge` read, `Raw`, and `PrepareBulk`, which has no ctx to opt out with. `Query.Check` audits rows once they are stored.

## Consequences

- A backfill that relied on bulk writes skipping the rules now fails, and needs `WithoutValidation`.
- An `UpdateMany` of entities that hold only a key and the named columns runs `Validate` on entities that are not whole. Load them first, or use `WithoutValidation`.
- A model with no rules, no `Validate` method and no declared integer width pays nothing for each row.

## Rejected alternatives

- Keeping the default and documenting it: the page said so already, and nothing tells the caller who forgets.
- Running `Validate` for `Update` on an entity made of the assigned values: the other fields would be zero, so a rule across fields would judge a row that does not exist.
- Reporting every bad entity of a bulk write: a batch of thousands can fail on all of them, and the first is enough to act on.
