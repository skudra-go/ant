---
id: 256
title: "A session is a diagnostics scope of its own"
area: tooling
status: active
tags: [Session, Diagnose, Diagnostics, anttest, Isolate, N+1, testing]
issues: [524]
related: [212, 213]
changed_by: []
code: [ant.go, tooling_diagnostics.go]
tests: [tests/features/testing/anttest_test.go, tests/features/developer_tooling/diagnostics_test.go]
---

# 256. A session is a diagnostics scope of its own

**In short:** A `Session` taken from a context `Diagnose` made, such as the one `anttest.Isolate` returns, counts its statements apart. A test that sends many requests checks each request, not their sum.

## Decision

Decision 213 made the whole test one scope, because a test rarely runs a read 10 times unless it loops. Handler tests break that: one test sends a dozen requests, each looks up the signed-in user once, and the sum passed the limit. The Conduit example failed 8 of its tests this way, with no N+1 in its code.

A session is one unit of work, and the docs give each request one. So it is the scope the check is after. `Session` starts new counts for each `Diagnose` scope it inherits, with the same limits and `Alert`. Statements on the context itself, outside any session, still count together, and so does a transaction begun on either.

Only `Diagnose` scopes are renewed. Diagnostics from `WithDiagnostics` count per context from `Watch`, whatever session runs the statement.

## Alternatives considered

- Let a context from `Watch` be the scope in a test too: it needs a middleware that many apps do not have, and their handler tests would still fail.
- A higher limit in tests: a busy handler test passes any limit, and a real N+1 over a few rows would pass under it.

## Consequences

A loop that opens a session for each row is not caught. A handler that uses the `Isolate` context directly, with no session, still counts with the rest of the test.
