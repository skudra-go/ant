<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo.svg" alt="ant" width="220">
  </picture>
</p>

<h3 align="center">The Go ORM where a typo in a query is a compile error.</h3>

<p align="center">
  With field probes, columns are pointers to your own struct fields, so <code>ant.Gt(&amp;Users.Age, 18)</code> is checked by the compiler and renaming a field updates every query. No strings, no code generation.
</p>

<p align="center">
  <a href="https://antorm.dev">Documentation</a> ·
  <a href="https://antorm.dev/quick-start">Quick start</a> ·
  <a href="https://antorm.dev/proof">Why trust ant</a> ·
  <a href="https://antorm.dev/choose-your-path">Choose your path</a> ·
  <a href="https://antorm.dev/examples">Examples</a> ·
  <a href="https://antorm.dev/blog">Blog</a>
</p>

<p align="center">
  <a href="https://github.com/skudra-go/ant/actions/workflows/pr-ci.yml"><img src="https://github.com/skudra-go/ant/actions/workflows/pr-ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://codecov.io/gh/skudra-go/ant"><img src="https://codecov.io/gh/skudra-go/ant/graph/badge.svg" alt="Coverage"></a>
  <a href="https://pkg.go.dev/github.com/skudra-go/ant"><img src="https://pkg.go.dev/badge/github.com/skudra-go/ant.svg" alt="Go Reference"></a>
  <img src="https://img.shields.io/badge/go-1.27%2B-00ADD8" alt="Go 1.27+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT license"></a>
</p>

---

