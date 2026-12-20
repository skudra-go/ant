---
id: 178
title: "A zero key names a generator of its own type"
area: models
status: active
tags: [ErrZeroKey, GenerateKey, ids.UUIDv7, ids.UUID, zero-value]
issues: [354]
related: [150, 168]
changed_by: []
code: [track_unit.go]
tests: [tests/conformance/keys_and_identity/zero_key_test.go]
---

# 178. A zero key names a generator of its own type

**In short:** `ErrZeroKey` says that nothing generates the key once, and its `GenerateKey` example returns the key's type: `ids.UUIDv7[T]` for a 16-byte type, `ids.UUID` for a `string`, and a general hint for anything else.

## Decision

Decision 150 refused a zero key that nothing fills, but its wrapper repeated "nothing generates it" after `ErrZeroKey` had already said it. The example used `uuid.New` for every key type: it recommends a random version 4 UUID where decision 168 recommends a time-ordered one, and it does not return a `string` or another key type (#354).

The message now names the field and its type once. A key whose type satisfies `~[16]byte` gets `ant.GenerateKey(b, &<probe>.ID, ids.UUIDv7[T])`, with its actual type as `T`. A built-in `string` key gets `ids.UUID`. Any other type gets the general `ant.GenerateKey in Configure` hint, without an example that would not compile. In particular, a named string type gets the general hint because `ids.UUID` returns `string`, not that named type.

The refusal, `ErrZeroKey` wrapping, and database-default alternative stay as decision 150 states them.

Rejected: recommending `uuid.New` only for `uuid.UUID` fields. That would still recommend a random UUID for the 16-byte types `ids.UUIDv7` supports, and would leave the named string type with an example of the wrong type.
