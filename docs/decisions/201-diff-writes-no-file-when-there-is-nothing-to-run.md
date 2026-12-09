---
id: 201
title: "diff writes no file when the database has nothing to run"
area: migrations
status: active
tags: [diff, snapshot, comments, sqlite, generate]
issues: [305]
related: [195, 197]
changed_by: []
code: [migrate/generate.go]
tests: [tests/features/migrations/sqlite_test.go]
---

# 201. diff writes no file when the database has nothing to run

**In short:** when every change of a diff writes no SQL on this database, as a comment on SQLite, diff records the models in the snapshot and writes no migration file, and says so.

## Decision

A change can be real in the models and empty in the database: SQLite keeps no comments, and a reordered enum value is only a warning. A file with no statements would be refused by up, which refuses an empty file as a mistake, and would leave a version in the history that did nothing.

So diff writes the snapshot, which keeps the models it compared, and no file, and prints `No migration: <dialect> has nothing to run for these changes, so only the snapshot records them`, with the changes listed. The next diff starts from that snapshot, so the change is not reported again.
