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
- Every edit changes the row, so no library can skip a write that another one sends. The first results of v0.18.0 had that flaw: `EditOrder` set the same values for each library in turn, so the one that came second found many rows as it wanted them. The 1,001 µs given for ant with `pgxext` there was wrong because of it. They also measured ant without `pgxext` in a process of its own. Both are fixed here, so don't compare the two.
- Tests check that all libraries return the same rows and leave the same ones, that every run starts the same, and that `pgxext` is used only where the column says so.
- GORM runs with `SkipDefaultTransaction`, as its performance guide advises, so its writes take no transaction of their own. By default each of them would send a `BEGIN` and a `COMMIT` as well. The other libraries keep their defaults here.
- Commits don't wait for the disk (`synchronous_commit=off`). On the machine of the earlier results that wait was up to 9 ms and varied by ±90%, which hid the libraries completely.

## Results

Five runs from 2026-12-31, with the code of ant v0.18.1, Go 1.27.5 and PostgreSQL 17.12. Each ran on its own GitHub Actions runner with 4 CPUs: two on an AMD EPYC 7763, two on an Intel Xeon Platinum 8573C and one on a Xeon 6975P-C. The raw output is in [results](results). Earlier results are in this file's history. They come from other machines, so don't compare them with these.

A run has 10 rounds, one after the other, and a round repeats each operation for a second. A number in the tables is the average of the 10 rounds, averaged over the five runs. The round trip to the database is in every number. Within a run, rounds stayed within ±25% of the median. The slowest runner took 1.8 times as long as the fastest, so compare within a row.

🟢 marks the lowest number in each row. Libraries with the same number share it, and ant's three columns count as one library. A gap of a few percent can turn around from one run to the next: on `UpdateOneColumn`, `OrderListVaried` and `BestSellers` no library was ahead in all five. Plain SQL is the baseline and doesn't compete. On pgx it was measured for four reads.

Time per operation, in µs:

| | ant<br><sub>tracking,<br>SaveChanges</sub> | ant<br><sub>plain</sub> | ant<br><sub>plain,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 1,400 | 1,253 | 🟢 **917** | 2,290 | 1,558 | 1,587 | | 1,160 | 766 |
| FindOne | 150 | 139 | 🟢 **134** | 152 | 136 | 147 | | 130 | 126 |
| FindVaried | 149 | 141 | 🟢 **135** | 152 | 415 | 148 | | 131 | 127 |
| FilteredQuery | 270 | 258 | 🟢 **247** | 278 | 253 | 270 | | 244 | – |
| Include100 | 1,077 | 1,009 | 🟢 **822** | 1,850 | 1,268 | 1,332 | | 956 | 728 |
| Insert | 168 | 153 | 🟢 **150** | 164 | 425 | 153 | | 141 | – |
| UpdateOneColumn | – | 🟢 **149** | 150 | 158 | 175 | 🟢 **149** | | 136 | – |
| LoadEditSave | 314 | 296 | 🟢 **292** | 320 | 328 | 681 | | 271 | – |
| InsertMany | 1,322 | 1,071 | 839 | 765 | 🟢 **584** | 889 | | 446 | – |
| UpsertMany | – | 🟢 **1,009** | 1,009 | 1,111 | 1,748 | 1,246 | | 863 | – |
| Reprice | 1,562 | 948 | 🟢 **928** | 1,617 | 1,859 | 1,693 | | 824 | – |
| OrderList | – | 529 | 524 | 541 | 🟢 **319** | 650 | | 444 | – |
| OrderListVaried | – | 529 | 🟢 **525** | 545 | 773 | 667 | | 475 | – |
| OrderPage¹ | 1,774 | 1,481 | 1,418 | 2,152 | 🟢 **1,183** | 2,015 | | 1,313 | – |
| OrderPageBusy¹ | 797 | 648 | 🟢 **606** | 934 | 642 | 846 | | 594 | – |
| Checkout | 1,448 | 1,371 | 🟢 **1,322** | 2,049 | 2,538 | 1,385 | | 1,210 | – |
| EditOrder | 1,299 | 1,265 | 🟢 **1,237** | 1,334 | 2,171 | 1,260 | | 1,134 | – |
| BestSellers | – | 1,824 | 1,823 | 1,830 | 🟢 **1,774** | 1,778 | | 1,755 | – |

Memory per operation, in KiB:

