---
id: 50
title: "Three layers for migrations"
area: migrations
status: amended
tags: [schema, migrate, Config.Render, schema.Dialect, ErrUnsupported, layers, postgres]
issues: []
related: [49]
changed_by: [194]
code: [schema/dialect.go, schema/diff.go, migrate/engine.go, dialect/postgres/ddl.go]
tests: [schema/diff_test.go, migrate/migrate_test.go, tests/features/migrations/up_test.go]
---

# 50. Three layers for migrations

**In short:** schema is public data and diffing with no SQL or driver, dialect/postgres renders and inspects, migrate runs files and the CLI; schema.Dialect is a second interface returning ErrUnsupported otherwise.

> **Amended.** The three layers stay. `schema.Dialect` is no longer an interface but a struct of five replaceable parts, each dialect has one, and a project can replace a part with `ant.WithMigrations` ([decision 194](194-migration-support-is-made-of-replaceable-parts.md)).

## Decision

`schema` describes a database as plain data and works out changes, with no SQL execution and no driver. `dialect/postgres` turns changes into SQL and reads live databases. `migrate` runs files and is the CLI.

`schema` is public, not internal, so a project can replace SQL generation with `Config.Render` and read a plan's changes. Migration support is a second interface, `schema.Dialect`, so the dialects without it still compile and return `schema.ErrUnsupported`.
