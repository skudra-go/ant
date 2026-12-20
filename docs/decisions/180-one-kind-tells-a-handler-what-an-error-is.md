---
id: 180
title: "One kind tells a handler what an error is"
area: errors
status: amended
tags: [KindOf, ErrorKind, KindNotFound, KindInvalid, KindConflict, KindRetry, KindUnavailable, KindCanceled, handler, http, status]
issues: [343, 449, 450]
related: [45, 69]
changed_by: [209]
code: [errors_kind.go, dialect/mysql/mysql.go, dialect/sqlserver/sqlserver.go]
tests: [tests/conformance/developer_tooling/error_kind_test.go, tests/features/developer_tooling/errors_test.go, dialect/mysql/mysql_test.go, tests/features/developer_tooling/mysql_error_kind_test.go, dialect/sqlserver/sqlserver_test.go, tests/features/developer_tooling/sqlserver_error_kind_test.go]
---

# 180. One kind tells a handler what an error is

**In short:** `ant.KindOf` answers `ant.ErrorKind` for an error, from its SQLSTATE or its sentinel, so an HTTP handler picks a status without knowing which of ant's 41 sentinels it got.

> **Amended by [209](209-mysql-data-errors-and-lock-wait-timeouts.md).** MySQL and MariaDB lock wait timeout 1205 now maps to `55P03`. Errors 1265, 1366 and 1367 join class 22.

## Decision

A handler that answers `500` for every error turns a bad cursor into a server bug, while a handler that answers `400` for every ant error blames the client for a broken connection. Neither is a reader of `IsUniqueViolation` and its siblings, since there is no one place that says how the 41 sentinels in `errors.go` differ. `KindOf` is that place: it reads the SQLSTATE where there is one, then the sentinels a request can cause, and leaves everything else `KindInternal`.

The order is: a canceled context first, since `context.Canceled` means a client that stopped waiting and maps to `KindCanceled`; a deadline next, because `context.DeadlineExceeded` is the server's own limit (a `context.WithTimeout` in the service or `http.TimeoutHandler`), so it maps to `KindUnavailable` (a 503/504) rather than "client gone"; a SQLSTATE code next, since the driver's word beats any sentinel wrapped around it; then `ErrNotFound`, `ErrConcurrency`, `ErrCursor` and `ErrPaging`, and any `ValidationError`. Kinds are seven-wide on purpose, small enough to map in a switch: `KindInternal`, `KindNotFound`, `KindInvalid`, `KindConflict`, `KindRetry`, `KindUnavailable`, `KindCanceled`.

Every foreign key failure (`23503`) is `KindConflict`, one rule with no reading of the SQL text. The earlier split guessed from a `HasPrefix("DELETE")` on the statement: a CTE delete (`WITH gone AS (DELETE ...)`), a leading comment, or a raw call to a deleting function all missed the prefix and answered `KindInvalid` for a row still referenced, and an `UPDATE` that changes a referenced key was misclassified the same way. The operation is not reliably recoverable from the text, and both sides of the split are caller-fixable conflicts, so the distinction is dropped. `FailedSQL` still carries the statement for logs, as decision 69 made safe.

The retryable and unavailable SQLSTATEs are placed by class and code. A lock timeout (`55P03`) is `KindRetry` with the deadlocks (`40001`, `40P01`), not `KindUnavailable`: the row was free until someone else took it, and a second try usually finds it free again. A full set of connections (`53300`) is `KindUnavailable`. Class `53` (insufficient resources: `53100` too many connections, `53200` out of memory) and class `57` (operator intervention: `57000`, `57014` statement timeout, `57P01` admin shutdown, `57P03` cannot connect now) are `KindUnavailable`: they are the database's state, may clear on retry or with time, and a statement timeout is the server's limit like a deadline. `25006` (read-only transaction on a replica) is `KindUnavailable` for the same reason. A code shorter than two characters, which a third-party `dialect.StateOf` may return, falls through to `KindInternal` instead of panicking on the class prefix.

Cross-dialect lock and deadlock codes are translated where the dialects distinguish them: SQLite busy (`5`/`261`/`517`, the lock-wait outcome under the DSN `busy_timeout`) maps to `40001`; SQL Server deadlock victim `1205` maps to `40P01`, and its lock request timeout `1222` to `55P03`; MySQL `1213` and MariaDB `1020` map to `40P01`/`40001`; PostgreSQL lock timeout `55P03` is `KindRetry` in `KindOf`. SQL Server's data exceptions map to class `22`, so they are `KindInvalid`: string or binary truncation (`2628`, and `8152` at older compatibility levels), arithmetic overflow (`220`, `8115`), a date or time string that will not convert (`241`) or that falls out of range (`242`), a value that will not convert to the column's type (`245`, `8114`), and division by zero (`8134`). The MySQL/MariaDB InnoDB lock-wait timeout `1205` still has no SQLSTATE translation and therefore lands in `KindInternal` (#437). Separately, `IsRetryable` and the transaction retry loop recognize only `40001` and `40P01`, so the `55P03` `KindRetry` placement is classification only and does not yet drive a retry. The new SQLSTATE rows are dialect-independent unit coverage; the database-backed `KindOf` feature test runs on PostgreSQL in CI, and each dialect's state translation has its own unit tests. `dialect/sqlserver` `TestState` pins every number the dialect translates, and a SQL Server-backed regression (`sqlserver_error_kind_test.go`) drives the division, the conversion and the out-of-range date through the driver. MySQL and MariaDB data exceptions join the same class 22 (#449): `1406` data too long → `22001`, `1264` out of range → `22003`, `1292` invalid date → `22007`, so the class-22 prefix rule classifies them `KindInvalid` as on PostgreSQL rather than `KindInternal`; `dialect/mysql` `TestState` pins the numbers and a MySQL/MariaDB-backed regression (`mysql_error_kind_test.go`) drives all three through the driver under strict mode.

Everything not listed stays `KindInternal`, so a new sentinel is a loud `500` until it is placed, rather than a quiet `400` that hides a bug. `nil` is `KindInternal` too, as with `IsUniqueViolation`.

Rejected: a status code on each error, which pins the kind to HTTP and leaves gRPC without one; a `KindOf` that returns the sentinel's message, which is the error already; classifying by string, which decision 45 already ruled out; and inferring the 23503 operation from the SQL text, which the CTE and comment cases defeat.
