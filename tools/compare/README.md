# compare

Benchmarks of ant, GORM 1.31, Bun 1.3, ent 0.14 and plain `database/sql` doing the same work on PostgreSQL. Plain `database/sql` stands in for sqlc, which generates the same kind of code. sqlc can also generate code for pgx itself (`sql_package: pgx/v5`), and `pgx` stands in for that in four of the reads. It's a separate module so ant doesn't depend on the others.

`TestSameQuery` runs the [README](../../README.md#next-to-gorm-bun-and-ent) query in all four libraries and checks they return the same rows. `TestIncludeLoadsEveryRow` checks every column of the 100 users and 500 posts of `Include100` against plain SQL, in each library.

## Run it

```sh
make db-up DATABASES=postgres   # from the repo root
cd tools/compare
go test -run '^$' -bench . -benchmem -count 10 | tee new.txt
COMPARE_DATABASE_SQL=1 go test -run '^$' -bench /ant -benchmem -count 10 | tee database-sql.txt
go run golang.org/x/perf/cmd/benchstat@latest new.txt
```

`go run ./summary results` prints the tables below from the files in [results](results). To make tables of your own, put your output in another directory as `run-1.txt` and `run-1-database-sql.txt`, a second run as `run-2.txt` and so on, and pass that directory.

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

Five runs from 2026-12-23, with the code of ant v0.10.0, Go 1.27.5 and PostgreSQL 17.12. Each ran on its own GitHub Actions runner with 4 CPUs: two on an AMD EPYC 9V74, and one each on an EPYC 7763, an EPYC 9V45 and an Intel Xeon 6975P-C. The raw output is in [results](results): `run-N.txt`, and `run-N-database-sql.txt` for ant without `pgxext`. Earlier results are in this file's history. They come from one machine, so don't compare them with these.

A run has 10 rounds, the two builds of each round one after the other, and a round repeats each operation for a second. A number in the tables is the median of the 10 rounds, averaged over the five runs. The round trip to the database is in every number. Within a run, rounds stayed within ±17% of the median, except Plain SQL on pgx on `Read1000` (±24%). The slowest runner took about twice as long as the fastest, so compare within a row.

🟢 marks the best library in a row, never more than one, and ant's three columns count as one library. It has to be the best in all five runs and lead the next library by at least 5% on average. Any other row is too close to call: another machine could put another library first. Plain SQL is the baseline and doesn't compete. On pgx it was measured for four reads.

Time per operation, in µs:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 1,234 | 1,106 | 🟢 **809** | 2,082 | 1,407 | 1,448 | | 1,051 | 686 |
| FindOne<br><sub>too close to call</sub> | 133 | 126 | 121 | 136 | 121 | 131 | | 117 | 113 |
| FindVaried | 133 | 122 | 🟢 **119** | 136 | 356 | 130 | | 118 | 113 |
| FilteredQuery<br><sub>too close to call</sub> | 244 | 229 | 218 | 252 | 225 | 242 | | 217 | – |
| Include100 | 949 | 880 | 🟢 **730** | 1,641 | 1,147 | 1,194 | | 851 | 653 |
| Insert<br><sub>too close to call</sub> | 134 | – | – | 146 | 360 | 136 | | 126 | – |
| UpdateOneColumn<br><sub>too close to call</sub> | 133 | – | – | 141 | 161 | 134 | | 122 | – |
| LoadEditSave<br><sub>too close to call</sub> | 278 | – | – | 283 | 296 | 617 | | 242 | – |

Memory per operation, in KiB:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 356 | 275 | 🟢 **223** | 391 | 295 | 589 | | 257 | 282 |
| FindOne | 3.6 | 3.1 | 🟢 **2.8** | 5.7 | 6.3 | 4.9 | | 1.5 | 0.9 |
| FindVaried | 3.6 | 2.5 | 🟢 **2.2** | 5.7 | 7.2 | 4.9 | | 1.5 | 1.0 |
| FilteredQuery | 8.9 | 7.6 | 🟢 **6.6** | 9.7 | 9.3 | 11.9 | | 3.8 | – |
| Include100 | 256 | 223 | 🟢 **202** | 361 | 277 | 335 | | 257 | 264 |
| Insert | 🟢 **1.8** | – | – | 7.1 | 6.8 | 3.7 | | 1.3 | – |
| UpdateOneColumn | 🟢 **2.2** | – | – | 5.6 | 5.0 | 3.1 | | 0.3 | – |
| LoadEditSave | 🟢 **5.1** | – | – | 11.2 | 11.2 | 10.7 | | 1.8 | – |

Allocations per operation:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 6,810 | 6,793 | 🟢 **2,035** | 14,810 | 8,790 | 15,843 | | 7,772 | 4,010 |
| FindOne | 67 | 50 | 🟢 **29** | 89 | 41 | 126 | | 36 | 15 |
| FindVaried | 65 | 44 | 🟢 **23** | 88 | 61 | 125 | | 36 | 15 |
| FilteredQuery | 129 | 112 | 🟢 **55** | 219 | 124 | 305 | | 99 | – |
| Include100 | 3,161 | 3,139 | 🟢 **815** | 9,558 | 6,218 | 8,152 | | 4,063 | 2,332 |
| Insert | 🟢 **34** | – | – | 79 | 53 | 86 | | 22 | – |
| UpdateOneColumn | 25 | – | – | 61 | 🟢 **14** | 64 | | 8 | – |
| LoadEditSave | 109 | – | – | 146 | 🟢 **52** | 269 | | 44 | – |

## Reading them

- Small queries cost about the same everywhere: a single statement is within 17% of Plain SQL on `database/sql`, mostly the round trip, apart from Bun's insert, update and `FindVaried`.
- On `Read1000` and `Include100`, each of ant's columns was faster than GORM, Bun and ent in all five runs. With tracking on and without `pgxext`, Bun, the next one, takes 14% and 21% longer.
- With `pgxext` imported, ant's reads skip most of `database/sql`. Untracked, 1000 rows take 23% less time than Plain SQL on `database/sql`, and `Include100` 14% less. Plain SQL on pgx is faster still: ant takes 18% longer for 1000 rows, 12% longer for `Include100` and 7% longer for `FindOne`. With tracking, `pgxext` takes `Read1000` to 943 µs and `Include100` to 801 µs.
- Without it, large `NoTracking` reads take 3 to 5% longer than Plain SQL on `database/sql`.
- Change tracking costs on large reads. ant keeps a copy of each loaded row to find changes, so 1000 rows take about 12% longer and 29% more memory than with `NoTracking`.
- `FindOne` reads the same key every time, which suits Bun: it puts values into the SQL text, so the statement is in pgx's cache only when the same values come again. `FindVaried` asks for a different key each time, as an application does, and there Bun takes three times as long.
- Bun's insert is slow for the same reason: pgx prepares every insert as a new statement, an extra round trip. `default_query_exec_mode=simple_protocol` in the DSN avoids it. ent's `UpdateOne` reads the row back in a transaction, so `LoadEditSave` sends four statements instead of two.
- ant uses the least memory of the four libraries in every row, with `NoTracking` where it applies. Bun allocates the least on updates; with `pgxext`, ant allocates the least on every read, and on inserts either way.
