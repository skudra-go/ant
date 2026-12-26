---
id: 300
title: "Development logs show one line of SQL per statement"
area: observability
status: active
tags: [WithDevelopmentLogger, logging, slog, LogValues, SlowThreshold, Sensitive]
issues: [554]
related: [46, 68, 206, 207]
changed_by: []
code: [tooling_dev_logger.go, tooling_intercept.go, dialect/preview.go]
tests: [tests/features/developer_tooling/logging_test.go, tests/conformance/developer_tooling/development_logger_test.go, tooling_dev_logger_internal_test.go, dialect/preview_test.go]
---

# 300. Development logs show one line of SQL per statement

**In short:** `WithDevelopmentLogger` prints readable SQL, a call site, duration, and any row count. Structured logging remains available through `WithLogger`.

## Decision

Both loggers use the statement interceptor and the same severity rules: errors take precedence over slow statements, and ordinary statements are debug logs. Development logging uses debug as its default minimum and accepts a `slog.LevelVar` for a live level. It records the first call site outside ant and the Go standard library before sending the statement and writes one line when the outcome is known. Color is used for character devices (typically terminals), unless `NO_COLOR` is nonempty. Detection uses the standard library so it adds no root dependency.

Arguments stay as placeholders by default. With `LogValues`, the development logger substitutes supported arguments using the dialect's literal quoting and the same rules for quoted SQL regions as raw binding. An unrecognized placeholder layout stays as written. Unsupported argument types keep their placeholders. Before collapsing line breaks in SQL, the preview removes line comments that would otherwise swallow the following clause. When a break is inside a quoted region, the logger escapes it and marks the preview as commented-out SQL. Control characters are escaped in driver errors as well.

Timestamp previews follow the bound value: PostgreSQL keeps the offset and truncates to microseconds; the other built-in dialects use UTC. SQL Server truncates to 100 nanoseconds. Zero time keeps MariaDB's `0000-00-00` and MySQL's year-one value (decision 260).

Sensitive arguments show `[redacted]`. The logger does not call custom `driver.Valuer` implementations again to make a preview. If an argument is redacted or cannot be previewed, the development logger uses `SafeErrorText` even with `LogValues`: a driver error could otherwise print the hidden value.
