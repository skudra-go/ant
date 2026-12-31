---
id: 286
title: "The N+1 warning leaves out ant's own reads"
area: tooling
status: active
tags: [Diagnostics, RepeatLimit, N+1, Chunk, ChunkByKey, Include, read-back]
issues: [639, 857]
related: [212, 213]
changed_by: []
code: [internal/exec/observe.go, anttest/anttest.go, tooling_diagnostics.go, exec.go, query.go, query_paging.go, relation_include.go, track_unit.go]
tests: [tests/features/developer_tooling/diagnostics_test.go, tests/conformance/developer_tooling/own_reads_test.go, tests/conformance/testing/anttest_test.go]
---

# 286. The N+1 warning leaves out ant's own reads

**In short:** A read that ant repeats for one call, or that is part of a write, does not count toward `RepeatLimit`.

## Decision

The warning counts reads with the same text. `ChunkByKey` over eleven groups, an `Include` split to fit SQL Server's parameters, and the `SELECT` that follows an insert on MySQL are each such reads, and `anttest` failed correct tests with advice to use `Include` (#639).

ant now marks the context of those statements. The first group of a walk and the first part of an include count, as the one read the caller wrote, so a walk in a loop is still reported. The later ones do not, with what they include. Every read a write runs on its own executor is part of that write, and none counts. The statements still count toward `Budget`, since their time is real.

`anttest.Load` looks up the columns and sequences of a table for each file. Those reads are ant's own as well, and are marked the same way (#857).

A hook gets the context without the mark: a read it runs for each row is the application's N+1, in a walk as anywhere. So does the callback of a walk, which uses the application's own context.

A model filter receives the context of the statement it builds. If it queries the database with that context, its reads in later groups of a walk also escape the N+1 warning.

## Alternatives

- **Count the calls of the application, not statements.** An interceptor sees statements only, and raw ones have no call to count.
- **Raise the default limit.** Any limit is passed by a table with enough groups.
