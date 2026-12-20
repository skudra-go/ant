---
id: 251
title: "A migration file always runs one statement at a time"
area: migrations
status: active
tags: [GO, batch, sqlserver, Split, transaction, DELIMITER]
issues: [565]
related: [162]
changed_by: []
code: [migrate/engine.go]
tests: [tests/features/migrations/sqlserver_test.go]
---

# 251. A migration file always runs one statement at a time

**In short:** A file runs as the statements `Split` finds, in a transaction or not, even when their lines in the file can't be told.

## Decision

`up` ran a file in a transaction as one string when it could not find a statement's line, and it looked for statements only after a `;`. On SQL Server a statement also starts after a `GO` line, which is no SQL, so such a file was sent whole and failed at `GO` (#565). A `GO` or `DELIMITER` line now ends a statement there too, so errors name the line. A statement whose line still can't be found, as one that `Split` wrote another way, runs on its own, and its error quotes it.
