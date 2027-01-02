# AGENTS.md

Guide for coding agents, and for people, working on ant: a Go ORM where columns are field pointers (`&Users.Age`), models are plain structs, there is no code generation, and migrations are plain SQL generated from the structs. Its siblings are `ant-docs` (the site at antorm.dev, which also type-checks every sample) and `ant-examples` (projects that use ant), usually checked out next to this repository.

Most changes to this repository are written and read by coding agents. Two sections below are rules, not advice: [Required checks](#required-checks) and [Layout](#layout-what-goes-where-and-why). A change that breaks either is not finished, however good the code is.

## Before you change anything

1. Find the decisions about the files you will touch: [`docs/decisions/README.md`](docs/decisions/README.md), section *By file*. Read them. A change that contradicts one needs a new decision (see that README), not a quiet edit.
2. Check [`docs/ROADMAP.md`](docs/ROADMAP.md) for the feature: an unchecked item says why it was skipped, and its *Standing goals* are rules the code keeps.
3. Read [`docs/databases.md`](docs/databases.md) if the change reaches SQL: it is the matrix of what each of the five databases supports, and how ant works around each one's differences.
4. Read [Layout](#layout-what-goes-where-and-why) before you create, move or name a file.

## Required checks

Run these, in this order, before every commit you push. They are what CI runs, and CI stops a pull request at the first one that fails, in minutes. Do not push a branch you know fails one, and do not open or mark a pull request ready while one fails.

| Step | Command | CI job | Fails when |
|---|---|---|---|
| 1 | `make fmt` | (none: it rewrites) | never; it lays the code out so step 3 passes |
| 2 | `make vet` | `vet` | a module does not build, `go vet` or `antvet` reports, or a file is not laid out as `make fmt` lays it (`make layout` prints the diff) |
| 3 | `make lint` | `golangci`, `staticcheck` | golangci-lint (layout linters) or staticcheck (bugs, unused code) reports |
| 4 | `make test` | `postgres` (first part) | a unit test fails. It includes `tests/api` (the exported API against `docs/api.txt`, and the skill's names) and `tests/docs` (decision headers, the paths they name, the index, the roadmap's shape, and the files the tables below name) |
| 5 | `make test-pg` | `postgres`, `probes`, `database-sql` | a database test fails on PostgreSQL. Queries run on pgx itself (decision 267), and with `ANT_TEST_DATABASE_SQL=1` on `database/sql`, as `database-sql` does |
| 6 | `make test-mysql`, `test-mariadb`, `test-sqlite`, `test-mssql` | `dialects`, `sqlite` | a database test fails on that database. Run the target of every dialect whose code path the change touches; SQLite needs no server, so always run it |

- Say in the pull request which steps ran and on which databases. A step you could not run (no Docker, for example) is named as not run, never implied green.
- `make test` without `ANT_TEST_DATABASES` skips every database test, so a green step 4 alone proves little for anything that reaches SQL.
- A failure is fixed, not worked around: never skip, weaken or delete a test to get green, never add `//nolint` or a linter exclusion to silence a real finding, and never rewrite `docs/api.txt` (`go test ./tests/api -update`) or the decision index (`go test ./tests/docs -update`) except for a change you intend and name in the pull request.
- `make lint` compiles every package and test. On a machine with little memory, run it as `GOFLAGS=-p=2 make lint` rather than skipping it.

```sh
make db-up DATABASES=postgres     # start PostgreSQL in Docker (all five without DATABASES)
ANT_TEST_DATABASES=postgres go test ./schema ./migrate .    # packages outside ./tests that use a database
make cover                        # coverage of the PostgreSQL and SQLite runs into coverage.txt, with a per-package table; COVER_DATABASES="sqlite mysql mariadb sqlserver" measures all five, as CI uploads to Codecov
```

- Default ports are in `docker-compose.yml`. On Windows hosts some may be reserved (`netsh interface ipv4 show excludedportrange protocol=tcp`); then run the server on another port and set `ANT_PG_DSN`, `ANT_MYSQL_DSN`, `ANT_MARIADB_DSN` or `ANT_MSSQL_DSN` (MySQL and MariaDB connect as `root`, with `parseTime=true`). SQLite needs nothing. If a run fails there with "Only one usage of each socket address", Windows is out of local ports, not the code wrong: run fewer packages at once (`go test -p 8`), or run the failed test again.
- Each test gets its own schema or database and top-level tests run in parallel. A test that changes process-wide state (`WithNaming`, `WithConvention`, `secure.SetKeys`, `slog`'s default, environment variables) calls `testdb.Serial(t)`, or `fixture.Serial(t)` in `tests/features`.
- The race detector needs cgo: `make test TESTFLAGS=-race` with `ANT_TEST_DATABASES` set, as CI does. Without a C compiler on the host, run it in a `golang` container with `--network host`.
- `go build` inside `tools/antfmt` leaves a binary in the tree; use `go build -o /dev/null ./...`.
- Kill processes with `pkill -x name`, never `pkill -f`, which can match your own shell.

## Layout: what goes where, and why

Every file has exactly one right place, and the tables below name it. A test (`tests/docs`) checks that the tables name every root file and package. Whether a thing is in its right place, only review checks, so the layout holds only if every change keeps it. When a change needs a place no table names, apply the principles, then add the new place to the tables in the same pull request, so the next change finds it written down.

### Principles

1. **One home per thing.** If two places seem to fit, the more specific one wins. If that still leaves a choice, decide, and write the rule here; never leave the next agent to guess.
2. **The root is the public API, grouped by prefix.** The root package is `github.com/skudra-go/ant`, what users import. Go makes a package one directory, and the generic methods of `Table[T]` and `Query[T]` must sit in their type's package, so the root cannot be split into folders without changing the API. Its files are grouped by a prefix instead (see below), so `ls` shows each area together.
3. **Nothing goes in the root that does not need to.** Code that needs no unexported root type (`state`, `builder`, `node`, `unit`) belongs in a package: under `internal/` when only ant uses it, or a public package (`dialect`, `schema`, `migrate`, `qb`, `ids`, ...) when users import it.
4. **One vocabulary of sections.** The sections of the roadmap are the folders of `tests/features` and `tests/conformance` and the prefixes of the root files. A feature has the same section name in all three, so finding one place finds the others.
5. **Names say what a file holds, never its history.** No issue or pull request numbers, review codes, `new`, `old`, `v2` or `fix` in a file, test or identifier name. Cite an issue at the end of a comment, as `(#296)`.
6. **A test lives where its kind says,** by the procedure in [Tests](#tests), so the tests of a feature are always in the same few places.
7. **Moves keep history and references.** Move with `git mv`. Then update everything that names the old path: the `code:` and `tests:` headers of `docs/decisions` (`go test ./tests/docs` fails on a dead path; rerun it with `-update` for the index, and leave each decision's body text as it was decided), this file, `CONTRIBUTING.md`, `docs/databases.md`, `tests/features/README.md`, and code comments that name a file.
8. **No dead code.** staticcheck reports unused unexported code. For exported code in `internal/`, run `go run golang.org/x/tools/cmd/deadcode@latest -test ./...`. An exported root function that it lists is public API without a test, not dead code: add the test.

### Root package files

A root file is `<prefix>_<topic>.go`, with the prefix of its section. A new prefix comes only with a new section, added to this table.

| Prefix | Section | Files and what they hold |
|---|---|---|
| none | core | `ant.go`: `Open`, `Wrap`, `Session`, the context's `state`, tracker claims (`claim`, `ErrConcurrentUse`). `options.go`: `With*` options. `options_conventions.go`: `WithNaming`, `WithConvention`, which are process-wide. `errors.go`: sentinel errors. `errors_kind.go`: `KindOf`, `IsUniqueViolation` and the other classifiers. `exec.go`: running statements, replicas and `OnPrimary`, reading rows. `table.go`: `Table[T]`: `Find`, `Insert`, `DeleteByID`, `Reload`, and the query starters |
| `model_` | model_definition, keys_and_identity | `model_config.go`: `Configure` and the builders (`ModelBuilder`, `ColumnBuilder`, relations). `model_fields.go`: probes from `ant.Fields`, resolving a field pointer. `model_schema.go`: `SchemaOf`, `EnsureCreated`, `TableOf`, the checks a context runs on its models when it opens. `model_misread.go`: the models `Open` refuses because ant would read them another way than their author meant. |
| `value_` | value_handling | `value_json.go`: `JSON[V]` and `Gob[V]`. `value_json_query.go`: `JSONText`, `JSONContains`, `JSONHasKey`, `JSONHas`, `JSONLength` |
| `query_` | querying, performance | `query.go`: `Query[T]` and its terminals. `query_builder.go`: the builder state every query carries. `query_plan.go`: statement shapes cached by plan. `query_cond.go`: conditions. `query_expr.go`: typed expressions. `query_aggregate.go`: aggregates. `query_join.go`: joins and lateral joins. `query_subquery.go`: `InSub`, `Exists`, CTEs, `FromRaw`. `query_projection.go`: `Project`, `Select`. `query_paging.go`: `Page`, `Chunk`, keyset paging. `query_cursor.go`: the text a keyset cursor holds each kind of value in. `query_raw.go`: `Raw`, `RawFile` |
| `relation_` | relations, loading | `relation_include.go`: `Include`, `Load`, `Related`. `relation_joined.go`: `IncludeJoined`. `relation_pivot.go`: many-to-many `Link`, `Unlink`, `SyncLinks`, and the pivot statements `SaveChanges` runs |
| `write_` | writing | `write_upsert.go`: `Upsert`, `InsertMany`, `InsertFrom`, `FirstOrCreate`, `OnConflict`. `write_merge.go`: `Merge`. `write_assign.go`: `Set`, `Inc`. `write_integer_range.go`: refusing an integer too large for its declared column type |
| `track_` | change_tracking | `track_unit.go`: `SaveChanges`, the unit of work. `track_entry.go`: `Add`, `Attach`, `Remove`, `Entry`. `track_graph.go`: `TrackGraph`. `track_hooked.go`: refusing a hook that changes a relation mid-save |
| `tx` | transactions | `tx.go`: `Tx`, `Begin`, savepoints, `Attempts`, `UseTx`, and how a rollback settles the tracker; `tx_settings.go`: `WithTxSetting`, which row-level security needs |
| `lifecycle_` | lifecycle | `lifecycle_hooks.go`: model hooks and observers. `lifecycle_events.go`: `Events`. `lifecycle_validate.go`: `Validate`, and running the model rules before a write |
| `tooling_` | developer_tooling | `tooling_intercept.go`: interceptors and logging. `tooling_dev_logger.go`: readable SQL logs. `tooling_diagnostics.go`: `DryRun`, `Watch`. `tooling_sensitive.go`: hiding sensitive values from logs and errors |

The root also holds the in-package tests, which must stay there (see [Tests](#tests)): `<file>_internal_test.go` beside the file it tests, and `example_test.go`.

### Packages

| Path | What it holds |
|---|---|
| `internal/meta` | model metadata: tags, naming, fields, relations |
| `internal/track` | the tracker: entries, snapshots, identity map, claims, rollback histories |
| `internal/exec`, `internal/scan` | the executor every statement goes through, and the operation a statement performs (`Operation`, which `metrics.Operation` gives users); row scanning |
| `internal/errs`, `internal/jsontext`, `internal/liveschema` | sentinel errors shared by ant's packages; checking values before JSON encoding and reading JSON without losing digits; putting a schema from models or a snapshot in the terms a dialect's `Inspect` uses, to compare the two |
| `internal/planned`, `internal/valuer` | what a migration plan does to a table's columns, indexes and constraints, by name; asking a value what it stores, as `database/sql` does, and whether an encrypted value holds nothing |
| `internal/pgfake` | a PostgreSQL server in the test's own process, for running pgx with no database |
| `internal/testdb` | test targets, per-test databases, `ForEach`, `ForOnly`, `Serial` |
| `qb`, `dialect`, `dialect/<name>` | the SQL AST; rendering, quoting, placeholders and per-database syntax |
| `dialect/postgres/pgxext` | what needs pgx itself: reads that skip `database/sql`, and PostgreSQL features it cannot reach |
| `schema`, `migrate` | DDL model and diff; the parts each dialect implements (`schema.Dialect`) and their kit (`schema/schematest`); the migration engine and CLI |
| `anttest`, `secure`, `ids`, `validate`, `metrics` | test helpers for users; encrypted values; ID generators; validation rules; metrics |
| `contrib/otel`, `anttest/containers`, `tools/antvet`, `tools/antfmt`, `tools/antnew`, `tools/compare` | nested modules: OpenTelemetry tracing and metrics, a database in Docker for users' tests, the analyzer, the formatter, the program that starts a project from `templates/`, benchmarks against other ORMs |
| `tools/antvet/analyzer`, `tools/antvet/cmd/antvet`, `tools/antvet/plugin`, `tools/antvet/gotest`, `tools/antvet/action.yml` | antvet's analyzer; its `go vet` tool; its golangci-lint module plugin, with the sample module CI lints in `plugin/testdata`; the analyzer as `go test` takes it from a `go.vet` file (Go 1.28); the GitHub Action that runs it on a pull request |
| `skills/ant/SKILL.md`, `.claude-plugin` | the skill that teaches coding agents ant's API, and its plugin manifest |
| `docs/` | `decisions/` (why ant works as it does), `ROADMAP.md`, `databases.md`, `api.txt` (the exported API record). User docs live in ant-docs |

### Tests

Pick the first rule that fits:

1. **It uses unexported identifiers.** It stays in its package, as `<file>_internal_test.go` beside the file it tests (`query_plan.go` has `query_plan_internal_test.go`). Go allows nothing else, and this is the only reason a test may sit in the root.
2. **It is an `Example` function for godoc.** It goes in the package's `example_test.go`: godoc shows examples only from the package's own directory.
3. **It is a unit test of a package other than the root** (`qb`, `dialect`, `schema`, `migrate`, `internal/...`, `tools/...`). It goes beside the code, as `<file>_test.go`, so `go test ./qb` tests `qb`.
4. **It tests the root package through its public API.** It goes under `tests/`, never in the root:

| Path | Kind | How it runs |
|---|---|---|
| `tests/features/<section>/` | one short example per feature, which users read to learn ant and the docs link to (`<Tests path="<section>">` in ant-docs). Every feature gets one | every database, `fixture.Run`, `fixture.RunTracked` for a context that tracks, or `fixture.RunWith` for a model's own tables. A database is skipped only for a gap `docs/databases.md` records, with `fixture.Lacks`, `Only`, `Postgres`, `TwoWriters` or `SuppliedKeys` |
| `tests/conformance/<section>/` | everything else ant guarantees: edge cases, regressions, what differs between databases, and checks that need no database | every database in `ANT_TEST_DATABASES` through `testdb.ForEach` (or `ForOnly` when a feature exists on some), or no database at all |
| `tests/matrix` | a grid of source, condition, order, paging and terminal against a Go oracle, with SQL snapshots per dialect (`-update`); its `known` list must stay empty | every database |
| `tests/concurrency` | what servers do, under the race detector | every database |
| `tests/benchmarks` | allocation budgets and benchmarks | `make bench` |
| `tests/drivers` | the errors of drivers that ant reads but does not depend on, such as `ncruces/go-sqlite3` and `lib/pq`. A nested module, so that `go.mod` does not name them | every database, `make test-modules` |
| `tests/api`, `tests/docs` | repository invariants: the exported API and the skill's names; the decisions, the roadmap and the tables of this file | `make test` |

- Both trees use the same sections: `model_definition`, `keys_and_identity`, `querying`, `relations`, `loading`, `writing`, `change_tracking`, `transactions`, `lifecycle`, `value_handling`, `performance`, `developer_tooling`, `testing`, `migrations`. [`tests/features/README.md`](tests/features/README.md) says what each covers. A new section needs a roadmap section first.
- The same file name in both trees is intended. `tests/features/lifecycle/hooks_test.go` teaches hooks; `tests/conformance/lifecycle/hooks_test.go` pins that a hook runs inside its write's transaction on every database.
- Name a test file after the feature it covers (`upsert_test.go`), never after the bug that prompted it. A regression test joins the file of its feature, with the issue cited in the comment above it.
- Shared models and helpers go in the tree's `fixture` package (`tests/features/fixture`, `tests/conformance/fixture`) only when two or more section packages use them. Anything one section uses stays in that section's package.
- Test data goes in a `testdata/` folder beside the test that reads it.

## Where bugs hide

A fix is complete when it holds along every axis below that applies. Most review findings are a sibling that was missed.

- **Databases.** PostgreSQL, MySQL, MariaDB, SQLite, SQL Server. Quoting, placeholders (`$1`, `?`, `@p1`), `RETURNING` (PostgreSQL, SQLite, MariaDB) against `OUTPUT` and `LAST_INSERT_ID`, `OFFSET ... FETCH` (SQL Server needs an `ORDER BY`), upsert syntax (`ON CONFLICT`, `ON DUPLICATE KEY`, `MERGE`), `DEFAULT` in a `VALUES` list (not SQLite), booleans and times (UTC everywhere), collations, and MySQL error 1093 when a write reads its own table. PostgreSQL comes first. A bug only on another database, outside the task, becomes its own issue labelled `dialect: <name>`. Migrations run on all five; each dialect's DDL, inspector and runner live in `dialect/<name>`, and `tests/conformance/migrations/dialect_support_test.go` runs the kit on each.
- **Query shape.** `Where`, model filters (`IgnoreFilters`, `AllRows`), scopes, `Has`/`HasNone`/`Related`, `InSub`, `Exists`, joins, `Include`/`Load`, `Project`/`Select`/`Pluck`, aggregates, `GroupBy`/`Having`, set operations, CTEs, `FromRaw`/`FromFunc`; and the order they are chained in.
- **Paging.** `Page`, `Pages`, `Chunk`, `ChunkByKey`, `Each`, `First`, `Single`, keyset paging, `Limit`/`Offset`.
- **Write paths.** `Insert`, `Update`, `Delete`, `Upsert`, `Merge`; the bulk ones, `InsertMany`, `UpdateMany`, `InsertFrom`, `PrepareBulk`, split by `BatchSize` at the parameter limit; `*Returning`, `ToSQL`, `DryRun`; `Fields`, `Omit`, `InsertOnly`; `OnConflict`, `DoUpdate`, `DoNothing`; `FirstOrCreate`; soft deletes against `ForceDelete`, `WithDeleted`, `Restore`. The bulk path usually builds its SQL apart from the single one.
- **Tracking.** `SaveChanges` against direct writes, a `Session` against the root that does not track (`ErrNoTracking`), `NoTracking`, `Attach`/`Detach`/`MarkModified`, `TrackGraph`, relations (`Link`, `SyncLinks`, many-to-many), the entity states, timestamps (`NoTimestamps`, `Touch`), versions, and hooks (`WithoutHooks`).
- **Transactions.** Outside one, inside `Tx` or `Begin`, in a savepoint, during an `Attempts` retry, with `WithoutAutoTx`, from `UseTx`, with replicas and `WithStickyWrites`; and what each rollback reverses and forgets in the tracker.
- **Model metadata.** Tags against builder calls, naming and conventions, immutable, readonly, computed, generated and sensitive fields, discriminators, embedded structs, pointer against value fields.
- **Values.** NULL against zero, `*T` against `T`, `sql.Null`, JSON, decimals, UUIDs, byte slices, enums, Unicode, empty `In` lists, parameter limits.

## Conventions

- **Layout.** `make fmt` enforces an airy style: one field or argument per line when a call wraps, and blank lines around blocks and before a `return`. Write it that way from the start.
- **Tests.** A fix starts as a failing test through the public API, in the place [Tests](#tests) names, and at least one test must fail without the change. Never weaken or skip a test to pass; fix a wrong one openly.
- **Features.** Each gets a short example test under `tests/features/<section>/`.
- **API.** `docs/api.txt` records the exported API. Rewrite it with `go test ./tests/api -update` only for an intended change, and say so in the pull request.
- **Methods of `Table`, `Query` and `ModelBuilder`.** Each has a type parameter of its own, so that only the packages that call it compile it: the type of an argument, as in `Where[C Cond](c ...C)`, or `[L Lazy](_ ...L)` if it takes none, and `[_ Lazy]` on an unexported one (decisions [355](docs/decisions/355-a-method-of-table-compiles-where-it-is-called.md) and [373](docs/decisions/373-a-method-of-query-compiles-where-it-is-called.md)). `tests/api` checks.
- **Renames.** The old name stays with `// Deprecated: use X.`, and a tool rewrites its uses: `//go:fix inline` on an alias, a constant or a function without type parameters, and a line in `tools/antvet/analyzer/renames.go` for anything generic ([decision 339](docs/decisions/339-a-rename-is-rewritten-by-a-tool.md)). `tests/api` checks.
- **Decisions.** Record a choice between behaviours as a new file in `docs/decisions/`, and run `go test ./tests/docs -update`.
- **Roadmap.** An item skipped gets its reason under it, as `  - Skipped: ...`; `tests/docs` checks.
- **Skill.** When the API or its behaviour changes, update `skills/ant/SKILL.md` and type-check it with ant-docs' doccheck (see `CONTRIBUTING.md`).
- **Docs.** User docs live in ant-docs and describe the latest release. List the pages a change affects in the pull request, and change them there once it ships.
- **Migrations.** No down migrations, ever. Plain SQL files the developer owns, with file handling they can replace. No reverse engineering of models from a database: `drift` checks hand-written models instead.
- **Branches.** GitHub Flow on `main`: a branch named `<type>/<issue>-<topic>` with the commit type (`fix/`, `feat/`, `refactor/`, `chore/`), rebased with `git pull --rebase origin main`, never merged, and a pull request into `main`. Pull requests are squash-merged, so the title is the commit, in Conventional Commits (`fix:`, `feat:`, `docs:`, `fix!:` for a breaking change). `main` needs the `lint` and `test` checks and one approval, and takes pull requests through a merge queue, which tests each on top of the current `main`: rebase only to resolve a conflict. Copilot reviews each push.
- **Reviews.** Work only from unresolved review threads, and check each against the code first: some are already fixed.
