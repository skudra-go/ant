---
id: 299
title: "Test databases keep their data in memory"
area: testing
status: active
tags: [docker-compose, tmpfs, fsync, CI, test-speed]
issues: []
related: [75, 191, 296]
changed_by: []
code: [docker-compose.yml, .github/workflows/pr-ci.yml, internal/testdb/testdb.go]
tests: []
---

# 299. Test databases keep their data in memory

**In short:** the databases of `docker-compose.yml` and of CI keep their files in a `tmpfs` and do not wait for a disk.

## Decision

Nearly every database test creates a schema or a database of its own, some tables in it, and drops it again. A server that keeps its data safe writes each of these statements to the disk before it answers. On a Windows machine with 32 CPUs, a run of every test on all five databases kept the CPUs at 12%, while MySQL's sessions waited for their commits. Creating and dropping one table took up to 2.5 seconds, and tests that passed alone failed with "context deadline exceeded".

The data folders are now in memory, and PostgreSQL, MySQL and MariaDB are told not to flush: a test database has nothing to keep after a crash. None of these settings change what a statement returns, which locks it takes or how a transaction behaves, so the tests check the same thing.

On that machine, `go test ./...` with all five databases was still running after 20 minutes before, and takes about 8 minutes now. Four conformance packages that took 13 to 15 seconds each on MySQL take 1 to 2.

Faster databases showed the next limit: the tests opened connections faster than Windows frees their ports, which it holds for two minutes, and it has 16,384 of them. So the tests of a package share one pool to create and drop their databases (`internal/testdb`), and the concurrency tests keep the connections they get back. A run now holds about 8,000 ports at most.

`TestProbeBigBatches` writes 2,000 rows on MySQL instead of 140,000. MySQL gets them one statement at a time ([decision 75](075-generated-values-without-returning.md)), so more rows reach no other limit there, and they took almost three minutes.

The four servers together used under 7 GB with the tests running, most of it SQL Server's cache, which it gives back when it has to.

## Rejected alternatives

- **Only turning off the flushes** leaves SQL Server as slow as it was, since it has no such setting.
- **Fewer tests at a time** stops the timeouts and makes the run longer.
- **One database shared by the tests of a package** would be faster still, but a test could then see the rows of another.
