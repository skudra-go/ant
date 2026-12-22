# compare

Benchmarks of ant, GORM 1.31, Bun 1.3, ent 0.14 and plain `database/sql` doing the same work on PostgreSQL. Plain `database/sql` stands in for sqlc, which generates the same kind of code. sqlc can also generate code for pgx itself (`sql_package: pgx/v5`), and `pgx` stands in for that in three of the reads. It's a separate module so ant doesn't depend on the others.

`TestSameQuery` runs the [README](../../README.md#next-to-gorm-bun-and-ent) query in all four libraries and checks they return the same rows. `TestIncludeLoadsEveryRow` checks every column of the 100 users and 500 posts of `Include100` against plain SQL, in each library.

## Run it

```sh
make db-up DATABASES=postgres   # from the repo root
cd tools/compare
go test -run '^$' -bench . -benchmem -count 10 | tee new.txt
COMPARE_DATABASE_SQL=1 go test -run '^$' -bench /ant -benchmem -count 10 | tee database-sql.txt
go run golang.org/x/perf/cmd/benchstat@latest new.txt
```

The module imports `pgxext`, so ant's reads run on pgx itself. With `COMPARE_DATABASE_SQL` set they go through `database/sql`, as in a program that doesn't import it.

`ANT_PG_DSN` picks another database. After changing `ent/schema`, run `go generate ./ent`.

## What each benchmark does

The tables hold 1000 users with 5 posts each.

| Benchmark | Work |
| --- | --- |
| `Read1000` | Every user, 1000 rows |
| `FindOne` | One user by key |
| `FindVaried` | One user by key, a different key each time |
| `FilteredQuery` | `age > 30 AND name LIKE 'user 1%'`, by name, 10 rows |
| `Include100` | 100 users and their 500 posts, in two queries |
| `Insert` | One user |
| `UpdateOneColumn` | `UPDATE ... SET age` by key, without loading the row |
| `LoadEditSave` | Load a user, change the age, save it: one request's work |

- All libraries share one connection pool. `pgx` has a pool of its own, pgx's.
- `ant` has change tracking on, its default, with a new `ant.Session` per operation, like a request handler. `ant-notrack` uses `NoTracking`.
- Commits don't wait for the disk (`synchronous_commit=off`). On the machine of the earlier results that wait was up to 9 ms and varied by ±90%, which hid the libraries completely.

## Results

[results.txt](results.txt) and, for ant without `pgxext`, [results-database-sql.txt](results-database-sql.txt), from 2026-12-22: the code of ant v0.10.0, Go 1.27.5 and PostgreSQL 17.12 on a GitHub Actions runner (4 CPUs of an AMD EPYC 9V45). All of it ran in one job, the two builds of each round one after the other. Earlier results are in this file's history. They come from another machine, so don't compare them with these.

Each number is the median of 10 runs, and each run repeats the operation for a second and averages. The round trip to the database is in every number. Run-to-run spread was within ±15%, except ent on `Read1000` (±24%). Absolute numbers depend on the machine, so compare within a row.

Time per operation, in µs:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 1,077 | 979 | 🟢 **712** | 1,882 | 1,256 | 1,288 | | 937 | 611 |
| FindOne | 🟢 **102** | 🟢 **97.0** | 🟢 **97.8** | 107 | 🟢 **96.5** | 🟢 **104** | | 92.7 | 87.3 |
| FilteredQuery | 🟢 **193** | 🟢 **183** | 🟢 **179** | 201 | 🟢 **183** | 🟢 **192** | | 179 | – |
| Include100 | 786 | 738 | 🟢 **620** | 1,417 | 983 | 1,039 | | 729 | 569 |
| Insert | 🟢 **103** | – | – | 🟢 **113** | 314 | 🟢 **107** | | 97.1 | – |
| UpdateOneColumn | 🟢 **101** | – | – | 🟢 **111** | 127 | 🟢 **105** | | 96.7 | – |
| LoadEditSave | 🟢 **216** | – | – | 🟢 **231** | 244 | 514 | | 195 | – |

Memory per operation, in KiB:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 356 | 275 | 🟢 **216** | 391 | 295 | 589 | | 257 | 282 |
| FindOne | 3.5 | 3.1 | 🟢 **2.8** | 5.7 | 6.3 | 4.9 | | 1.5 | 0.9 |
| FilteredQuery | 8.9 | 7.6 | 🟢 **6.6** | 9.7 | 9.3 | 11.9 | | 3.8 | – |
| Include100 | 256 | 223 | 🟢 **201** | 361 | 277 | 335 | | 257 | 264 |
| Insert | 🟢 **1.8** | – | – | 7.1 | 6.8 | 3.7 | | 1.3 | – |
| UpdateOneColumn | 🟢 **2.2** | – | – | 5.6 | 5.0 | 3.1 | | 0.3 | – |
| LoadEditSave | 🟢 **5.0** | – | – | 11.2 | 11.2 | 10.7 | | 1.8 | – |

Allocations per operation:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 6,810 | 6,793 | 🟢 **2,034** | 14,809 | 8,790 | 15,843 | | 7,772 | 4,010 |
| FindOne | 67 | 50 | 🟢 **29** | 89 | 41 | 126 | | 36 | 15 |
| FilteredQuery | 129 | 112 | 🟢 **55** | 219 | 124 | 305 | | 99 | – |
| Include100 | 3,161 | 3,139 | 🟢 **814** | 9,557 | 6,218 | 8,152 | | 4,063 | 2,332 |
| Insert | 🟢 **34** | – | – | 79 | 53 | 86 | | 22 | – |
| UpdateOneColumn | 25 | – | – | 61 | 🟢 **14** | 64 | | 8 | – |
| LoadEditSave | 109 | – | – | 146 | 🟢 **52** | 269 | | 44 | – |

🟢 is the best library in each row. For time it is shared by any within 10%: a second run on another machine (a Ryzen 5 3600) kept the order of the large reads, but not of libraries that close. For memory and allocations, which barely vary, it is shared by any within 1%. Plain SQL is the baseline and doesn't compete. On pgx it was measured for three reads.

## Reading them

- Small queries cost about the same everywhere: a single statement is within 17% of Plain SQL on `database/sql`, mostly the round trip, apart from Bun's insert and update.
- With `pgxext` imported, ant's reads skip most of `database/sql`. Untracked, 1000 rows take 24% less time than Plain SQL on `database/sql`, and `Include100` 15% less. Plain SQL on pgx is faster still: ant takes 17% longer for 1000 rows, 9% longer for `Include100` and 12% longer for `FindOne`. With tracking, `pgxext` takes `Read1000` to 841 µs and `Include100` to 680 µs.
- Without it, `NoTracking` reads are within 5% of Plain SQL on `database/sql`, and faster than GORM, Bun and ent on large reads.
- Change tracking costs on large reads. ant keeps a copy of each loaded row to find changes, so 1000 rows take about 10% longer and 29% more memory than with `NoTracking`.
- `FindOne` reads the same key every time, which suits Bun: it puts values into the SQL text, so the statement is in pgx's cache only when the same values come again. With a different key each time (`FindVaried`), ant takes 92 µs, ent 100 µs and Bun 303 µs.
- Bun's insert is slow for the same reason: pgx prepares every insert as a new statement, an extra round trip. `default_query_exec_mode=simple_protocol` in the DSN avoids it. ent's `UpdateOne` reads the row back in a transaction, so `LoadEditSave` sends four statements instead of two.
- ant uses the least memory of the four libraries in every row, with `NoTracking` where it applies. Bun allocates the least on updates; with `pgxext`, ant allocates the least on every read, and on inserts either way.
