---
id: 213
title: "anttest fails a test on an N+1 read or a cartesian join"
area: tooling
status: active
tags: [anttest, Isolate, Diagnose, Diagnostics, N+1, testing]
issues: [524]
related: [212]
changed_by: []
code: [anttest/anttest.go, tooling_diagnostics.go]
tests: [tests/features/testing/anttest_test.go, tests/features/developer_tooling/diagnostics_test.go, tests/conformance/testing/anttest_test.go]
---

# 213. anttest fails a test on an N+1 read or a cartesian join

**In short:** `anttest.Isolate` counts every statement of the test as one diagnostics scope, and fails the test on a warning. `anttest.NoDiagnostics()` turns it off for a test, and `anttest.Diagnostics(d)` changes the limits. The scope comes from a new `ant.Diagnose(db, d)`.

## Decision

Diagnostics only counted in a context from `ant.Watch`, and only on a context opened `WithDiagnostics`, so tests, where these patterns are cheapest to catch, never saw them (#524).

- A test is a natural scope, so the scope belongs to the context `Isolate` returns, not to a `context.Context` the test would have to thread through. `ant.Diagnose(db, d)` returns a copy of `db` (in its transaction, if any) whose statements all count in one scope, the way `Session` returns a copy with its own options. `db`'s own diagnostics keep working.
- The default limits are the library's (decision 212): N+1 past 10 repeated reads, and cartesian joins. A small test database rarely runs a read 10 times, so the check fires on real loops, not on table-driven tests that read a few times.
- The warning is `t.Error`, not `t.Fatal`: the test runs to the end, and reports every pattern it hit.
- Opt-out is per call: `Isolate(t, db, anttest.NoDiagnostics())`. A package that wants it off wraps `Isolate` in its own helper.

The check found an N+1 in anttest itself: `Load` read each column's sequence with its own query. It now reads them in one.

## Consequences

A test suite that reads rows one at a time in a loop more than 10 times fails after upgrading. The failure names the statement and the way to turn the check off.
