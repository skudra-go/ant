---
id: 357
title: "A NULL managed timestamp needs a backfill"
area: errors
status: active
tags: [NULL, timestamps, CreatedAt, UpdatedAt, NoTimestamps, scan]
issues: [863]
related: [25, 41, 147, 216]
changed_by: []
code: [ant.go, model_schema.go, exec.go, query.go, query_raw.go, query_aggregate.go, table.go, write_upsert.go, internal/scan/scan.go, internal/exec/rows.go]
tests: [tests/conformance/developer_tooling/null_field_test.go]
---

# 357. A NULL managed timestamp needs a backfill

**In short:** When a scan fails on a managed timestamp, the error tells the caller to backfill stored NULLs and make the column `NOT NULL`.

## Decision

Changing a managed `time.Time` to `*time.Time` can read old NULLs, but it also stops ant from filling timestamps on new writes. The error checks the timestamp role on models registered in the current context, so it follows embedded fields and SQL column names and respects `NoTimestamps`. A raw result struct can use the same field names without mapping to a stored table. For that struct the error gives the ordinary nullable-field advice. If the query itself produced the NULL for a registered model, the error gives a query-side fix. It keeps the original scan error and checks its column before diagnosing NULL, so an unrelated conversion failure stays a conversion failure.

Ant does not stamp nullable timestamps. Set them in the application, or declare a database default on the model (for example, `ant:"default=CURRENT_TIMESTAMP"`) to use it on insert. A database default alone cannot replace an explicit NULL. Stamping these fields by name would overwrite intentional NULLs; refusing them at `Open` would break valid legacy mappings.
