---
id: 365
title: "A many-to-many relation refuses the options of a foreign key"
area: relations
status: active
tags: [ManyToMany, HasManyThrough, HasOneThrough, join-table, OnDelete, OnUpdate, ConstraintName, NoForeignKey, NoIndex, ForeignKey, References, ErrBadSchema, breaking]
issues: [856, 902]
related: [44, 125, 182, 238]
changed_by: []
code: [model_config.go, internal/meta/meta.go]
tests: [tests/features/model_definition/refused_test.go, tests/features/relations/many_to_many_model_test.go, tests/conformance/model_definition/refused_test.go]
---

# 365. A many-to-many relation refuses the options of a foreign key

**In short:** `OnDelete`, `OnUpdate`, `ConstraintName`, `NoForeignKey` and `NoIndex` on a `ManyToMany` are `ErrBadSchema`, and the error says to make the join table a model, where each of its two keys takes them. So are `ForeignKey` and `References`, and all seven on a `HasManyThrough` or `HasOneThrough`.

## Context

The five options are methods of every relation, so they compiled on a `ManyToMany`, and the join table was made as if they weren't there (#856). A relation with `OnDelete(ant.Restrict)` got two keys that cascade: deleting a row took its links with it, where the model asked for the delete to fail. `ConstraintName` was dropped too, so `drift` kept asking to rename the keys of an adopted database.

## Decision

`Open`, `SchemaOf` and every use of the relation return `ErrBadSchema`, which names the relation and each option it was given. It holds for a join table that is a model too: there the model's own relations describe the keys, and the options on the `ManyToMany` were as silent.

`ForeignKey` and `References` were ignored in the same way (#902). `PivotColumns` is what names the columns of a join table, and its keys refer to the primary keys of the two models.

A `HasManyThrough` or `HasOneThrough` reads through a model that has keys of its own, so it has none that an option could be for. It refuses the same seven, and the error names the models whose relations take them.

The builder records which options were called, because their values don't tell: `NoAction` is the zero `Action`, and a relation that asked for it got `CASCADE`.

A model that configures another model's relation is `ErrWrongModel`, and its options no longer reach that relation: they would make the other model, which is right, fail for the rest of the process.

A model that carries such an option stops opening, one with `OnDelete(ant.Cascade)` too, which has the keys it asked for. Letting that one value through would make the option look supported. Taking the option out gives the schema the model has today, and a model of the join table gives any other.

## Alternatives considered

- Apply the option to both keys. A name can't be given to two keys, and `Restrict` on both would stop the delete of a document because it has labels, where only a label in use was to be kept.
- Apply it to the key of the side that declares the relation, or to the other. Either is a guess that half of the readers get wrong, and the issue's own example can be read both ways. Both sides may declare the relation, too, and would each mean another key.
- New methods that name the side, such as `OnDeleteTarget`. They double the options to say what two `BelongsTo` relations of a model already say.
