---
id: 234
title: "antvet does not read raw SQL"
area: tooling
status: active
tags: [antvet, analyzer, Raw, FromRaw, RawFile, raw-sql]
issues: [522]
related: [83, 221]
changed_by: []
code: [tools/antvet/analyzer/analyzer.go]
tests: []
---

# 234. antvet does not read raw SQL

**In short:** antvet checks what is written with ant's own API and leaves the SQL given to `ant.Raw`, `ant.FromRaw` and `ant.RawFile` to the database, which is the only judge of it.

## Decision

Decision 221 had antvet parse a constant PostgreSQL `SELECT` and report a column that no model mapped to its table has (#522). It is removed, before any release had it.

Raw SQL is there for what ant does not do, and that includes tables, columns, views and functions ant was never told about. The models say what ant maps, not what the database holds, so they cannot show that raw SQL is wrong. The check was careful, and silent on tables it did not know, but it still took a model for the whole of its table. A project that maps only some of a table's columns, and reads another one through `ant.Raw`, was using raw SQL for exactly what it is for, and got a report.

What it caught in return was narrow: a misspelled or renamed column in a PostgreSQL `SELECT` written as a constant, in a module that does not change naming. One test that runs the query against a database catches that, and every other mistake in the SQL too, on every dialect. The cost was a PostgreSQL reader of about two thousand lines to keep in step with the grammar.

Rejected:

- **Keeping it behind a flag that is off by default.** The reader would still have to be maintained, for a check few would find, and the models would still be the wrong thing to check against.
- **Checking that the selected columns fill `T`**, the other half of #522. A raw statement can call a procedure or a function, or select `*`, whose columns are not in its text, and ant leaves a column with no field out on purpose.
