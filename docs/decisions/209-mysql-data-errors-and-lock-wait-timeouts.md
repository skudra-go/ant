---
id: 209
title: "MySQL data errors and lock wait timeouts"
area: errors
status: active
tags: [KindOf, SQLState, mysql, mariadb, IsRetryable]
issues: [472]
related: [74, 180]
changed_by: []
code: [dialect/mysql/mysql.go]
tests: [dialect/mysql/mysql_test.go, tests/features/developer_tooling/mysql_error_kind_test.go]
---

# 209. MySQL data errors and lock wait timeouts

**In short:** On MySQL and MariaDB, `KindOf` reports truncated and incorrect values as `KindInvalid` and a lock wait timeout as `KindRetry`.

## Decision

An unknown enum value, text in an integer column and a write waiting too long for a row lock all reached handlers as `KindInternal` (#472). The server's SQLSTATE alone cannot distinguish these cases. MySQL reports a general error (`HY000`) for both an incorrect integer and a lock wait timeout.

The shared dialect translates the driver number. Data truncated (1265) gets `22001` like data too long (1406). Incorrect and illegal values (1366, 1367) get `22P02`, invalid text representation. All three fall under the existing class 22 rule.

A lock wait timeout (1205) gets `55P03`, as on PostgreSQL. Mapping it to a deadlock would also make `IsRetryable` true and let `Attempts` repeat the transaction. A timeout can roll back just the waiting statement, so the handler gets `KindRetry` and automatic retries stay unchanged.