| | ant<br><sub>tracking,<br>SaveChanges</sub> | ant<br><sub>plain</sub> | ant<br><sub>plain,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 356 | 275 | 🟢 **233** | 391 | 295 | 589 | | 257 | 282 |
| FindOne | 3.6 | 2.4 | 🟢 **2.2** | 5.7 | 6.3 | 4.9 | | 1.5 | 0.9 |
| FindVaried | 3.6 | 2.4 | 🟢 **2.2** | 5.7 | 7.2 | 4.9 | | 1.5 | 0.9 |
| FilteredQuery | 8.9 | 7.5 | 🟢 **6.6** | 9.7 | 9.2 | 11.9 | | 3.8 | – |
| Include100 | 254 | 221 | 🟢 **204** | 361 | 277 | 335 | | 257 | 264 |
| Insert | 4.2 | 1.8 | 🟢 **1.6** | 7.1 | 6.8 | 3.7 | | 1.3 | – |
| UpdateOneColumn | – | 2.3 | 🟢 **2.3** | 5.6 | 5.0 | 3.1 | | 0.3 | – |
| LoadEditSave | 5.1 | 4.8 | 🟢 **4.5** | 11.2 | 11.2 | 10.7 | | 1.8 | – |
| InsertMany | 303 | 203 | 168 | 209 | 🟢 **54.6** | 339 | | 44.2 | – |
| UpsertMany | – | 204 | 204 | 220 | 🟢 **81.2** | 387 | | 122 | – |
| Reprice | 239 | 106 | 🟢 **105** | 325 | 130 | 491 | | 59.7 | – |
| OrderList | – | 14.6 | 14.5 | 15.6 | 🟢 **12.3** | 33.2 | | 5.2 | – |
| OrderListVaried | – | 15.1 | 14.9 | 15.8 | 🟢 **13.2** | 33.7 | | 5.2 | – |
| OrderPage¹ | 213 | 94.5 | 🟢 **90.8** | 213 | 95.7 | 193 | | 92.9 | – |
| OrderPageBusy¹ | 212 | 94.6 | 🟢 **87.4** | 213 | 95.9 | 194 | | 93.2 | – |
| Checkout | 38.6 | 21.9 | 🟢 **18.7** | 56.4 | 36.2 | 39.1 | | 8.2 | – |
| EditOrder | 23.1 | 20.1 | 🟢 **18.7** | 40.1 | 38.5 | 27.9 | | 7.1 | – |
| BestSellers | – | 13.7 | 13.6 | 13.0 | 8.3 | 🟢 **4.5** | | 2.1 | – |

Allocations per operation:

| | ant<br><sub>tracking,<br>SaveChanges</sub> | ant<br><sub>plain</sub> | ant<br><sub>plain,<br>pgxext</sub> | GORM | Bun | ent | | Plain SQL<br><sub>database/sql</sub> | Plain SQL<br><sub>pgx</sub> |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | - | ---: | ---: |
| Read1000 | 6,809 | 6,792 | 🟢 **2,035** | 14,809 | 8,790 | 15,843 | | 7,772 | 4,010 |
| FindOne | 66 | 44 | 🟢 **23** | 89 | 41 | 126 | | 36 | 15 |
| FindVaried | 64 | 43 | 🟢 **22** | 88 | 62 | 125 | | 36 | 15 |
| FilteredQuery | 128 | 111 | 🟢 **54** | 219 | 124 | 305 | | 99 | – |
| Include100 | 3,157 | 3,135 | 🟢 **811** | 9,558 | 6,218 | 8,152 | | 4,063 | 2,332 |
| Insert | 76 | 35 | 🟢 **31** | 79 | 54 | 86 | | 23 | – |
| UpdateOneColumn | – | 25 | 25 | 61 | 🟢 **14** | 64 | | 8 | – |
| LoadEditSave | 108 | 69 | 🟢 **48** | 146 | 52 | 269 | | 44 | – |
| InsertMany | 2,674 | 1,006 | 910 | 2,289 | 🟢 **735** | 4,688 | | 537 | – |
| UpsertMany | – | 1,122 | 1,122 | 2,193 | 🟢 **833** | 4,843 | | 1,176 | – |
| Reprice | 3,197 | 1,584 | 🟢 **1,191** | 3,983 | 1,659 | 6,907 | | 1,512 | – |
| OrderList | – | 213 | 204 | 345 | 🟢 **169** | 650 | | 145 | – |
| OrderListVaried | – | 217 | 208 | 352 | 🟢 **188** | 662 | | 146 | – |
| OrderPage¹ | 3,561 | 2,302 | 🟢 **1,499** | 4,903 | 2,471 | 4,318 | | 2,228 | – |
| OrderPageBusy¹ | 3,568 | 2,311 | 🟢 **1,506** | 4,916 | 2,480 | 4,332 | | 2,237 | – |
| Checkout | 664 | 353 | 🟢 **269** | 751 | 322 | 847 | | 202 | – |
| EditOrder | 392 | 306 | 🟢 **229** | 528 | 263 | 688 | | 151 | – |
| BestSellers | – | 185 | 179 | 220 | 🟢 **108** | 187 | | 87 | – |

