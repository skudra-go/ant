---
id: 351
title: "What a program does with migrations is a function"
area: migrations
status: active
tags: [baseline, drift, check, ErrNotBaselined, startup, testing]
issues: []
related: [190, 261, 308]
changed_by: []
code: [migrate/functions.go, migrate/operate.go, migrate/existing.go]
tests: [tests/conformance/migrations/functions_test.go, tests/features/migrations/adopt_test.go, tests/features/migrations/drift_test.go]
---

# 351. What a program does with migrations is a function

**In short:** `migrate.Baseline`, `migrate.Drift` and `migrate.Check` take an open context, as `Up` and `Status` do. `Baseline` refuses a database that lacks the first migration's tables.

## Decision

Only `Up` and `Status` took an open context. For the rest, a program with a pool called `migrate.Run` with a list of strings and a DSN. A command becomes a function when a program or a test calls it with nobody watching. Commands where a person decides (`repair`, `reset`, `squash`, `adopt`), and those that write files, stay commands.

`Drift` and `Check` do what the commands do. Their errors list every difference, so a test needs no output to read, and the `drift` command still prints the list and returns the short error.

`Baseline` has two rules that the command doesn't, since a program calls it at every start:

- It refuses a database that lacks a table the first migration creates. On an empty database it would record tables that nobody made, and `up` would never make them. The check is the one behind `ErrNotBaselined`, turned round. A table that a later migration to be recorded drops, renames or moves isn't asked for. Where the files or the database can't tell, as with a Go migration, it records.
- With no version, it does nothing in a database that has a history. The one migration not recorded there is a new one, and recording it would keep it from ever running.

The command keeps its behaviour: a person who names a version may know what the files don't say.
