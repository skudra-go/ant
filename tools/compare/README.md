# compare

Benchmarks of ant, GORM 1.31, Bun 1.3, ent 0.14 and plain `database/sql` doing the same work on PostgreSQL. Plain `database/sql` stands in for sqlc, which generates the same kind of code. It's a separate module so ant doesn't depend on the others.

`TestSameQuery` runs the [README](../../README.md#next-to-gorm-bun-and-ent) query in all four libraries and checks they return the same rows.

## Run it

```sh
make db-up DATABASES=postgres   # from the repo root
cd tools/compare
go test -run '^$' -bench . -benchmem -count 10 | tee new.txt
go run golang.org/x/perf/cmd/benchstat@latest new.txt
```

`ANT_PG_DSN` picks another database. After changing `ent/schema`, run `go generate ./ent`.

## What each benchmark does

The tables hold 1000 users with 5 posts each.

| Benchmark | Work |
| --- | --- |
| `Read1000` | Every user, 1000 rows |
| `FindOne` | One user by key |
| `FilteredQuery` | `age > 30 AND name LIKE 'user 1%'`, by name, 10 rows |
| `Include100` | 100 users and their 500 posts, in two queries |
| `Insert` | One user |
| `UpdateOneColumn` | `UPDATE ... SET age` by key, without loading the row |
| `LoadEditSave` | Load a user, change the age, save it: one request's work |

- All libraries share one connection pool.
- `ant` has change tracking on, its default, with a new `ant.Session` per operation, like a request handler. `ant-notrack` uses `NoTracking`.
- Commits don't wait for the disk (`synchronous_commit=off`). On this machine that wait was up to 9 ms and varied by ±90%, which hid the libraries completely.

## Results

[results.txt](results.txt), from 2026-12-12: ant v0.8.0, Ryzen 5 3600, Go 1.27.3, PostgreSQL 17.11 in Docker on WSL2. `Read1000`, `FilteredQuery` and `Include100` come from one run, and the other four from a second run on an idle machine, after writes in the first were disturbed. Earlier results are in this file's history.

Each number is the median of 10 runs, and each run repeats the operation for a second and averages. The round trip to the database is in every number. Run-to-run spread was within ±10%, except Plain SQL and ent on `Read1000` (±12%, ±11%) and ent on `Include100` (±14%). Absolute numbers depend on the machine, so compare within a row.

Time per operation, in µs:

| | ant | ant<br><sub>NoTracking</sub> | GORM | Bun | ent | | Plain SQL<br><sub>baseline</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | - | ---: |
| Read1000 | 2,194 | 🟢 **1,903** | 3,383 | 2,456 | 2,439 | | 1,684 |
| FindOne | 433 | 422 | 439 | 🟢 **406** | 413 | | 405 |
| FilteredQuery | 611 | 🟢 **543** | 561 | 586 | 639 | | 581 |
| Include100 | 2,722 | 2,405 | 3,383 | 2,459 | 🟢 **2,335** | | 1,631 |
| Insert | 🟢 **426** | – | 446 | 1,230 | 453 | | 415 |
| UpdateOneColumn | 🟢 **423** | – | 442 | 472 | 433 | | 415 |
| LoadEditSave | 🟢 **891** | – | 902 | 918 | 2,055 | | 838 |

Memory per operation, in KiB:

| | ant | ant<br><sub>NoTracking</sub> | GORM | Bun | ent | | Plain SQL<br><sub>baseline</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | - | ---: |
| Read1000 | 582 | 🟢 **276** | 392 | 295 | 589 | | 257 |
| FindOne | 4.0 | 🟢 **3.5** | 5.7 | 6.3 | 4.9 | | 1.5 |
| FilteredQuery | 11.7 | 🟢 **8.0** | 9.7 | 9.3 | 11.9 | | 3.8 |
| Include100 | 487 | 🟢 **241** | 362 | 277 | 335 | | 257 |
| Insert | 🟢 **1.9** | – | 7.1 | 6.8 | 3.7 | | 1.3 |
| UpdateOneColumn | 🟢 **2.4** | – | 5.6 | 5.0 | 3.1 | | 0.3 |
| LoadEditSave | 🟢 **6.0** | – | 11.2 | 11.2 | 10.7 | | 1.8 |

Allocations per operation:

| | ant | ant<br><sub>NoTracking</sub> | GORM | Bun | ent | | Plain SQL<br><sub>baseline</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | - | ---: |
| Read1000 | 🟢 **6,851** | 🟢 **6,794** | 14,810 | 8,790 | 15,840 | | 7,772 |
| FindOne | 68 | 52 | 89 | 🟢 **41** | 126 | | 36 |
| FilteredQuery | 147 | 🟢 **115** | 219 | 124 | 305 | | 99 |
| Include100 | 5,013 | 🟢 **3,146** | 9,558 | 6,218 | 8,152 | | 4,063 |
| Insert | 🟢 **34** | – | 79 | 54 | 86 | | 23 |
| UpdateOneColumn | 26 | – | 61 | 🟢 **14** | 64 | | 8 |
| LoadEditSave | 117 | – | 146 | 🟢 **52** | 269 | | 44 |

🟢 is the best library in each row, shared by any within 1% of it. Plain SQL is the baseline and doesn't compete.

## Reading them

- Small queries cost about the same everywhere: within 14% of Plain SQL, mostly the round trip, apart from the two defaults below.
- Change tracking costs on large reads. ant keeps a copy of each loaded row to find changes, so 1000 rows take about 15% longer and twice the memory as with `NoTracking`, with about the same number of allocations. With `NoTracking`, ant is the fastest library on 1000 rows, 13% over Plain SQL, and 3% behind ent on `Include100`.
- Writes are close, with two exceptions caused by defaults. Bun puts values into the SQL text, so pgx prepares every insert as a new statement, an extra round trip; `default_query_exec_mode=simple_protocol` in the DSN brought it to 452 µs (measured on 2026-11-10). ent's `UpdateOne` reads the row back in a transaction, so `LoadEditSave` sends four statements instead of two.
- ant uses the least memory in every row, with `NoTracking` where it applies. Bun allocates the least on single-row reads and updates; ant allocates the least on large reads, filtered queries and inserts.
