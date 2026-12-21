---
id: 237
title: "GO lines run as SQL Server's tools run them"
area: migrations
status: active
tags: [GO, Split, sqlserver, batch, statementError]
issues: [477]
related: [162, 199, 251]
changed_by: []
code: [dialect/sqlserver/split.go]
tests: [dialect/sqlserver/migrations_test.go, tests/features/migrations/sqlserver_test.go]
---

# 237. GO lines run as SQL Server's tools run them

**In short:** in a SQL Server migration a `GO` line ends the batch, may carry a `--` comment, and `GO 3` runs the whole batch three times. The server never sees it.

## Decision

`GO` is sqlcmd's and SSMS's, not T-SQL, and their scripts have it. `Split` cuts there. A count from 0 to 65535 repeats every statement since the last `GO`, not only the last one, and 0 drops them. Anything else after `GO` is no separator and stays in the batch, where the server refuses it.

A file's statements always run one by one. A failed one is named by its line, or by its text when the line is not certain, as after a `GO`. The file used to go to the server whole then, `GO` and all, and failed there with error 102.

## Consequences

- A count over 65535 is taken for a typing error: repeated in memory, it would fill it.