¹ Bun reads the page and counts the orders at the same time, on two connections. The others use one. See below.

## Reading them

Compare ant's plain column with the other libraries unless it says otherwise.

- Small queries cost about the same everywhere: a single statement is within 19% of Plain SQL on `database/sql`, mostly the round trip, apart from Bun's insert, update and `FindVaried`.
- On `Read1000` and `Include100`, each of ant's columns was faster than GORM, Bun and ent in all five runs. With tracking on and without `pgxext`, Bun, the next one, takes 11% and 18% longer.
- With `pgxext` imported, ant's reads skip most of `database/sql`. 1000 rows take 21% less time than Plain SQL on `database/sql`, and `Include100` 14% less. Plain SQL on pgx is faster still: ant takes 20% longer for 1000 rows, 13% longer for `Include100` and 6% longer for `FindOne`. With tracking, `pgxext` takes `Read1000` to 1,075 µs and `Include100` to 894 µs.
- Without it, large reads take 6 to 8% longer than Plain SQL on `database/sql`.
- Change tracking costs on large reads. ant keeps a copy of each loaded row to find changes, so 1000 rows take about 12% longer and 29% more memory than with `NoTracking`.
- Bun puts values into the SQL text, so it gains when the same values come again, and loses when they don't. `FindOne` asks for the same key every time and `OrderList` has four filters that take turns: there Bun is close to the front, or wins by far. `FindVaried` and `OrderListVaried` send other values each time, as most applications do, and Bun takes three times as long as ant for the first and 46% longer for the second.
- Bun's insert of one row is slow for the same reason: pgx prepares every insert as a new statement, an extra round trip. `default_query_exec_mode=simple_protocol` in the DSN avoids it. ent's `UpdateOne` reads the row back in a transaction, so `LoadEditSave` sends four statements instead of two.
- **`InsertMany` is where ant is slowest.** Bun takes 45% less time, GORM 29% and ent 17%. ant opens a transaction around the insert, since the database makes the keys and ant checks that one came back for each row. So it sends a `BEGIN` and a `COMMIT` that the other three don't. With `pgxext` the `BEGIN` goes along with the insert, and ant is ahead of ent: GORM takes 9% less time, and Bun 30%. For many rows `pgxext.Copy` is the fast way in, if their keys need not come back.
- `UpsertMany` brings its own keys, so nothing has to be checked after it, and ant sends the one statement without a transaction, as the others do. GORM takes 10% longer and ent 23%. In v0.18.0 ant had a transaction here too, and GORM was ahead.
- `Reprice` gains the most: ant finds which of the 100 rows changed, or is told, and writes them in one `UPDATE`. GORM, the next one, takes 71% longer than plain ant, and 4% longer than `SaveChanges`.
- Bun was the fastest on `OrderPage` in all five runs, as it counts and reads on two connections at once. Held to one connection, it took as long as ant (measured apart from this, on one machine). `OrderPageBusy` has more requests than connections, and there the lead is gone: Bun is 1% ahead of plain ant, and ant with `pgxext` 6% ahead of Bun. GORM and ent take 45% and 36% longer than ant for one page.
- ant and ent are close on `Checkout` and `EditOrder`. Plain ant was 1% ahead of ent on the first and level on the second, and with `pgxext` ahead on both in all five runs, by 5% and 2%. `SaveChanges` takes 5% longer than ent for the checkout and 3% longer for the edit: it finds what changed by itself.
- `BestSellers` is one statement whose time PostgreSQL spends, so everyone is within 3%.
- ant uses the least memory of the four libraries in 13 of the 18 rows. Bun needs less on `InsertMany`, `UpsertMany` and the two lists, and ent a third of it on `BestSellers`. With `pgxext`, ant allocates the least in 12 rows, and Bun in the other six.
