---
id: 186
title: "InsertMany reads back what the database fills"
area: writes
status: active
tags: [InsertMany, RETURNING, default, readonly, generated, read-back, MySQL]
issues: [371]
related: [38, 63, 75, 122]
changed_by: []
code: [upsert.go]
tests: [tests/insertmany_readback_test.go]
---

# 186. InsertMany reads back what the database fills

**In short:** `InsertMany` reads back into the structs what the database filled, as `Insert` does since decision 122: generated keys, columns with a default a row leaves zero, and read-only columns. Rows go in batches whenever a stored row can be matched to its struct, and one at a time where nothing ties them together.

## Decision

`InsertMany` copied back only an integer key the database generated. A key filled by a default, such as `gen_random_uuid()`, stayed zero, so the struct named no row and a following `UpdateMany` changed nothing; a `default=` column stayed at its Go zero while the table held the default (#371). `Insert` had read these back since decision 122, and `SaveChanges` sidesteps the question by writing such models row by row (decision 63).

The rows of a batch are grouped by which default columns they leave zero, as a conflict's update already grouped them, so one statement reads back the same columns for all its rows. A returned row is then matched to its struct:

- by a key the application gave, through `RETURNING`, or on a database without it (MySQL) by one `SELECT` of the batch's keys in the same transaction. This needs a key the database gives back exactly as it was given, and that Go can look up: integers, strings, and byte arrays such as UUIDs;
- by a generated integer key through `RETURNING`, sorted ascending, which is the order one statement draws them in, as the key-only path already assumed.

Where neither holds, the rows go in one at a time through the path `Insert` uses: a key the database fills from a default (nothing else identifies the row), a key of any other kind given by the application, a model with no key, and a generated key with defaults on MySQL, where `LastInsertId` reports one key a statement anyway. So MySQL refuses a key filled by a default with `ErrUnsupported` before writing anything, as `Insert` does, and a model with no key there keeps the values it was given, as decision 122 chose. A time comes back at the column's precision, which may drop the struct's nanoseconds, so a time key no longer matches its struct. A float may round, and a `[]byte` can't key a map. These go row by row, which is correct whatever the database stores. Comparing by guessing each column's precision was rejected. A string key declared fixed-width (`Fixed(n)`, a `char(n)` column) comes back padded on PostgreSQL and SQL Server, so it goes row by row too. A hand-written `CHAR` column that the model doesn't declare fixed makes `InsertMany` fail after writing, and the transaction rolls back. That's a loud failure, not a wrong row.

A failed call sets what it read back to zero again, as it did for generated keys, since every such field was zero before. With `WithConflict` rows may be skipped or meet a stored row, so only generated keys are read back there, as before; reading the stored row back for each would be a different feature.

Rejected: always writing row by row when the model has a default, as `SaveChanges` does. `InsertMany` exists to be fast, and most models it serves give their own keys or have integer ones, which match without cost.
