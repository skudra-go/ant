---
id: 338
title: "An encrypted column is looked up by equal ciphertext"
area: values
status: active
tags: [secure.Exact, secure.Value, EachKey, encryption, blind-index, Eq, unique, rotation, security]
issues: [528]
related: [95, 105, 327]
changed_by: []
code: [secure/exact.go, secure/secure.go]
tests: [secure/exact_test.go, tests/features/value_handling/encrypted_lookup_test.go]
---

# 338. An encrypted column is looked up by equal ciphertext

**In short:** `secure.Exact[V]` encrypts equal values the same, so `Eq`, `In`, joins and unique indexes work on the column itself, with no second column that holds a hash.

## Decision

A `secure.Value` has a random nonce, so no condition finds it. #528 asked for a blind index: a second column with a keyed hash, which each write fills and `Eq` compares.

`Exact` puts the same thing into the one column. Its nonce is an HMAC of the value, as Rails does for `deterministic: true`. So every write path, `Eq`, `In`, a join, an upsert's conflict and a unique index work on all five databases with no change to them.

- **It reveals what a full blind index does:** which rows hold the same value. The type's comment says when not to use it.
- **It has keys of its own,** derived with HKDF from each key of `SetKeys`: one encrypts, one makes nonces. A `Value` picks random nonces under the key itself, and the two must not share one.
- **The nonce is 96 bits of the HMAC.** Two values share one by chance about once in 2^48 values.
- **Rotation:** `EachKey(v)` gives the value under each key, for `In`. A unique index doesn't compare values under two keys, so rows are to be rewritten soon after a rotation. A blind index has the same gap.
- **An `Exact` reads what a `Value` stored and the other way around,** as `=` marks one. A column can change type, and its rows be rewritten later.
- **The column has 512 characters on MySQL, MariaDB and SQL Server,** which have no index on a text type without a length.
- **The application normalizes text,** such as an email's case, before it stores it and looks it up. A tag for it would hide that the stored value is no longer the one given.

The bytes are pinned by a test, since a row is found only if they never change.

## Rejected alternatives

- **A `blind_index` tag with a second column.** `Insert`, `InsertMany`, `Upsert`, `UpdateMany`, bulk updates, `InsertFrom`, `Merge` and `SaveChanges` would each have to fill it, and any that doesn't leaves rows that can't be found. It does allow a truncated hash, which reveals less. An application that needs one can keep it in a column of its own.
- **AES-SIV.** It is made for this, but isn't in the standard library.
