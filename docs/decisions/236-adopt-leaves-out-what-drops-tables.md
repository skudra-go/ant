---
id: 236
title: "adopt leaves out what drops tables, views and databases"
area: migrations
status: active
tags: [adopt, mysqldump, mariadb-dump, DROP, baseline, Split, version-comment]
issues: [469]
related: [59, 128]
changed_by: []
code: [migrate/generate.go, dialect/mysql/split.go]
tests: [migrate/internal_test.go, dialect/mysql/migrations_test.go, tests/features/migrations/adopt_test.go]
---

# 236. adopt leaves out what drops tables, views and databases

**In short:** `migrate adopt` removes `DROP TABLE`, `DROP VIEW` and `DROP DATABASE` statements from the dump, and says how many, so running the baseline by mistake on a database that has the schema fails instead of emptying it.

## Decision

mysqldump and mariadb-dump write `DROP TABLE IF EXISTS` before each table by default. The baseline is pending on a database that already has the schema until `baseline` records it, so `up` there dropped every table and made it again, empty (#469). Without the drops, `up` fails on the first `CREATE` and the rows stay.

A statement is judged by its first words, past the comments before it and out of MySQL's `/*!50001 ... */`. A `DROP` the script says twice stays the second time: these dumps make a placeholder for each view, then drop it to make the view, and without that the baseline fails on a new database.

MySQL's `Split` gives back a version comment as a statement where the server runs it, by the number in it. It used to skip them all as comments, so a dump's views were never made, with no error, and its `FOREIGN_KEY_CHECKS=0` never ran. One the server skips is still left out: alone, it is an empty query, which is error 1065.

## Consequences

- Kept on purpose: a drop inside a routine's body, `DROP FUNCTION` and the like, which hold no rows, `DROP SCHEMA`, and SQL Server's `IF OBJECT_ID(...) IS NOT NULL DROP TABLE`. Nothing looks further into a statement than its first words.
- On SQL Server a `DROP TABLE` with neither `;` nor `GO` after it is one statement with what follows, and goes with it. SSMS writes `GO`.
