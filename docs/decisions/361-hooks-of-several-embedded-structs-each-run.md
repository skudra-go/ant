---
id: 361
title: "Hooks of several embedded structs each run"
area: hooks
status: active
tags: [hooks, BeforeInsert, Validate, AfterLoad, ConfigureMixin, Mixin, embedded, tenant]
issues: [843]
related: [47, 214, 274]
changed_by: []
code: [lifecycle_hooks.go, model_config.go]
tests: [tests/conformance/lifecycle/embedded_hooks_test.go, tests/conformance/model_definition/mixins_test.go, tests/features/model_definition/hook_signature_test.go]
---

# 361. Hooks of several embedded structs each run

**In short:** If a model embeds two structs with the same hook, Go promotes neither method, so ant runs each struct's hook, in the order the model embeds them. A hook of the model's own still hides them.

## Decision

Two mixins with a `BeforeInsert`, one that sets the tenant and one that sets the author, left a model with no `BeforeInsert` at all. Rows were stored without their tenant, and an insert without one wasn't refused (#843). `Configure` already runs for each embedded struct (decision 214), and so did `ConfigureMixin`, so the filter of such a mixin was there and its hook wasn't.

- Where the model has no method with the hook's name, the structs it embeds are looked through, at any depth, and each that has the hook runs it. The first error ends the write.
- Where the model has one, of its own or promoted from the one struct that has it at the least depth, that one runs, as before. So the hook of a mixin inside a base struct is hidden by that of a mixin the model embeds itself: embed both at the same depth, or give the model a hook that calls both.
- Each of those structs' methods is checked as the model's is, so one with another signature is refused at `Open` (decision 274).
- `ConfigureMixin` is looked for in the same way in a base struct that embeds two mixins. It was missed there, and with it their filters.

A model that embedded two such structs ran neither hook before, and runs both now.

## Rejected alternatives

- **Running the hook of a struct deeper down too, when a shallower one's is promoted.** `reflect` doesn't tell a promoted method from the model's own, and hiding a base struct's hook with a shallower one is how Go overrides it, so programs that do so would start to run it.
- **Refusing the model at `Open`.** It is as safe, but it stops a program that works at an upgrade, and the way out is a method on every model that calls both by hand, which the mixins are there to save.
- **Running the embedded hooks as well as the model's own.** In Go, a method on the model replaces the embedded one, and models call the embedded one in theirs, so it would run twice.
