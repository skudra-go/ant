---
id: 282
title: "Validate checks an entity before any write"
area: models
status: active
tags: [Validate, ValidationError, b.Validate, rules, handler, 422, api]
issues: [340]
related: [47, 157, 181, 240]
changed_by: []
code: [lifecycle_validate.go, lifecycle_hooks.go]
tests: [tests/features/lifecycle/validate_test.go]
---

# 282. Validate checks an entity before any write

**In short:** `ant.Validate(&signup)` runs the rules of `b.Validate` with no database and no context, and returns the error `Insert` would. It is the second point of #340, which decision 181 left open.

## Decision

Rules ran only inside a write, so a handler that calls a payment service or opens a transaction first found out too late that the request was bad, or had the rules written twice. `Validate[E](entity *E) error` configures the model on first use, as `Raw` and `TableOf` do, and runs the same check as `Insert`.

**It checks as an insert does.** A zero in a field with a default passes, since the database fills it (decision 157). An entity on its own can't say whether it will be inserted or updated, and a handler that creates something is the usual caller. An update that would write such a zero is still refused by the write.

**It leaves out the model's `Validate(ctx)` method.** That method may read the database through its ctx, and this function has neither. It is an ordinary method, so the caller can call it too.

**Only the entity's own fields are checked**, not its relations, which `Insert` reaches by walking them.

## Alternatives

- **`db.Signups.Validate(ctx, &signup)`.** It could run the `Validate` method as well, but it needs a database handle where the point is to have none, such as in a decoder or a unit test.
- **A dry run of `Insert`.** It needs a connection, and hooks may do more than check.
