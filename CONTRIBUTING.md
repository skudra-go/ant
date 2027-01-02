# Contributing

Thanks for helping with ant. Bug reports, fixes and docs are all welcome. For a new feature, open an issue first so we can agree on the shape before you write it.

## Branches

ant uses GitHub Flow. `main` is always releasable, and every change reaches it through a pull request.

1. Branch off the latest `main`:

   ```sh
   git switch main
   git pull origin main
   git switch -c feat/short-name   # or fix/short-name
   ```

2. Push the branch and open a pull request into `main`.
3. CI must pass (`lint` and `test`), and one maintainer must approve.
4. A maintainer adds it to the merge queue. The queue tests it on top of the current `main` and squash-merges it, so its title and description become the commit on `main`.

## Linear history

`main` only accepts a linear history. The merge queue brings a branch up to date with `main` by itself, so rebase only to resolve a conflict, and never merge:

```sh
git pull --rebase origin main
# fix any conflicts, then git add <files> and git rebase --continue
git push --force-with-lease
```

Don't merge `main` into your branch. Rebasing keeps the branch linear, so each commit can be reviewed on its own.

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org/). The pull request title matters most, because it becomes the squashed commit:

```
feat: add ChunkByKey for composite keys
fix(mysql): quote reserved column names in upserts
docs: explain Include ordering
```

Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `ci`, `chore`. Add `!` after the type for a breaking change, as in `feat!: rename Session options`.

## Running it locally

