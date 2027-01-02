---
id: 247
title: "History times keep the order migrations ran in"
area: migrations
status: active
tags: [applied_at, clock, repeatable, outdated, history]
issues: [556]
related: [56]
changed_by: []
code: [migrate/history.go, migrate/engine.go, migrate/operate.go]
tests: [tests/features/migrations/repeatable_test.go]
---

# 247. History times keep the order migrations ran in

**In short:** Each `applied_at` is later than every one recorded before it, whatever the wall clock says.

## Decision

A file in `code/` reruns when a versioned migration ran after it, which `up` reads from `applied_at`. A clock that was set back, as NTP or a resumed virtual machine does, made a file rerun with nothing changed, or left it alone after a migration had dropped the view it defines (#556). A record now takes the current time, or a microsecond after the newest in the history when the clock is not past that.

A sequence number in a new column would say the same, but it changes a table that every database with ant migrations has.

## Consequences

- After the clock was set back, `applied_at` runs ahead of the real time until the clock catches up.
- A script from `migrate script` records the database's own time, which another machine's `up` can be ahead of. It follows the same rule, in SQL, so a view that a script's migration dropped comes back.
