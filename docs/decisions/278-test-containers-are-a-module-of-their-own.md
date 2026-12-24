---
id: 278
title: "Test containers are a module of their own"
area: testing
status: active
tags: [anttest, containers, testcontainers, Docker, TestMain, Migrate, Isolate, short, dependencies]
issues: [525]
related: [71, 213]
changed_by: []
code: [anttest/containers/containers.go, anttest/containers/databases.go]
tests: [anttest/containers/containers_test.go, anttest/containers/containers_internal_test.go]
---

# 278. Test containers are a module of their own

**In short:** `github.com/skudra-go/ant/anttest/containers` starts one database in Docker for a package's tests from `TestMain`, applies the migrations, and removes it on every path. It is a nested module on testcontainers-go. Without Docker the run fails, and `-short` skips the tests that need the database.

## Decision

Running a package's tests against a real database meant `docker compose up`, the right port and a DSN before the first test (#525). Now the test binary does that, and Docker is all there is to set up.

**A nested module.** testcontainers-go brings the Docker client, OpenTelemetry and some fifty other modules. In the root module every user of ant would have them in `go.sum` (decision 71). Only a project that imports the package pays for them now. Starting containers through the `docker` command, with no dependency, was rejected: each image's readiness signal and the cleanup after a crash would be ours to get right, and testcontainers' modules and its reaper already do that.

**The API.** `Run` takes the database and the options and returns the code for `os.Exit`. `Migrate` has the context's type as a parameter, because Go migrations are registered per type (`migrate.Register[DB]`), and a type of the module's own would skip them without a word. `Open` connects a test, so `ant.Open`'s options stay the test's business, and `anttest.Isolate` gives it a transaction as before. A database is an image tag (`Postgres("17")`), or a whole image name for PostGIS, pgvector or a mirror. SQLite is left out: it needs no container, and its driver would be registered twice in a project that uses another one.

**One container per package.** `Isolate` keeps tests apart, so one per test would only cost seconds each. Packages run as processes of their own, and sharing one between them would need a fixed name, which two checkouts would fight over. Reuse between runs was rejected too: rows and the migration history would stay, so a migration edited since then would fail its checksum.

**Removed on every path.** `Run` removes the container when it returns, after failing tests, a failed migration, or a panic in `TestMain`. If removing it fails, a run that passed ends with 1. A test that panics, a `-timeout` and an interrupt end the process first, and then testcontainers' reaper removes the container.

**Without Docker, `Run` fails before any test**, with the cause and what to do. Skipping by itself would turn a CI job whose Docker broke into a green run that tested nothing. Skipping is a choice, and Go has a flag for it: under `-short` nothing starts, tests that need no database run, and those that call `Open`, `DSN` or `Dialect` skip.

The module's own tests follow the rule of ant's database tests and skip unless `ANT_TEST_DATABASES` names the database.
