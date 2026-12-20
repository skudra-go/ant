---
id: 206
title: "Driver error text is value-free in logs and spans by default"
area: security
status: active
tags: [Sensitive, logging, LogValues, otel, SQLState, redacted, errors]
issues: [424]
related: [68, 46, 45]
changed_by: []
code: [tooling_intercept.go, errors_kind.go, contrib/otel/otel.go]
tests: [tooling_intercept_internal_test.go, tests/conformance/developer_tooling/safe_error_text_test.go, contrib/otel/error_redact_test.go, tests/features/developer_tooling/error_text_test.go]
---

# 206. Driver error text is value-free in logs and spans by default

**In short:** The logging interceptor and the otel tracer no longer copy the driver's raw `Error()` text into a log line or span unless the caller explicitly opts into values; they record `SafeErrorText`, the classified SQLSTATE and kind.

## Decision

Decision 68 wraps a `.Sensitive()` column's bound value in `qb.Secret`, so the argument list and `values` field print `[redacted]`. That protection did not cover the database's own error text: MySQL and MariaDB quote the duplicated value (`Duplicate entry 'ana@example.com' for key ...`), and SQL Server puts it in `The duplicate key value is (ana@example.com)`. The driver receives the real value, so the error it returns carries it back; logging `o.Err.Error()` and `span.RecordError(o.Err)` then wrote a sensitive value to the log or tracing backend even with `LogValues` off (#424).

`ant.SafeErrorText(err)` renders a value-free description from the classification decision 45 already provides: the normalized SQLSTATE and the `ErrorKind` label, for example `database error: SQLSTATE 23505 (conflict)`. The statement itself is still logged with placeholders and the argument count, so the failure stays actionable.

- `WithLogger` records `SafeErrorText` in the `error` attribute by default. `LogValues()` keeps the full driver text, matching its existing opt-in to values.
- `otel.Tracer` records `SafeErrorText` in both the status description and the exception event by default. The event carries a stable named `safeError` type (rather than `errors.errorString`) so `exception.type` stays meaningful, though it is no longer the driver's concrete error type. `otel.WithErrorValues()` restores the raw error, including its real type, for a trusted tracing backend.

The raw driver error is still returned to the caller unchanged and remains available via `errors.As`/`errors.Is`; only the observation sink's rendering changes.

`SafeErrorText` prints the SQLSTATE only after checking its shape (`2-5` uppercase letters/digits). The supported drivers all return server codes, but a third-party dialect's `SQLState()` is not free text, so an out-of-shape value is dropped rather than interpolated (which would otherwise allow log injection or a forged line).

### Boundary with decision 68

Decision 68 keeps a `.Sensitive()` bound value wrapped as `qb.Secret`, so the structured `values` argument field redacts it even with `LogValues`. The driver's error text is a different channel: the database echoes the real value back inside its own message. `LogValues` is the explicit "this log may contain values" switch and, per the resolution of #424, it also restores the full driver error text; the default remains value-free. Operators that need the full error while keeping sensitive arguments redacted can leave `LogValues` off and use the SQLSTATE/kind classification. The in-repo Go doc comments state this boundary; the user-facing `ant-docs` logging and tracing pages still carry the older "error text can quote a value" warning and need a companion update (deferred while the `ant-docs` repository is at its open-PR limit).

## Rejected alternatives

- Redacting quoted substrings with a regular expression was rejected: the four drivers format values differently (quoted, parenthesized, backtick identifiers), and an incomplete pattern is a leak. The SQLSTATE and kind are structural and cannot contain a bound value.
- Documenting the caveat only was rejected as the sole fix: the `.Sensitive()` contract promises the value is never logged, and the leak is reachable through the default logger and tracer. The documentation is updated to describe the opt-in instead.
