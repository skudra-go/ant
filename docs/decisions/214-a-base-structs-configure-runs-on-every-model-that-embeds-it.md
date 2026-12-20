---
id: 214
title: "A base struct's Configure runs on every model that embeds it"
area: models
status: active
tags: [Configure, ModelBuilder, embedded, Base, GenerateKey, Mixin]
issues: [341]
related: [66, 185]
changed_by: []
code: [model_config.go]
tests: [tests/conformance/model_definition/base_configure_test.go, tests/features/keys_and_identity/base_key_test.go]
---

# 214. A base struct's Configure runs on every model that embeds it

**In short:** Each struct a model embeds, at any depth, has its own `Configure(b *ant.ModelBuilder[S])` run on the model, innermost first and before the model's own. The base's probe fields stand for the model's fields at the same path. A base can carry its key generator, column types, indexes and rules once.

## Decision

An app with UUID keys wrote a base struct and still needed `ant.GenerateKey` in every model's `Configure`. A `Configure` on the base failed `Open` when the model had none (Go promoted it, and its probe was of another model), and was hidden by Go's method set when the model had one, so the first insert was `ErrZeroKey` (#341).

- The first proposal on the issue is taken: inherited configuration, typed, with the whole builder. The second, name-based column calls on `Mixin`, would have been a second, untyped way to say what the builder says.
- Order: innermost base first, then outer bases, then the model's own `Configure`, so the more specific one wins wherever two set the same thing.
- Resolution happens where every builder call resolves a column (`keyField`): a probe of `S` maps to the model's field whose Go path is `S`'s path in the model plus the field's own. Keys, generators, column settings, indexes and validation rules go through it. Relations declared on a base are not mapped; they keep failing at `Open` as before.
- An unexported embedded struct counts, as its exported fields do (decision 185).
- A `Configure` the model only has through promotion is not run a second time.

The previous behaviour, decision 66's "one that the model gets from a struct it embeds is run as it always was", is replaced: it was run on the model with a builder of the base, which failed on the first probe.

## Rejected alternatives

- `Mixin.GenerateKey(column, fn)` by column name: checked only at `Open`, and one more API next to the builder.
- Running a base's `Configure` only when the model has none: the case where the model has its own was the silent one.
