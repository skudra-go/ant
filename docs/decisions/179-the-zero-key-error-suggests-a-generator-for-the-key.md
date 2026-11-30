---
id: 179
title: "The zero-key error suggests a generator for the key's type"
area: errors
status: active
tags: [ErrZeroKey, GenerateKey, ids.UUIDv7, ids.UUID, uuid, primary-key]
issues: [354]
related: [150, 178]
changed_by: []
code: [unit.go]
tests: [zero_key_internal_test.go, tests/zero_key_test.go]
---

# 179. The zero-key error suggests a generator for the key's type

**In short:** `ErrZeroKey`'s message names the field and its type once, and suggests `ids.UUIDv7[T]` for a 16-byte key, `ids.UUID` for a `string` key, and a function that returns the key's type for anything else.

## Decision

The message said "nothing generates it" twice, once from `ErrZeroKey` and once from the text after it, and suggested `ant.GenerateKey(b, &<probe>.ID, uuid.New)` whatever the key's type was. `uuid.New` makes a random version 4 UUID, which scatters new rows across the key's index, while the docs recommend `ids.UUIDv7[uuid.UUID]`, which sorts by time. A `string` key was pointed at `uuid.New` too, which does not return a string (#354).

Now the text after `ErrZeroKey` is `Doc.ID is the zero uuid.UUID; set it before the insert, generate it in Configure with ant.GenerateKey(b, &<probe>.ID, ids.UUIDv7[uuid.UUID]) (package github.com/skudra-go/ant/ids), or give the column a default, ...`. The generator follows the key's type:

- a type whose underlying type is `[16]byte`, such as `uuid.UUID`: `ids.UUIDv7[T]`, with `T` the key's type;
- `string`: `ids.UUID`;
- anything else, including a named string type, which `ids.UUID` does not return: `fn`, "where fn returns a new T".

The message still says `<probe>`. The probe's name is the application's, and guessing it from the model's name would be wrong for every program that names it otherwise.

Rejected: generating the key when nothing does, for the reasons decision 150 gives. The choice of generator stays the application's, and the message only suggests one.
