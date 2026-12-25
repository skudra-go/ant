---
id: 296
title: "CI saves only the cache entries a job used"
area: testing
status: active
tags: [CI, GOCACHE, cache, benchmarks, runner noise]
issues: []
related: [191]
changed_by: []
code: [.github/actions/setup-go/action.yml, .github/actions/save-go/action.yml, .github/workflows/pr-ci.yml, .github/scripts/bench_compare.py]
tests: []
---

# 296. CI saves only the cache entries a job used

**In short:** a job on `main` deletes the build cache entries it did not use before it saves the cache, and a benchmark fails a pull request only when it is worse in two measurements in a row.

## Decision

Each job restored the newest cache of its kind, added what it compiled, and saved all of it. Go deletes an entry only when nothing has used it for five days, so with a merge or more a day nothing was ever deleted. Two of the caches had grown to almost 5 GB each, compressed. The PostgreSQL job spent 322 seconds restoring its cache and 253 seconds saving it, with 399 seconds of tests between them. The two also filled the 10 GB that GitHub keeps for a repository, so the caches of the other jobs were evicted and those jobs started cold. A cache with one run's entries is 2.7 GB on disk and about 0.6 GB compressed.

Go dates an entry when it uses it, if the entry's date is more than an hour old. `setup-go` therefore dates everything it restores two days back, and `save-go` deletes what still has that date. The dates cannot be older than five days, since Go would delete the entries itself at its first command.

`go test` runs a part of `go vet` on every package. The `vet` job has already run all of it, so the jobs after it turn that off with `-vet=off`, and leave the debug information out of the test binaries with `-ldflags=-w`. Both together took 12% off building the tests of the other dialects from nothing.

The `benchmarks` job failed a pull request that changed only `antvet`, for a `FakeInsert` 12% slower on that run. A benchmark over its limit is now measured again on its own, and fails only when it is over the limit again.

## Rejected alternatives

- **A cache of the dependencies alone** is small and never grows, but building the tests from it took six to seven minutes on four cores, for each job.
- **A new cache each week** keeps the size down on average. The caches would still reach several gigabytes in a busy week, and the first run of each week would start cold.
- **Tests compiled without inlining** built 2% faster than with the two flags above, and would no longer run the code users run.
- **A higher limit for the benchmarks** would let through a real slowdown as large as the noise.
