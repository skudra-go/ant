---
id: 182
title: "A modelled join table gets the pair unique key and full column writes"
area: relations
status: active
tags: [ManyToMany, join-table, pivot, Link, data-integrity, EnsureCreated, timestamps]
issues: [296]
related: [44, 41, 51]
changed_by: []
code: [model_schema.go, track_unit.go, relation_pivot.go]
tests: [tests/conformance/relations/many_to_many_model_test.go, tests/features/relations/many_to_many_model_test.go, relation_pivot_internal_test.go]
---

# 182. A modelled join table gets the pair unique key and full column writes

**In short:** When a `ManyToMany` join table is itself a registered model (the guide's "keep data on the join table" shape), `EnsureCreated` gives the pair a unique key and `Link` writes the join model's full row, so the documented "repeating a Link is harmless" promise holds for that shape too.

## Context

Decision 44 fixed `ManyToMany` on a model-less join table: the table is created with the pair as its composite primary key, and rows are added with `ON CONFLICT DO NOTHING` (a pair-matching `MERGE` on SQL Server). The many-to-many guide also shows modelling the join table once it carries data, and ant already half-supports that shape: `schemaBuilder.pivot` finds the table the join model creates and only checks the two pivot columns, while `pivotInsert` writes only those two columns.

That left two gaps for a `Through("...")` table that is also a registered model:

1. The model keeps its own primary key (usually `id`), so the pair has no unique constraint. The target-less `ON CONFLICT DO NOTHING` has no constraint to hit and a repeated `Link` stores a second pair (the SQL Server `MERGE` path matched the pair and stayed idempotent).
2. The pivot insert bypasses the model's column filling. An embedded `ant.Base` declares `created_at`/`updated_at` as `NOT NULL` with no default, so the first `Link` fails with SQLSTATE 23502; the key generator and `default=` columns are skipped as well.

## Decision

When the pivot table name resolves to a registered model:

- `EnsureCreated` adds a unique key on `(local, foreign)` to that table unless a primary key, unique constraint, or unique index already covers the pair. The model keeps its own primary key; the pair unique is what makes the decision-44 conflict handling idempotent for every writer, not only `Link`.
- `pivotInsert` builds each pivot row from a fresh instance of the join model, assigns the owner and target keys to the pair fields (including pointer/nullable pair columns), stamps `Version`, `CreatedAt`/`UpdatedAt` and the discriminator and runs the model's key generators exactly as `Insert` does, and refuses a zero key that nothing generates (`ErrZeroKey`). Columns the database fills — a generated zero key and `default=` fields of the fresh entity, which stay zero and are never assigned — are omitted from the column list so the defaults apply on every dialect. Emitting `DEFAULT` in the values instead would be rejected by SQLite's VALUES renderer and is illegal inside a SQL Server `MERGE` USING table-value constructor. The statement keeps the same conflict/`MERGE` shape as the model-less path; the MERGE `ON` still matches only the pair.
- Pair coverage is matched order-independently, so a reverse-ordered primary key or unique constraint on the same two columns (common when both sides configure the relation with swapped names) is recognised and no redundant unique is added to a model-less pivot table.
- `Link`, `SyncLinks`, `Toggle`, and the tracked `pivotChange` path all resolve the join model through the context's registered models, so every pivot write path behaves the same.
- `Link` remains a direct write: it does not run the join model's hooks or join the unit of work, matching the model-less pivot path.

A model-less pivot table is unchanged: it is created with the pair as its composite primary key and writes only the two key columns.

`EnsureCreated` creates missing tables and leaves existing ones as they are, so the new unique key applies to newly created tables. Existing databases that already hold duplicate pairs need a migration; the migration engine is PostgreSQL-only and is tracked separately.

## Alternatives considered

- Application-level check-then-insert in `Link`: no DDL change, but the check and insert are not atomic against concurrent writers and other write paths could still duplicate. The issue lists it as an accepted fallback, but the unique key makes the promise true for every writer.
- Refusing the modelled-pivot configuration and directing users to two one-to-many relations (decision 44's guidance for extra join columns): the documentation already teaches `Through` a modelled join table and the schema layer already prefers the modelled table, so the configuration is supported in practice; completing it is the consistent, smaller fix.
