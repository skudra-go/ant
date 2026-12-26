---
id: 186
title: "InsertMany reads back what the database fills"
area: writes
status: active
tags: [InsertMany, RETURNING, default, readonly, generated, read-back, MySQL]
issues: [371]
related: [38, 63, 75, 122]
changed_by: [306]
code: [write_upsert.go]
tests: [tests/conformance/writing/insert_many_readback_test.go]
---

# 186. InsertMany reads back what the database fills

**In short:** `InsertMany` reads back into the structs what the database filled, as `Insert` does since decision 122: generated keys, columns with a default a row leaves zero, and read-only columns. Rows go in batches whenever a stored row can be matched to its struct, and one at a time where nothing ties them together.

> **Amended.** On MySQL, rows with a generated key and defaults go in batches too since decision 306, and are read back by the keys it works out.

## Decision

`InsertMany` copied back only an integer key the database generated. A key filled by a default, such as `gen_random_uuid()`, stayed zero, so the struct named no row and a following `UpdateMany` changed nothing; a `default=` column stayed at its Go zero while the table held the default (#371). `Insert` had read these back since decision 122, and `SaveChanges` sidesteps the question by writing such models row by row (decision 63).

The rows of a batch are grouped by which default columns they leave zero, as a conflict's update already grouped them, so one statement reads back the same columns for all its rows. A returned row is then matched to its struct:

- by a key the application gave: after the batch's `INSERT`, one `SELECT` finds its rows by their keys and names each by its place in the batch, with `CASE WHEN <keys of row i> THEN i END`. The database compares the keys its own way, against what it stored. That covers a time at the column's precision, a `CHAR` padded, a value a `driver.Valuer` rewrote, and a uuid in PostgreSQL's form. Nothing is compared in Go;
- by a generated integer key through `RETURNING`, sorted ascending, which is the order one statement draws them in, as the key-only path already assumed.

Where neither holds, the rows go in one at a time through the path `Insert` uses: a key the database fills from a default (nothing else identifies the row), a model with no key, and a generated key with defaults on MySQL, where `LastInsertId` reports one key a statement anyway. So MySQL refuses a key filled by a default with `ErrUnsupported` before writing anything, as `Insert` does, and a model with no key there keeps the values it was given, as decision 122 chose. Comparing keys in Go was tried first and rejected. A key comes back in the form the database stored, which can differ from the struct (precision, padding, a `Valuer`, uuid case), and a `[]byte` can't key a map. The `SELECT` costs one more statement per batch on databases with `RETURNING`, which is far cheaper than going row by row.

A failed call sets what it read back to zero again, as it did for generated keys, since every such field was zero before. With `WithConflict` rows may be skipped or meet a stored row, so only generated keys are read back there, as before; reading the stored row back for each would be a different feature.

Rejected: always writing row by row when the model has a default, as `SaveChanges` does. `InsertMany` exists to be fast, and most models it serves give their own keys or have integer ones, which a batch reads back with one more statement at most.
