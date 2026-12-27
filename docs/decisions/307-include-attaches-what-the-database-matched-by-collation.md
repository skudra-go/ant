---
id: 307
title: "Include attaches what the database matched by collation"
area: relations
status: active
tags: [Include, IncludeOne, Load, LoadOne, collation, parentKeys, case]
issues: [733]
related: [263]
changed_by: []
code: [relation_include.go]
tests: [tests/conformance/loading/include_test.go]
---

# 307. Include attaches what the database matched by collation

**In short:** a related row whose text key differs from its parent's only in case, or in trailing spaces, is attached to that parent when the database matched the two; under a collation that compares bytes, such keys stay apart.

## Decision

An include reads the related rows with `key IN (...)`, which the database compares by the column's collation, and then gives each row to its parents by comparing the keys in Go, byte for byte. MySQL, MariaDB and SQL Server ignore case by default, and MariaDB and SQL Server trailing spaces too, as does a PostgreSQL column of `citext` or of a nondeterministic collation. So a city with `country_code` `lv`, which the foreign key to country `LV` accepts and `Has` counts, was read and then dropped: `Include` gave the country no cities (#733).

The database said which rows match some key, and a row is now given to the parents it matched:

- **A row whose key is no parent's exactly** was read for one of them, so it belongs to those whose key it equals once case is folded, or failing that, once trailing spaces are dropped as well. This needs no more statements, and is all `Include` and `Load` need when the parents' key is their own key or another unique one: two parents' keys can differ only in case where the collation tells them apart.
- **A key that no row matched**, when a row's key equals it once case and trailing spaces are ignored, may or may not have matched that row: it depends on the collation, which ant does not know. This happens where many parents refer to one row, as `IncludeOne` from the side that holds the foreign key does, and a join table does: towns with `LV` and `lv` both refer to `LV`, which matched `LV` exactly. Then ant asks the database, with one more statement that reads only the key column of the related rows for just those keys. That statement builds no entity, so `AfterLoad` does not run on a row that holds only its key, and it leaves out the include's order, distinct, limit and offset. An ordered include that reads past one batch assigns parents by the same exact key, so that path asks the same question and attaches the parents the exact key missed. A database that compares bytes returns none, so `LV` and `lv` stay apart; one that ignores case returns `LV`, which goes to the towns with `lv` too.

Keys that differ in other ways a collation may ignore, as accents under MySQL's and MariaDB's defaults (`José` and `jose`), are still compared exactly, so such a row is left out as before.

Rejected:

- **Documenting that text keys must match exactly.** The databases accept such keys, `Has` and joins find them, and the bug left no error: an include just showed fewer rows.
- **Comparing every text key without regard to case.** Under a collation that compares bytes, as PostgreSQL's and SQLite's defaults do, `LV` and `lv` are two rows, and each would get the other's children.
- **Reading each column's collation.** It can come from the column, the table, the database or the server, and ant would have to read the live schema before an include.
- **Having the database say which parent key each row matched**, as a join to a list of the keys would. Each database writes such a list in its own way, and every include would pay for it, to serve keys that differ in case, which few applications have.
