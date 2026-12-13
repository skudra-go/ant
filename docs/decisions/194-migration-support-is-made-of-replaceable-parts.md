---
id: 194
title: "Migration support is made of replaceable parts"
area: migrations
status: active
tags: [schema.Dialect, Names, Types, DDL, Inspector, Runner, Need, WithMigrations, MigrationsOf, schematest, custom-dialect]
issues: [305]
related: [50, 49, 195]
changed_by: []
code: [schema/dialect.go, options.go, model_schema.go, migrate/cli.go, schema/schematest/schematest.go]
tests: [tests/conformance/migrations/dialect_support_test.go, tests/features/migrations/parts_test.go]
---

# 194. Migration support is made of replaceable parts

**In short:** `schema.Dialect` is a struct of five small interfaces, Names, Types, DDL, Inspector and Runner; every method takes the whole dialect, so a project replaces one part of a built-in dialect with `ant.WithMigrations` and the other parts use it, and `schematest.Run` checks the result on a live database.

## Decision

Migrations came to every database (#305), and ant lets a project bring a dialect of its own, so migration support had to be something a project can write, and change in part, not only something ant ships.

`schema.Dialect` holds a `Name` and five parts:

- **Names** quotes names, writes placeholders, and gives the longest name the database keeps.
- **Types** maps a Go type to a column type, writes literals, and says how a column holds an enum and draws from a sequence.
- **DDL** turns a plan into the changes the database makes (`Prepare`) and each change into SQL (`Statements`).
- **Inspector** reads a live database, writes a target schema as the database would store it, and compares expressions.
- **Runner** splits files, takes the migration lock, keeps the history, and explains failures.

Every method but those of Names takes the whole `*schema.Dialect` and reaches the other parts, and its own, through it. A replaced part is then what every other part uses: the table SQLite rebuilds is created by the DDL that replaced SQLite's. A part embeds the one it replaces and overrides the methods it changes.

A nil part leaves out what needs it. `Dialect.Need` names the missing part and what wanted it, wrapping `ErrUnsupported`: Names, Types and DDL generate migrations, a Runner applies them, and an Inspector checks drift and backs `EnsureCreated`.

A `dialect.Dialect` provides its support through `schema.Provider` (`Migrations()`, a new value each call), and `schema.Of` returns it. `ant.WithMigrations(m)` gives a context, `SchemaOf`, `EnsureCreated` and the migrate program `m` instead, and `ant.MigrationsOf` resolves the two for a program that has no context yet.

`schema/schematest` is the kit ant runs on its own dialects (`tests/migration_support_test.go`). A project runs it on a dialect of its own, or on a built-in one with a part replaced. `Lacks` names what a database refuses, and the kit checks that it refuses it.

Rejected:

- **Wrapping `dialect.Dialect`** for migrations. The wrapper hides the dialect's optional interfaces.
- **Optional interfaces on the parts.** A method that may be missing is a method an override can forget, and a type assertion away from being silently skipped.
- **A global registry** of dialects. A process can open two contexts on one database with different support.
