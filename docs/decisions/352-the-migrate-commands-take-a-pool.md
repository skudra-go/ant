---
id: 352
title: "The migrate commands take a pool of the application's"
area: migrations
status: active
tags: [Connect, DSN, driver, Wrap, Open, WithDriver]
issues: []
related: [118]
changed_by: []
code: [migrate/cli.go, migrate/config.go, ant.go]
tests: [tests/features/migrations/connect_test.go, tests/features/developer_tooling/unknown_driver_test.go]
---

# 352. The migrate commands take a pool of the application's

**In short:** `migrate.Config.Connect` makes the pool of the commands, as `ant.Wrap` takes the application's.

## Decision

The commands opened the driver name of the dialect with a DSN. That left out a driver registered under another name, one wrapped for tracing, and a connector whose password changes. `Config.Connect` gets the DSN that was given, which may be empty, and returns a pool. The commands wrap it with `Config.Options` and close it at the end. A command that needs no database doesn't call it.

A DSN isn't checked then, since `ant.Wrap` doesn't check one either.

`ant.Open` names `ant.Wrap` and `Config.Connect` when the driver it wants isn't registered.

## Rejected alternatives

- **`ant.WithDriver("sqlite3")`.** It solves the driver name alone, and isn't safe: two SQLite drivers share the name `sqlite3`, and one of them ignores the `_pragma` that `Open` checks the DSN for, so foreign keys would be off without a word.
