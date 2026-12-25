---
id: 297
title: "Errors print a sensitive value as redacted"
area: security
status: active
tags: [Sensitive, redacted, errors, ConcurrencyError, NotFoundError]
issues: [740, 746]
related: [68, 69]
changed_by: []
code: [errors.go, tooling_sensitive.go, write_upsert.go, relation_pivot.go, track_unit.go]
tests: [tests/conformance/developer_tooling/sensitive_errors_test.go]
---

# 297. Errors print a sensitive value as redacted

**In short:** An error that names a row prints `[redacted]` for a key or conflict column that is `.Sensitive()`, and `ConcurrencyError.Key` still holds the value.

## Decision

An error usually ends up in the same log as the statements, so a value that `.Sensitive()` keeps out of one must stay out of the other. That holds for `NotFoundError`, `ConcurrencyError`, the conflict columns an upsert names, the refusal of a child that was not loaded, the refusal of a link that a join model's filter hides, a key that does not fit in the column it is copied to, and an insert that got no row back (#740). A new error that names a row does the same; `printed` is the helper.

A composite key is hidden as a whole when one of its columns is sensitive. Both keys of a hidden link are hidden when either side's key, or either column of the join model, is sensitive, since the two columns hold what the keys hold.

`ConcurrencyError.Key` keeps the value. An application needs it to load the row again after a conflict, and code that reads the field already does so on purpose. `NotFoundError.Key` stays nil for such a key: the caller has just passed it.

What a driver says is not covered. Its message can quote any value, which is what `SafeErrorText` is for.

## Alternatives

- **Set `ConcurrencyError.Key` to nil, as `NotFoundError` does.** The caller of `SaveChanges` did not pass the key, so it could not tell which of its rows moved.