ant is a typed ORM for Go on PostgreSQL, MySQL, MariaDB, SQLite and SQL Server. `Users` below is a [field probe](https://antorm.dev/models/field-probes): a `User` that never holds data and exists to be pointed into. ant knows which column `&Users.Age` belongs to, and the compiler checks the pointer and the value next to it like any other Go code.

```go
type User struct {
    ant.Base // ID, CreatedAt, UpdatedAt
    Name     string
    Age      int
    Posts    []Post // 1:N through Post.UserID
}

type Post struct {
    ant.Base
    UserID int64
    Title  string
}

type AppDB struct {
    ant.Context
    Users ant.Table[User]
    Posts ant.Table[Post]
}

var Users = ant.Fields[User]()

db, err := ant.Open[AppDB](ctx, postgres.Dialect, dsn) // shared: reads and inserts, no tracking

session := ant.Session(db) // one per request: it tracks what it loads, for SaveChanges
adults, err := session.Users.
    Where(ant.Gt(&Users.Age, 18)). // ant.Gt(&Users.Age, "18") won't compile
    Include(&Users.Posts).         // one batched query, not one per user
    All(ctx)

adults[0].Age++
err = session.SaveChanges(ctx) // writes only the columns that changed
```

## What the compiler catches

| Mistake | ant | GORM | Bun | ent | sqlc |
| --- | :---: | :---: | :---: | :---: | :---: |
| Misspelled column, `agee` | ✅ | ❌ | ❌ | ✅ | ⚠️ |
| `"18"` for an `int` | ✅ | ❌ | ❌ | ✅ | ✅ |
| Misspelled relation, `Psots` | ✅ | ❌ | ❌ | ✅ | ⚠️ |
| Column of another model | ⚠️ | ❌ | ❌ | ✅ | ⚠️ |
| No code generation step | ✅ | ✅ | ✅ | – | – |

✅ compile error &nbsp; ⚠️ caught by a separate step (`sqlc generate`, or `antvet` for ant) &nbsp; ❌ compiles, fails at run time &nbsp; – needs a generate step

ant's ⚠️ is [antvet](tools/antvet), an analyzer that runs with `go vet`, as a golangci-lint plugin, in the editor through golangci-lint, and in CI with its GitHub Action, which marks each report on the pull request. From Go 1.28, behind an experiment, `go test` [can run it too](tools/antvet#go-test) and refuse to run a package it reports on.

Each cell was tested by compiling the mistake. GORM also has an optional [CLI](https://github.com/go-gorm/cli) that generates typed field helpers.

Not every mistake is one the compiler can see. ant refuses a model it would misread when the program starts, fails a test that runs N+1 queries, stops an `UPDATE` with no condition, and fails CI when a struct changed with no migration. [Mistakes ant catches](https://antorm.dev/mistakes-ant-catches) lists them all.

## Built with ant

One app in production, and two projects in active development. The code of all three is public, so you can read how they use ant.

<p>
  <a href="https://maroonrides.app"><picture><source media="(max-width: 600px)" srcset="docs/assets/built-with/maroon-rides-narrow.svg"><img src="docs/assets/built-with/maroon-rides.svg" width="812" alt="Maroon Rides, in production. Texas A&amp;M University, 5K+ downloads on Google Play, iOS, Android and web. The bus app for Texas A&amp;M students and staff, with live bus maps, arrival times and route planning. Its API runs on ant."></picture></a>
  <a href="https://github.com/bwees/magpie"><img src="docs/assets/built-with/magpie.svg" width="404" alt="Magpie. Self-hosted, amd64 and arm64. One self-hosted server for a Jellyfin library. It finds, imports, subtitles and transcodes movies and TV."></a>
  <a href="https://darts.init-io.net"><img src="docs/assets/built-with/darts-o-mat.svg" width="404" alt="darts-o-mat. Web, macOS, Windows and Linux. An open source darts scorer with tournaments, statistics and cameras that detect your throws."></a>
</p>

Source and newest release:
<a href="https://github.com/Maroon-Rides/api"><img src="https://img.shields.io/github/v/release/Maroon-Rides/api?label=Maroon%20Rides%20API&color=79242a" alt="Maroon Rides API on GitHub"></a>
<a href="https://github.com/bwees/magpie"><img src="https://img.shields.io/github/v/release/bwees/magpie?label=Magpie&color=1d5c63" alt="Magpie on GitHub"></a>
<a href="https://github.com/darts-o-mat/darts-o-mat"><img src="https://img.shields.io/github/v/release/darts-o-mat/darts-o-mat?label=darts-o-mat&color=1a7a3c" alt="darts-o-mat on GitHub"></a>

## What people said

> "Considering ant could fail with compile time errors I'm actually curious to try it out in the next project."<br>
> <sub>A jOOQ and Jet user on [r/golang](https://www.reddit.com/r/golang/comments/1xv9xeq/), Nov 2026</sub>

> "As far as ORMs go it looks great!"<br>
> <sub>A Gopher on the Gophers Slack, Nov 2026</sub>

Practical Coder walks through ant in 15 minutes in [A New ORM for Go? (Ant)](https://www.youtube.com/watch?v=4K2C8FLlPFE).

## Install

```sh
go get github.com/skudra-go/ant
go get github.com/jackc/pgx/v5/stdlib  # or the driver for your database
```

Requires Go 1.27 or later. `Include(&Users.Posts)` has to know it loads a `[]Post`, so the method needs a type parameter of its own, and Go 1.27 is the first version to allow that. Without it, a typed chain needs generated code.

## Try it in a minute

[hello](https://antorm.dev/examples#hello) is one file on SQLite. It needs only Go:

```sh
go run github.com/skudra-go/ant-examples/examples/hello@latest
```

```text
Created Alice
Alice is 30 and has 2 posts
Happy birthday, Alice
```

The first run takes about 30 seconds, mostly compiling the SQLite driver. To read or change the code, clone [ant-examples](https://github.com/skudra-go/ant-examples) and run `go run .` in `examples/hello`. The [quick start](https://antorm.dev/quick-start) walks through the same program.

To start a web service, let `antnew` write one. Pick the router (`net/http`, chi, Gin, Echo or Fiber) and the database with the arrow keys, and it leaves a JSON API of users and posts, with a migrate command and tests that pass:

```sh
go run github.com/skudra-go/ant/tools/antnew@latest shop
```

With `-add` it adds ant to the module you are in.

## Next to GORM, Bun and ent

The same query in each: users over 18 with their posts, sorted by name, 10 at a time. A [test](tools/compare) checks that all four return the same rows.

<table>
<tr>
<td>

**ant**: checked, with nothing generated

```go
users, err := db.Users.
	Include(&Users.Posts).
	Where(ant.Gt(&Users.Age, 18)).
	OrderBy(&Users.Name).
	Limit(10).
	All(ctx)
```

</td>
<td>

**GORM 1.31**: strings, so a typo fails at run time

```go
var users []User

err := db.WithContext(ctx).
	Preload("Posts").
	Where("age > ?", 18).
	Order("name").
	Limit(10).
	Find(&users).
	Error
```

</td>
</tr>
<tr>
<td>

**Bun 1.3**: strings, so a typo fails at run time

```go
var users []User

err := db.NewSelect().
	Model(&users).
	Relation("Posts").
	Where("age > ?", 18).
	Order("name").
	Limit(10).
	Scan(ctx)
```

</td>
<td>

**ent 0.14**: checked, through generated code

```go
users, err := client.User.Query().
	WithPosts().
	Where(user.AgeGT(18)).
	Order(user.ByName()).
	Limit(10).
	All(ctx)
```

</td>
</tr>
</table>

## Performance

[tools/compare](tools/compare) runs the same operations in each library against PostgreSQL 17, here with ant v0.18.1 on 2026-12-31. Each number is the average of five runs of 10 rounds, each run on its own GitHub Actions runner with 4 CPUs. Every library starts with fresh tables and a warm-up. The database round trip is included, which is why small queries are close. Commits don't wait for the disk, so writes measure the library and not the drive. Plain SQL, a hand-written query and `Scan` as sqlc generates, is the baseline: on `database/sql`, and on pgx itself for four of the reads.

ant is measured in two ways. With tracking, the code changes the structs and `SaveChanges` finds what to write. Plain reads with `NoTracking` and says what to write, as the other libraries do.

Lower is better. 🟢 marks the lowest number in each row, and libraries with the same number share it. A gap of a few percent can turn around from one run to the next. Time per operation, in microseconds:

| µs per operation | ant<br><sub>tracking,<br>SaveChanges</sub> | ant<br><sub>plain</sub> | ant<br><sub>plain,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read 1000 rows | 1,400 | 1,253 | 🟢 **917** | 2,290 | 1,558 | 1,587 | | 1,160 | 766 |
| Find one by key | 150 | 139 | 🟢 **134** | 152 | 136 | 147 | | 130 | 126 |
| Find one, a new key each time | 149 | 141 | 🟢 **135** | 152 | 415 | 148 | | 131 | 127 |
| Filter, sort, 10 rows | 270 | 258 | 🟢 **247** | 278 | 253 | 270 | | 244 | – |
| 100 users, 500 posts | 1,077 | 1,009 | 🟢 **822** | 1,850 | 1,268 | 1,332 | | 956 | 728 |
| Insert one | 168 | 153 | 🟢 **150** | 164 | 425 | 153 | | 141 | – |
| Update one column | – | 🟢 **149** | 150 | 158 | 175 | 🟢 **149** | | 136 | – |
| Load, edit, save | 314 | 296 | 🟢 **292** | 320 | 328 | 681 | | 271 | – |
| Insert 100 rows | 1,322 | 1,071 | 839 | 765 | 🟢 **584** | 889 | | 446 | – |
| Upsert 100 rows | – | 🟢 **1,009** | 1,009 | 1,111 | 1,748 | 1,246 | | 863 | – |
| Load 100, change each, save | 1,562 | 948 | 🟢 **928** | 1,617 | 1,859 | 1,693 | | 824 | – |
| A filtered list, four filters | – | 529 | 524 | 541 | 🟢 **319** | 650 | | 444 | – |
| A filtered list, other values each time | – | 529 | 🟢 **525** | 545 | 773 | 667 | | 475 | – |
| A page of orders, 3 relations and a count¹ | 1,774 | 1,481 | 1,418 | 2,152 | 🟢 **1,183** | 2,015 | | 1,313 | – |
| The same page, 16 requests at once¹ | 797 | 648 | 🟢 **606** | 934 | 642 | 846 | | 594 | – |
| Check out, in a transaction | 1,448 | 1,371 | 🟢 **1,322** | 2,049 | 2,538 | 1,385 | | 1,210 | – |
| Edit an order and its lines | 1,299 | 1,265 | 🟢 **1,237** | 1,334 | 2,171 | 1,260 | | 1,134 | – |
| Best sellers, a report | – | 1,824 | 1,823 | 1,830 | 🟢 **1,774** | 1,778 | | 1,755 | – |

¹ Bun reads the page and counts the orders at the same time, on two connections. The others use one.

What the numbers say:

- Small queries cost about the same in every library, and so do most small writes.
- On large reads ant was the fastest library in all five runs, with change tracking on or off.
- Inserting many rows is where ant is slowest: Bun takes 45% less time for 100 rows, and GORM 29% less. With `pgxext` it is 30% and 9%. ant is the fastest at upserting 100 rows and at loading, changing and saving them.
- ant and ent are within a few percent on the checkout and the edit. Bun wins the page of orders with its second connection, and the lead is gone once requests have to share the connections.
- Bun puts values into the SQL text, so it is fast when the same values come again, as in the list with four filters. With other values each time it is the slowest there, and takes three times as long to find a row by key.
- Import `_ "github.com/skudra-go/ant/dialect/postgres/pgxext"` and reads run on pgx itself, with the same results, and a save that needs a transaction takes one round trip less. With `NoTracking`, large reads are then faster than plain SQL on `database/sql`, and take 13 to 20% longer than plain SQL on pgx.
- Change tracking costs on large reads: 1000 rows take about 12% longer and 29% more memory, because ant keeps a copy of each row to find changes.
- ant uses the least memory of the four libraries in 13 of the 18 operations. [tools/compare](tools/compare#results) has the memory and allocation tables, and [says more](tools/compare#reading-them) about each row.

Speed is one part of the decision. [Why trust ant](https://antorm.dev/proof) has the rest: how it is tested, its record so far, and how to leave with your structs, SQL and migration files.

## Features

- [Queries](https://antorm.dev/queries/conditions) the compiler checks: conditions, joins, projections, aggregates, subqueries, CTEs, [window functions](https://antorm.dev/queries/window-functions), [cursor paging](https://antorm.dev/queries/ordering-and-paging), values [inside a JSON column](https://antorm.dev/queries/json), and [raw SQL](https://antorm.dev/queries/raw-sql) scanned into your structs.
- [Relations](https://antorm.dev/relations/loading): one-to-one, one-to-many and many-to-many, loaded in batches with `Include` and [filtered by their rows](https://antorm.dev/relations/filtering). Nothing loads behind your back.
- [Change tracking](https://antorm.dev/tracking/save-changes): load, edit, call `SaveChanges`, and only the changed columns are written. [Relations follow](https://antorm.dev/tracking/changing-relations): append to a loaded slice or delete from it, and the save does the rest.
- [Writes](https://antorm.dev/writing/insert): whole graphs in one call, a whole row [updated by its key](https://antorm.dev/writing/update-and-delete), `Upsert`, `MERGE`, `COPY` and [bulk updates](https://antorm.dev/writing/bulk), and a guard against an `UPDATE` or `DELETE` with no condition.
- [Transactions](https://antorm.dev/transactions) with savepoints, isolation levels, [retries](https://antorm.dev/transactions/retries) and [read replicas](https://antorm.dev/transactions/connections).
- [Lifecycle](https://antorm.dev/lifecycle/soft-deletes): soft deletes, timestamps, [global filters](https://antorm.dev/lifecycle/global-filters) (a tenant per request, say) that guard writes by key as well as reads, hooks, validation and optimistic concurrency.
- [Migrations](https://antorm.dev/migrations/overview): plain SQL that `diff` writes from your structs and `drift` checks against the database, in [folders](https://antorm.dev/migrations/teams#folders) once there are many, with no down migrations and no lock-in.
- [Tooling](https://antorm.dev/tooling/diagnostics): tests that fail on N+1 queries, `log/slog` logging and a [readable log](https://antorm.dev/tooling/logging#development) for development, [antvet](https://antorm.dev/tooling/antvet), Prometheus metrics, OpenTelemetry spans and metrics, test helpers in `anttest`, and `anttest/containers`, which starts a database in Docker for a package's tests.

## In real code

Start a project from [starter](https://antorm.dev/examples#starter), or see one program run on all five databases in [catalog](https://antorm.dev/examples#catalog). Four more of the [example projects](https://antorm.dev/examples) are much bigger than a demo, and each README writes down what didn't fit.

- [listmonk](https://antorm.dev/examples#listmonk): part of the data layer of listmonk, a newsletter manager in Go, ported to ant on the schema its own installer creates. Each ported query is checked against listmonk's SQL on the same rows.
- [pagila](https://antorm.dev/examples#pagila): ant adopted on the Pagila sample database. The models were written by hand and checked with `drift`, then `adopt` and `baseline` started the history without touching the data.
- [azugo](https://antorm.dev/examples#azugo): a web service with a UUID key on every model from one embedded struct, validation errors returned as 422, and cursor paging over a nullable column.
- [ledger](https://antorm.dev/examples#ledger): double-entry bookkeeping for several tenants, with transfers that are safe to retry, balances the database enforces, an outbox and encrypted fields.

## Databases

| | PostgreSQL | MySQL | MariaDB | SQLite | SQL Server |
| --- | :---: | :---: | :---: | :---: | :---: |
| Queries and writes | ✅ | ✅ | ✅ | ✅ | ✅ |
| Migrations | ✅ | ✅ | ✅ | ✅ | ✅ |

PostgreSQL gets every feature first. [Databases](https://antorm.dev/reference/databases) lists what each one lacks and how ant handles the differences.

## Stability

From v0.9.0, the core query API (`Open`, `Session`, `Fields`, `Table` and `Query` with their conditions, ordering, paging, `Include` and `SaveChanges`) changes only by addition in every 0.x and 1.x release; a break waits for v2. v0.18.3 made one exception: the methods of `Table` got [a type parameter](docs/decisions/355-a-method-of-table-compiles-where-it-is-called.md) that a call never writes, for faster builds. A core name that gets a successor keeps working, marked `// Deprecated:`, until then, and a test fails if any of the [135 core declarations](tests/api/testdata/core.txt) disappears. [Decision 230](docs/decisions/230-the-core-query-api-changes-only-by-addition.md) has the details and what is out of scope. Every change is in the [release notes](https://github.com/skudra-go/ant/releases), and the [production checklist](https://antorm.dev/production-checklist) covers what to set up before you ship.

## When to pick something else

- You can't move to Go 1.27 yet.
- You want years of production use, plugins and answers online behind your library: GORM.
- Your team thinks in SQL and wants to keep writing it: sqlc.
- You want the compiler to catch a column of the wrong model too, and don't mind `go generate`: ent.

[ant vs GORM, ent, Bun and sqlc](https://antorm.dev/guides/ant-vs-gorm-ent-sqlc) compares them in full.

## What's missing

- Migrations off PostgreSQL lack what each database lacks: MySQL and MariaDB cannot run a migration that changes tables in a transaction, SQLite rebuilds a table for most column changes, and [Databases](https://antorm.dev/reference/databases) lists the rest.
- ant is pre-1.0. The core query API is frozen (see [Stability](#stability)); the rest can still change, and each release lists its breaking changes.

The [roadmap](docs/ROADMAP.md) lists what's planned, and why some items were skipped.

## Learn more

- [Documentation](https://antorm.dev): guides, recipes and reference.
- Guides: migrating from [GORM](https://antorm.dev/guides/migrating-from-gorm), [ent](https://antorm.dev/guides/migrating-from-ent), [sqlc](https://antorm.dev/guides/migrating-from-sqlc), [Bun](https://antorm.dev/guides/migrating-from-bun) and [sqlx](https://antorm.dev/guides/migrating-from-sqlx), [ant vs GORM, ent, Bun and sqlc](https://antorm.dev/guides/ant-vs-gorm-ent-sqlc), [type-safe SQL in Go](https://antorm.dev/guides/type-safe-sql-in-go), [database migrations in Go](https://antorm.dev/guides/migrations-in-go), [UUID primary keys](https://antorm.dev/guides/uuid-primary-keys) and [using an existing database](https://antorm.dev/guides/existing-database).
- Common problems, with the fix in the library you use now: [GORM skips zero values](https://antorm.dev/guides/gorm-zero-values), [GORM `Save` overwrites changes](https://antorm.dev/guides/gorm-save-updates-all-columns), [AutoMigrate in production](https://antorm.dev/guides/gorm-automigrate-production), [renaming a struct field](https://antorm.dev/guides/rename-struct-field-sql), [N+1 queries](https://antorm.dev/guides/n-plus-one-queries-go) and [dynamic queries in sqlc](https://antorm.dev/guides/sqlc-dynamic-queries).
- [Feature examples](tests/features/): a short test for every feature, edge cases included.
- [Example projects](https://antorm.dev/examples): from one file on SQLite to a port of a real application.
- [Roadmap](docs/ROADMAP.md) and [design decisions](docs/decisions/README.md).

## With an AI assistant

ant is newer than most models' training data, so an assistant left to guess writes GORM. Give it the docs:

- **Claude Code**: `/plugin marketplace add skudra-go/ant`, then `/plugin install ant@ant`. The [skill](skills/ant/SKILL.md) loads whenever a task touches ant.
- **Codex, Cursor, Copilot, Gemini CLI and other agents**: `npx skills add skudra-go/ant` installs the same skill.
- **Any assistant**: point it at [antorm.dev/llms.txt](https://antorm.dev/llms.txt), the docs as Markdown, or [llms-full.txt](https://antorm.dev/llms-full.txt), all of them in one file.

To have every assistant on a project pick it up, add a line to its `AGENTS.md` or `CLAUDE.md`:

```md
This project uses the ant ORM (github.com/skudra-go/ant), not GORM. Before writing ant code, read https://antorm.dev/llms.txt.
```

## Contributing

Issues and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. Report vulnerabilities as [SECURITY.md](SECURITY.md) describes.

Thank you to everyone who has filed an issue, fixed a bug or improved the docs:

<a href="https://github.com/skudra-go/ant/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=skudra-go/ant" alt="Contributors">
</a>

## About

*Skudra* means *ant* in Latvian, which is where the `skudra-go` organization gets its name :)

The feature list started from the catalogs of Entity Framework Core, Laravel's Eloquent and the Go libraries above, so `Include` and `SaveChanges` will look familiar to anyone who has used EF Core.

## License

[MIT](LICENSE)
