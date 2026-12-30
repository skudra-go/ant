# compare

Benchmarks of ant, GORM 1.31, Bun 1.3, ent 0.14 and plain `database/sql` doing the same work on PostgreSQL. Plain `database/sql` stands in for sqlc, which generates the same kind of code. sqlc can also generate code for pgx itself (`sql_package: pgx/v5`), and `pgx` stands in for that in four of the reads. It's a separate module so ant doesn't depend on the others.

`TestSameQuery` runs the [README](../../README.md#next-to-gorm-bun-and-ent) query in all four libraries and checks they return the same rows. `TestIncludeLoadsEveryRow` checks every column of the 100 users and 500 posts of `Include100` against plain SQL, in each library.

## Run it

```sh
make db-up DATABASES=postgres   # from the repo root
cd tools/compare
for round in $(seq 10); do go test -run '^$' -bench . -benchmem | tee -a new.txt; done
go run golang.org/x/perf/cmd/benchstat@latest new.txt
```

A round takes about four minutes. `ANT_PG_DSN` picks another database. After changing `ent/schema`, run `go generate ./ent`.

`go run ./summary results` prints the tables below from the files in [results](results). To make tables of your own, put your output in another directory as `run-1.txt`, a second run as `run-2.txt` and so on, and pass that directory.

The numbers below come from GitHub's machines. The [Benchmarks workflow](../../.github/workflows/benchmarks.yml) starts by hand, or when a branch called `measure/...` is pushed. It measures on five machines and puts the tables in the summary of its run. A pull request then copies the raw files here and updates the tables.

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
| `InsertMany` | 100 users at once, whose new keys are read back |

The rest are requests of a small shop, which has customers, products with a JSON column, and orders with lines. Orders are soft-deleted, carry a version that a write checks, and have a hook that tidies their note. `TestShopsAgree` checks that every library returns the same data and leaves the same rows.

| Benchmark | Work |
| --- | --- |
| `UpsertMany` | 100 products by their SKU, each with a new price |
| `Reprice` | Load 100 products, give each another price, save them |
| `OrderList` | Three columns of the orders and their customers, 20 rows, with one of four filters |
| `OrderListVaried` | The same list, with other values in the filter each time |
| `OrderPage` | A page of the paid orders of gold customers, the newest first: 20 orders, each with its customer, its lines and their products, and the total count |
| `OrderPageBusy` | The same page, for 16 requests at once that share 8 connections |
| `Checkout` | In a transaction: read a customer and the products, take one of each from the stock, insert the order and its lines |
| `EditOrder` | Load an order with its lines, change one line, replace another and save, if the version is still the one read |
| `BestSellers` | The ten products that brought the most money: two joins, two sums and a `GROUP BY` |

Each library does it the way its own documentation would, so the number of round trips differs, and that decides most of these: one takes longer than everything a library does between two of them.

- `OrderPage`: ant takes three with `IncludeJoined`, as plain SQL does. Bun counts and reads at the same time on two connections. GORM and ent load each relation with a statement of its own.
- `Checkout`: with `SaveChanges`, ant locks the products it reads, changes them and saves. Everyone else, plain ant included, lowers the stock with an `UPDATE` that checks it. Both ways of ant use `ant.AllOrNothing()`, so that no write takes a savepoint inside the transaction.
- `Reprice`: GORM saves the slice, Bun has a bulk update, and ent, which can't update many rows with a value each, upserts them.

### Two ways to use ant

- **tracking, SaveChanges**: a new `ant.Session` per operation, as a request handler has. The code loads, changes the structs and calls `SaveChanges`, which finds what to write.
- **plain**: reads with `NoTracking`, and writes that say what to write, such as `Insert`, `Update` and `UpdateMany`. That is how the other libraries work, so compare them with this one.

Where ant has one way to do something, as for an upsert or a report, only the plain column has a number. The third column is the plain one in a program that imports `pgxext`, so that ant's reads run on pgx itself.

### What keeps it fair

- Each library starts each benchmark with new tables, vacuumed, and connections of its own. It then runs the operation unmeasured for 0.3 seconds, and at least 20 times, so that connections are open, statements are prepared and the tables are in memory.
- They run one after the other, ant last. As each has its own start, that should gain nothing. With `COMPARE_ANT_FIRST=1` ant goes first: tried on four of the benchmarks, its numbers moved by up to 9% both ways, which is their noise on that machine.
- Every edit changes the row, so no library can skip a write that another one sends. The first results of v0.18.0 had that flaw: `EditOrder` set the same values for each library in turn, so the one that came second found many rows as it wanted them. They also measured ant without `pgxext` in a process of its own. Both are fixed here, so don't compare the two.
- Tests check that all libraries return the same rows and leave the same ones, that every run starts the same, and that `pgxext` is used only where the column says so.
- Commits don't wait for the disk (`synchronous_commit=off`). On the machine of the earlier results that wait was up to 9 ms and varied by ±90%, which hid the libraries completely.

## Results

Five runs from 2026-12-30, with the code of ant v0.18.0, Go 1.27.5 and PostgreSQL 17.12. Each ran on its own GitHub Actions runner with 4 CPUs: two on an AMD EPYC 9V74, two on an EPYC 7763 and one on an EPYC 9V45. The raw output is in [results](results): `run-N.txt`, and `run-N-database-sql.txt` for ant without `pgxext`. Earlier results are in this file's history. They come from other machines, so don't compare them with these.

A run has 10 rounds, the two builds of each round one after the other, and a round repeats each operation for a second. A number in the tables is the median of the 10 rounds, averaged over the five runs. The round trip to the database is in every number. Within a run, rounds stayed within ±21% of the median, except Plain SQL on `Insert` (±26%) and GORM on `Read1000` (±44%). The slowest runner took about two and a half times as long as the fastest, so compare within a row.

🟢 marks the lowest number in each row. Libraries with the same number share it, and ant's three columns count as one library. A gap of a few percent can turn around from one run to the next: on `Insert` and `UpdateOneColumn` ent was ahead of ant in four runs and behind in one, by 1 to 2%. Plain SQL is the baseline and doesn't compete. On pgx it was measured for four reads.

Time per operation, in µs:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 1,310 | 1,164 | 🟢 **878** | 2,170 | 1,481 | 1,507 | | 1,089 | 739 |
| FindOne | 149 | 140 | 134 | 151 | 🟢 **133** | 144 | | 128 | 124 |
| FindVaried | 149 | 137 | 🟢 **132** | 151 | 386 | 144 | | 129 | 124 |
| FilteredQuery | 267 | 252 | 🟢 **242** | 273 | 247 | 261 | | 236 | – |
| Include100 | 1,020 | 951 | 🟢 **786** | 1,716 | 1,214 | 1,251 | | 908 | 705 |
| Insert | 150 | – | – | 162 | 388 | 🟢 **149** | | 139 | – |
| UpdateOneColumn | 149 | – | – | 157 | 176 | 🟢 **148** | | 135 | – |
| LoadEditSave | 🟢 **310** | – | – | 313 | 320 | 675 | | 267 | – |
| OrderPage | 1,662 | 1,409 | 1,347 | 2,030 | 🟢 **1,148** | 1,906 | | 1,408 | – |
| Checkout | 1,373 | – | – | 1,965 | 2,298 | 🟢 **1,311** | | 1,157 | – |
| EditOrder | 1,251 | – | – | 1,257 | 1,977 | 🟢 **1,204** | | 1,095 | – |
| BestSellers | 1,851 | – | – | 1,820 | 1,784 | 🟢 **1,782** | | 1,796 | – |

Memory per operation, in KiB:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 356 | 275 | 🟢 **216** | 391 | 295 | 589 | | 257 | 282 |
| FindOne | 3.6 | 3.0 | 🟢 **2.8** | 5.7 | 6.3 | 4.9 | | 1.5 | 1.0 |
| FindVaried | 3.6 | 2.4 | 🟢 **2.2** | 5.7 | 7.2 | 4.9 | | 1.5 | 1.0 |
| FilteredQuery | 8.9 | 7.5 | 🟢 **6.6** | 9.7 | 9.3 | 11.9 | | 3.8 | – |
| Include100 | 254 | 221 | 🟢 **198** | 361 | 277 | 335 | | 257 | 264 |
| Insert | 🟢 **1.8** | – | – | 7.1 | 6.8 | 3.7 | | 1.3 | – |
| UpdateOneColumn | 🟢 **2.3** | – | – | 5.6 | 5.0 | 3.1 | | 0.3 | – |
| LoadEditSave | 🟢 **5.1** | – | – | 11.2 | 11.2 | 10.7 | | 1.8 | – |
| OrderPage | 213 | 95.3 | 🟢 **89.3** | 213 | 95.9 | 193 | | 92.9 | – |
| Checkout | 38.7 | – | – | 56.5 | 🟢 **36.3** | 38.8 | | 8.2 | – |
| EditOrder | 🟢 **23.1** | – | – | 40.2 | 38.5 | 27.8 | | 7.1 | – |
| BestSellers | 13.7 | – | – | 12.9 | 8.3 | 🟢 **4.5** | | 2.1 | – |

Allocations per operation:

| | ant | ant<br><sub>NoTracking</sub> | ant<br><sub>NoTracking,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 6,809 | 6,792 | 🟢 **2,033** | 14,810 | 8,790 | 15,843 | | 7,772 | 4,010 |
| FindOne | 66 | 49 | 🟢 **28** | 89 | 41 | 126 | | 36 | 15 |
| FindVaried | 64 | 43 | 🟢 **22** | 88 | 61 | 125 | | 36 | 15 |
| FilteredQuery | 128 | 111 | 🟢 **54** | 219 | 124 | 305 | | 99 | – |
| Include100 | 3,157 | 3,135 | 🟢 **810** | 9,558 | 6,218 | 8,152 | | 4,063 | 2,332 |
| Insert | 🟢 **34** | – | – | 79 | 53 | 86 | | 22 | – |
| UpdateOneColumn | 25 | – | – | 61 | 🟢 **14** | 64 | | 8 | – |
| LoadEditSave | 108 | – | – | 146 | 🟢 **52** | 269 | | 44 | – |
| OrderPage | 3,561 | 2,312 | 🟢 **1,507** | 4,904 | 2,472 | 4,318 | | 2,228 | – |
| Checkout | 664 | – | – | 752 | 🟢 **317** | 846 | | 202 | – |
| EditOrder | 387 | – | – | 527 | 🟢 **258** | 685 | | 150 | – |
| BestSellers | 185 | – | – | 220 | 🟢 **108** | 187 | | 87 | – |

## Reading them

- Small queries cost about the same everywhere: a single statement is within 18% of Plain SQL on `database/sql`, mostly the round trip, apart from Bun's insert, update and `FindVaried`.
- On `Read1000` and `Include100`, each of ant's columns was faster than GORM, Bun and ent in all five runs. With tracking on and without `pgxext`, Bun, the next one, takes 13% and 19% longer.
- With `pgxext` imported, ant's reads skip most of `database/sql`. Untracked, 1000 rows take 19% less time than Plain SQL on `database/sql`, and `Include100` 13% less. Plain SQL on pgx is faster still: ant takes 19% longer for 1000 rows, 11% longer for `Include100` and 8% longer for `FindOne`. With tracking, `pgxext` takes `Read1000` to 1,023 µs and `Include100` to 857 µs.
- Without it, large `NoTracking` reads take 5 to 7% longer than Plain SQL on `database/sql`.
- Change tracking costs on large reads. ant keeps a copy of each loaded row to find changes, so 1000 rows take about 13% longer and 29% more memory than with `NoTracking`.
- `FindOne` reads the same key every time, which suits Bun: it puts values into the SQL text, so the statement is in pgx's cache only when the same values come again. `FindVaried` asks for a different key each time, as an application does, and there Bun takes three times as long.
- Bun's insert is slow for the same reason: pgx prepares every insert as a new statement, an extra round trip. `default_query_exec_mode=simple_protocol` in the DSN avoids it. ent's `UpdateOne` reads the row back in a transaction, so `LoadEditSave` sends four statements instead of two.
- Bun was the fastest on `OrderPage` in all five runs, as it counts and reads on two connections at once. On one connection ant does it with the time and the memory of Plain SQL, with `NoTracking`. ent takes 35% longer than that and GORM 44%.
- ent was the fastest on `Checkout` and `EditOrder` in all five runs, 5% and 4% ahead of ant. There the code of ant changes structs and calls `SaveChanges`, and the code of the others says what to write. With `pgxext`, which the tables show for `NoTracking` only, ant takes 1,315 µs for `Checkout` and 1,001 µs for `EditOrder`.
- `BestSellers` is one statement whose time PostgreSQL spends, so everyone is within 4%.
- With `NoTracking` where it applies, ant uses the least memory of the four libraries in ten of the twelve rows. Bun uses 6% less on `Checkout`, and ent a third of it on `BestSellers`. Bun allocates the least on updates and on the last three rows; with `pgxext`, ant allocates the least on every read of rows, and on inserts either way.
