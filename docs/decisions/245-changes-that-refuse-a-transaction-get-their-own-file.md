---
id: 245
title: "Changes that refuse a transaction get a file of their own"
area: migrations
status: active
tags: [Concurrently, CREATE INDEX CONCURRENTLY, ADD VALUE, ant:no-transaction, diff, Split]
issues: [382]
related: [56, 133]
changed_by: []
code: [schema/split.go, schema/script.go, migrate/generate.go]
tests: [tests/features/migrations/split_test.go, schema/split_test.go]
---

# 245. Changes that refuse a transaction get a file of their own

**In short:** `diff` writes online index builds in a second file, and new enum values the rest uses in a first one, so the rest keeps its transaction.

## Decision

One `Concurrently()` index in a diff made the whole file run outside a transaction. A type change that failed on existing rows then left the changes before it applied, and `up` refused to go on until `repair` (#382). `Plan.Split` now takes apart the two kinds of change that PostgreSQL refuses in a transaction with the rest:

- **Online indexes go last,** in `0003_<name>_indexes`, with any foreign key that points at a unique index among them.
- **New enum values that the plan uses go first,** in `0002_<name>_values`, with the schema and enum changes before them. A value can be used once it is committed, so neither file has to run without a transaction.

Refusing to mix them, and asking the user to split the change, was the other choice. It would make people edit their models twice to get what the generator can write.

An index that is dropped online stays with the rest, as a plain `DROP INDEX`, when the rest changes its table or reuses its name. The index may stand in the way of the change, and the table is locked anyway. A plan that replaces a column keeps its indexes in its transaction, as before.

## Consequences

- One `diff` can write two or three files. `--dry-run` prints them all, each under its name.
- The files need versions in order. With a `Config.Name` that gives them one version, as a name by the day does, they stay one file that runs outside a transaction.
- `Config.Render` is called once for each file, with that file's part of the plan.
