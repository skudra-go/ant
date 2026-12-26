---
id: 75
title: "Generated values without RETURNING"
area: writes
status: active
tags: [LastInsertId, mysql, mariadb, Upsert, on-duplicate-key, generated-keys]
issues: []
related: [63, 74]
changed_by: [306]
code: [write_upsert.go, track_unit.go, dialect/mysql/mysql.go]
tests: [tests/features/writing/upsert_test.go, tests/matrix/matrix_test.go]
---

# 75. Generated values without RETURNING

**In short:** MySQL reads keys from LastInsertId, and Upsert on MySQL/MariaDB decides from the row count and reads the row back by conflict columns.

> **Amended.** Decision 306 writes rows with generated keys in batches on MySQL too, and works out the keys from the first one.

## Decision

MySQL gets keys from `LastInsertId`, which reports one key per statement, so rows with generated keys are written singly there. `ON DUPLICATE KEY` returns the old row even when it changed nothing, so on MySQL and MariaDB, `Upsert` decides from the row count, and reads the row back by the conflict's columns.
