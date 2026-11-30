---
id: 178
title: "ids keys increase within a millisecond"
area: models
status: active
tags: [ids.UUIDv7, ids.UUID, ids.ULID, GenerateKey, uuid, keys, index]
issues: [353]
related: [168]
changed_by: []
code: [ids/ids.go]
tests: [ids/ids_test.go]
---

# 178. ids keys increase within a millisecond

**In short:** `ids.UUIDv7`, `ids.UUID` and `ids.ULID` put the fraction of the millisecond in the 12 bits after the timestamp, and each key a process makes sorts after the one before it, so a burst of keys fills an index in order.

## Decision

The keys held a millisecond timestamp and random bits after it. Keys made in one millisecond came out in random order, and a loop that makes thousands a millisecond, as an `InsertMany` or an import does, filled the primary key index the way random v4 UUIDs do. On PostgreSQL 17, a million such keys loaded with `COPY` made a 39 MB index at 69% leaf density, against 38 MB and 72% for v4, and 30 MB and 90% for `github.com/google/uuid`'s `NewV7` (#353).

Now the 12 bits after the timestamp hold the fraction of the millisecond, in 4096ths, as `github.com/google/uuid`'s `NewV7` does and RFC 9562 section 6.2 describes as method 3. A mutex keeps the last value, and a key made in the same 4096th as the one before, or after the clock stepped back, takes the next value. `ULID` puts the same 12 bits at the start of its 80, so one clock serves both. The keys stay valid version 7 UUIDs and valid ULIDs, and one made earlier still sorts before one made now.

The same measurement with the new keys gives 30 MB at 90%, and ULIDs in a `text` key also fill their index to 90%.

The fraction takes 12 of the random bits: a version 7 UUID keeps 62 and a ULID 68. Within a process no two keys share a time, so the random bits only have to tell apart keys that different processes made in the same 4096th of a millisecond.

More than 4096 keys a millisecond push the timestamp ahead of the clock until it catches up: eight goroutines that did nothing but make keys ran 39 ms ahead after 800,000. An application that writes each key to a database makes them far slower.

Rejected:

- A counter in those 12 bits that starts each millisecond at a random value (method 1): it orders keys the same way, but needs a rule for when the counter runs out, and the bits no longer say when in the millisecond a key was made.
- Adding a random step to the last key within a millisecond (method 2): the random bits are split by the variant, so the addition needs carrying across them, and it gives the same order with more code.
- Waiting for the next millisecond once 4096 keys are spent, as `Snowflake` does: every goroutine making keys would stall on the mutex, where running a few milliseconds ahead costs nothing.
