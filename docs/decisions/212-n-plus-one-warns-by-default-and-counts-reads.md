---
id: 212
title: "The N+1 warning is on by default, and counts reads only"
area: tooling
status: amended
tags: [Diagnostics, RepeatLimit, N+1, Watch, Diagnose]
issues: [356]
related: [213]
changed_by: [286]
code: [tooling_diagnostics.go]
tests: [tests/features/developer_tooling/diagnostics_test.go]
---

# 212. The N+1 warning is on by default, and counts reads only

**In short:** `RepeatLimit` 0 means `ant.DefaultRepeatLimit` (10), and a negative value turns the warning off. Only reads count: a `SELECT`, or a `WITH`, by the statement's first word after comments.

> **Amended.** Reads that ant repeats itself, or that are part of a write, no longer count (decision 286).

## Decision

`WithDiagnostics(Diagnostics{})` read as "turn diagnostics on" but left the N+1 warning off, because `RepeatLimit` 0 meant off (#356). The plan proposed on the issue is taken as written: 0 is the default of 10, a negative value is off, and a `Budget` stays off at 0, since a time budget depends on the app. The alert names the limit it used.

Writes no longer count. The alert says "looks like N+1: consider Include", which is advice about reads; inserting rows one at a time, as a seed or import loop does, repeated the `INSERT` and warned about something `Include` cannot fix. With anttest failing tests on the warning (decision 213), counting writes would fail every test that seeds rows in a loop.

The read test is the statement's first word, after whitespace, parentheses and comments (ant writes a hint as a comment before `SELECT`). ant writes `WITH` only before a `SELECT`; a raw data-modifying `WITH` counts as a read, which can only add a warning.

## Consequences

An app that used `Diagnostics{Budget: ...}` alone now also gets N+1 warnings past 10 repeated reads in a scope. Set `RepeatLimit: -1` to keep the old behaviour.
