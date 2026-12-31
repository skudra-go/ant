---
id: 357
title: "A NULL managed timestamp needs a backfill"
area: errors
status: active
tags: [NULL, timestamps, CreatedAt, UpdatedAt, NoTimestamps, scan]
issues: [863]
related: [25, 41, 147, 216]
changed_by: []
code: [internal/scan/scan.go, internal/exec/rows.go]
tests: [tests/conformance/developer_tooling/null_field_test.go]
---

# 357. A NULL managed timestamp needs a backfill

**In short:** When a scan fails on a managed timestamp, the error tells the caller to backfill stored NULLs and make the column `NOT NULL`.

## Decision

Changing a managed `time.Time` to `*time.Time` can read old NULLs, but it also stops ant from filling timestamps on new writes. The error now checks the timestamp role from the configured model, so it follows embedded fields and SQL column names and respects `NoTimestamps`. If the query itself produced the NULL, the error gives a query-side fix. It keeps the original scan error and checks its column before diagnosing NULL, so an unrelated conversion failure stays a conversion failure.

Nullable timestamps still keep NULLs. The application or database can fill them when it has a value. Stamping these fields by name would overwrite intentional NULLs; refusing them at `Open` would break valid legacy mappings.