You need Go 1.27 or later, Docker, `make` and [staticcheck](https://staticcheck.dev/). CI runs the same `make` targets. It runs `make vet` first, and the other linters and the database tests only once vet passes, so run `make vet` before you push.

```sh
make build                     # build every module
make fmt                       # lay out the code; lint fails on anything this would change
make lint                      # go vet, antvet, staticcheck and golangci-lint
make vet                       # just the quick part of lint: go vet, antvet, antfmt -l -d (make layout alone prints what make fmt would change)
make test                      # unit tests of every module; database tests skip
make test-modules              # just the nested modules (tools/*, contrib/otel, anttest/containers, tests/drivers)
make tidy                      # go mod tidy in every module
make deps                      # govulncheck, and a list of outdated dependencies

make db-up DATABASES=postgres  # start PostgreSQL in Docker
make test-pg                   # API tests and feature examples on PostgreSQL
make cover                     # PostgreSQL and SQLite runs with coverage: coverage.txt and a per-package table (COVER_DATABASES adds more)
make cover-modules             # coverage of the nested modules, each in its own coverage.txt
make db-down                   # stop the databases and discard their data
```

`make test` skips every database test unless `ANT_TEST_DATABASES` is set, so a green run without a database proves little. For anything that reaches SQL, run `make test-pg`. If you touch another dialect, also run `test-mysql`, `test-mariadb`, `test-sqlite` or `test-mssql` (start them with `make db-up`, or leave `DATABASES` out to start all five). CI also runs the tests against PostgreSQL under the race detector, which needs cgo, except the value probes under `tests/features/value_handling/probes`, which start no goroutines and run on a runner of their own. The tests import `pgxext`, so their queries run on pgx itself; `ANT_TEST_DATABASE_SQL=1 make test-pg` runs them on `database/sql`, as for a program that does not import it, and CI does both.

Database tests run in parallel, eight at a time per package (`PARALLEL=8`). Each test gets a database of its own: a temporary file on SQLite, a schema on PostgreSQL, and a database on MySQL, MariaDB and SQL Server, so their users need the right to create databases (the defaults connect as `root` and `sa`). A test that changes something the whole process shares, such as an environment variable, `slog`'s default logger, `secure.SetKeys`, `WithNaming` or `WithConvention`, calls `testdb.Serial(t)` (`fixture.Serial(t)` in `tests/features`) before it reaches the database. Go runs those first, one at a time, then the parallel ones.

`tests/property` takes random steps with the change tracker and with migrations, and compares the database with a plain Go model after each. A failure prints the fewest steps that still fail, as a Go test: add it to `regressions_test.go` with the fix. Each pull request runs a few seeds, and the nightly workflow many, from a new first seed each night, along with the fuzz tests. To run more yourself, or a seed the nightly run reported:

```sh
ANT_TEST_DATABASES=sqlite ANT_PROPERTY_RUNS=2000 ANT_PROPERTY_SEED=5000 go test ./tests/property -count=1
go test ./dialect -run '^$' -fuzz '^FuzzBind$' -fuzztime 2m
```

### Speed

`make budgets` counts the allocations of the hot paths on a driver that answers from memory, so the counts are the same on every machine, and fails when one goes over its budget in `tests/benchmarks`. A required job runs it. If a feature is worth more allocations, raise the budget in the same pull request and say why. If a change takes some away, lower it.

`make bench-compare` runs the benchmarks on your tree and on `origin/main` (`BASE=` picks another commit) in turn, and prints benchstat's table. It fails when a benchmark takes 10% more time, 5% more memory or 1% more allocations than before and benchstat calls the difference significant, in two measurements in a row. The `benchmarks` job does the same on a pull request, with the table in its summary. It is not required, since a runner's speed moves: if it fails, run it on your own machine, with nothing else running, to see whether it is real. [`tools/compare`](tools/compare/README.md) compares ant with other libraries on PostgreSQL.

`make bench-build` measures what ant adds to the build of an application. It writes small applications that differ from a base one in a single thing, such as the number of models or of queries, edits a model as a developer does, and builds them again, next to the same application with Bun and with no ORM. All factors take about 25 minutes, and `ARGS="models query"` runs only those. `ARGS="--ant old=../ant-old query"` builds the same applications with another checkout of ant, to compare before and after. The functions compiled are the same on every machine, and `tests/benchmarks` holds ant to a number of them.

## What a change needs

- A test that fails without it, in the place [AGENTS.md](AGENTS.md#tests) names: an example under [`tests/features/`](tests/features/) for each new feature, and edge cases and what differs between databases under [`tests/conformance/`](tests/conformance/), in the folder of the same section.
- If the exported API changes on purpose, rewrite the record with `go test ./tests/api -update` and say so in the pull request.
- To rename an exported name, keep the old one with a `// Deprecated: use X.` line and let a tool rewrite its uses. Mark an alias, a constant or a function without type parameters `//go:fix inline`. For anything generic, add a line to `tools/antvet/analyzer/renames.go`. `tests/api` fails on a deprecated name with neither.
- Design decisions go in [`docs/decisions/`](docs/decisions/README.md), a file each, and `go test ./tests/docs -update` rewrites their index.
- A change to SQL, scanning, types, quoting, paging or transactions has to hold on all five databases. [`docs/databases.md`](docs/databases.md) lists what each one supports.
- User docs live in [ant-docs](https://github.com/skudra-go/ant-docs). Update them there when behaviour changes.
- The skill for coding agents, [`skills/ant/SKILL.md`](skills/ant/SKILL.md), states the API's rules in brief. Update it when a change makes it wrong. `tests/api` fails if it names something the API no longer has. To type-check its samples, run ant-docs' doccheck on it, from `ant-docs/tools/doccheck` with a `go.work` that points at your ant checkout: `go run ./cmd/doccheck ../../../ant/skills`.

## Releases

A tag `vX.Y.Z` on `main` releases ant: the release workflow drafts the GitHub release, unless the tag came from publishing one on GitHub, and asks the module proxy for the version. The nested modules are released with tags of their own, `contrib/otel/vX.Y.Z`, `anttest/containers/vX.Y.Z`, `tools/antvet/vX.Y.Z`, `tools/antfmt/vX.Y.Z` and `tools/antnew/vX.Y.Z`. A program that adds `contrib/otel` or `anttest/containers` ignores its `replace` directive, so the ant it requires must be a release:

1. Tag and push ant's `vX.Y.Z`.
2. In a pull request, set the `github.com/skudra-go/ant` require of `contrib/otel/go.mod` and `anttest/containers/go.mod` to `vX.Y.Z` (the `replace` stays, for working in this repository), and run its tests.
3. Once that is merged, tag and push `contrib/otel/vX.Y.Z` and `anttest/containers/vX.Y.Z` on it. The workflow refuses a nested tag whose `go.mod` requires a version that is not a release. `tools/antvet`, `tools/antfmt` and `tools/antnew` do not import ant, so they can be tagged at once. Before a `tools/antnew` tag, run its *antnew* workflow, which builds projects against the ant release that is out. A `tools/antvet/vX.Y.Z` tag is also what users pin antvet's GitHub Action (`skudra-go/ant/tools/antvet@tools/antvet/vX.Y.Z`) and golangci-lint plugin to.
4. In a pull request, run `go run ./tests/upgrade/write vX.Y.Z` and commit `tests/upgrade/testdata`: the migrations the release writes, which `tests/upgrade` checks that later changes leave clean. Never write them again to make that test pass.

## Conduct and security

Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md). Report vulnerabilities privately, as [SECURITY.md](SECURITY.md) describes, not in an issue.
