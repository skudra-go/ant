---
id: 349
title: "A driver's error is read in one place, and never guessed"
area: errors
status: active
tags: [KindOf, SQLState, RegisterErrors, RegisterViolations, ncruces, lib/pq, net.Error, IsRetryable, IsMissingTable]
issues: []
related: [45, 180, 283]
changed_by: []
code: [dialect/syntax.go, errors_kind.go, dialect/sqlite/sqlite.go, dialect/postgres/violation.go, dialect/postgres/state.go, dialect/mysql/mysql.go, internal/errs/errs.go]
tests: [tests/conformance/developer_tooling/unknown_driver_test.go, tests/conformance/developer_tooling/lost_connection_test.go, tests/drivers/drivers_test.go]
---

# 349. A driver's error is read in one place, and never guessed

**In short:** an error ant can't read is `KindInternal`. A dialect claims only errors of its own drivers, and `dialect.RegisterErrors` teaches ant another driver everywhere at once.

## Decision

`KindOf`, `IsUniqueViolation`, `IsRetryable` and the retry of `Attempts` depend on knowing a driver's error, and guessed in both directions. Every failure of `ncruces/go-sqlite3` was `KindUnavailable`, because its errors have the methods of `net.Error`. An app's own error with `Code() int` returning 5 was SQLite's "busy", so a transaction whose callback charged a card and returned "refused" ran three times.

1. **What ant can't read is internal**, as decision 180 says. A lost or failed connection is known by the concrete types of package `net` (`*net.OpError`, `*net.DNSError`) and the sentinels of `net`, `os` and `database/sql`. The interface `net.Error` is not evidence: a missing file and an address that doesn't parse satisfy it too. The end of a stream counts only inside a failed statement, since elsewhere it is a request with half a body.
2. **A dialect claims only its own errors.** SQLite's drivers share the codes and nothing else, so a code is read from a method or a field, `ExtendedCode` or `Code`, of any integer type, on a type whose package is named after SQLite. The name of the package counts and not its path, because a path holds the name of the repository, which may be an app's.
3. **An app can teach ant a driver.** `dialect.StateOf` is the only place that reads a code. It asks the functions given to `RegisterErrors`, the last first, and then the error's own `SQLState()`. The migrate engine's `IsMissingTable`, the hint for a missing table and `ant.SQLState` all go through it. `RegisterErrors`, `RegisterViolations` and `Violation` join the stable API, although the rest of `dialect` has not.

A connection lost while a statement runs is `KindUnavailable` on every server, with SQLSTATE 08006 where the driver only has a sentinel. It is never retried by itself, since the server may have run the statement.

## Behaviour that changed

- Errors of drivers ant doesn't know, and errors with `Timeout()` and `Temporary()` that wrap no failure of the network, go from `KindUnavailable` to `KindInternal`: a handler answers 500 where it answered 503.
- An error with `Code() int` from a package that isn't named after SQLite has no SQLSTATE. `RegisterErrors` gives it one.

## Rejected alternatives

- **An option of the context.** `KindOf(err)` has no context.
- **Every type of the standard library that is a `net.Error`.** A module's path needs no dot, so an app's own package can't be told from one of the standard library, and `syscall.Errno` is one for a file that isn't there.
- **Reading the registered functions after `SQLState()`.** An app could then not correct a driver whose own code is too coarse, such as 23000 for every constraint.
