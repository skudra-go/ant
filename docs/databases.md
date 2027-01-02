# Databases

ant runs on five databases. PostgreSQL has everything. The others run queries, writes, relations, change tracking, transactions and migrations, and lack some of PostgreSQL's features, which the table and the sections below list.

| | PostgreSQL | MySQL | MariaDB | SQLite | SQL Server |
| --- | --- | --- | --- | --- | --- |
| Tested on | 15 to 18 | 8.4 | 11.8 | modernc 1.64 | 2022 |
| Dialect | `postgres.Dialect` | `mysql.Dialect` | `mysql.MariaDB` | `sqlite.Dialect` | `sqlserver.Dialect` |
| Driver name | `pgx` | `mysql` | `mysql` | `sqlite` | `sqlserver` |
| Queries, relations, tracking, transactions | Yes | Yes | Yes | Yes | Yes |
| Migrations, `EnsureCreated`, `SchemaOf` | Yes | Yes | Yes | Yes | Yes |
| A migration that changes tables runs in a transaction | Yes | No | No | Yes | Yes |
| `migrate script` that runs each migration once | Yes | No | No | No | Yes |
| Feature suite (`tests/features`) | Yes | Yes | Yes | Yes | Yes |
| Conformance suite (`tests/conformance`) | Yes | Yes | Yes | Yes | Yes |
| Concurrency suite (`tests/concurrency`) | Yes | Yes | Yes | Yes | Yes |
| Upsert | Yes | Yes | Yes | Yes | No |
| `MERGE` | Yes | No | No | No | Yes |
| Row locks | Yes | Yes | `ForUpdate`, `ForShare` (as `LOCK IN SHARE MODE`), `NoWait`, `SkipLocked` (InnoDB, 10.6+) | Held by the transaction with `_txlock=immediate` | No |
| `FULL JOIN` | Yes | No | No | Yes | Yes |
| Lateral joins | Yes | Yes | No | No | No |
| `UpdateReturning` | Yes | No | No | Yes | Yes |
| `DeleteReturning` | Yes | No | Yes | Yes | Yes |
| `WithTxSetting`, for row-level security | Yes | No | No | No | No |
| `Today` | Yes | Yes | Yes | No | No |
| `DatePart` | Yes | No | No | No | No |
| `WITH` in a subquery, as in `Update` or `Delete` after `FromCTE` or `Recursive` | Yes | Yes | Yes | Yes | No |
| `ILike`, `FILTER`, `NULLS FIRST` | Native | Emulated | Emulated | `ILike` emulated | Emulated |
| `Explain` | `EXPLAIN` | `EXPLAIN FORMAT=TREE`, from 8.0.16 | `EXPLAIN FORMAT=JSON`, from 10.1.2 | `EXPLAIN QUERY PLAN` details | No |
| `Truncate` | `TRUNCATE TABLE` | `TRUNCATE TABLE` | `TRUNCATE TABLE` | `DELETE FROM` | `TRUNCATE TABLE` |

Every database runs the feature suite and the conformance suite. A feature test skips a database only for a gap this page records, and its skip message names it.

## When something is missing

ant refuses before sending the SQL, so the error says what is wrong:

```go
_, err := ant.Merge(&db.Stock, source, on).WhenMatched(set).Exec(ctx)
errors.Is(err, ant.ErrUnsupported) // true on MySQL
// ant: not supported by this database: MERGE on mysql
```

To check first, ask the dialect:

```go
if dialect.Supports(db.Dialect(), dialect.Merge) {
    // ...
}
```

Error helpers mean the same everywhere. `ant.IsUniqueViolation` works on all five, and each dialect translates its own error numbers.

## What differs

**Generated keys.** MySQL has no `RETURNING`, so a key comes from `LastInsertId`, and other database-filled columns are read back with a second query. `InsertMany`, and `SaveChanges` with several new rows of a model, still write them in batches there. InnoDB gives the rows of one `INSERT` consecutive keys, `@@auto_increment_increment` apart, and `LastInsertId` is the first of them. ant reads that step once per call, on the connection that inserts, and only for five rows or more, as the question takes about as long as three inserts. Rows go in one at a time where the keys may be others: a table with a `BEFORE INSERT` trigger, which can set the key, an engine other than InnoDB, a view and a temporary table. MySQL shows a trigger only to a user with the `TRIGGER` privilege on the table, so with a trigger that sets the key, give the user that privilege, or use `BatchSize(1)`. That query finds the row by its key, so a model with no key keeps the zero values it was given in its database-filled columns there, and a key the database fills other than through `AUTO_INCREMENT` (a `Default` on the key) is refused with `ErrUnsupported`. SQL Server refuses a value for an `IDENTITY` key unless `IDENTITY_INSERT` is on, so there an insert of a row whose generated key is already set fails with error 544; `anttest.Load` turns it on for fixture rows (decision 188). The other databases take the value.

**Defaults in `InsertMany` on SQLite.** SQLite has no `DEFAULT` keyword inside a `VALUES` row, so a statement leaves a defaulted column out instead. Rows that set it and rows that don't go in separate statements, in one transaction.

**`ON DUPLICATE KEY` on MySQL and MariaDB.** It has no target: any unique key triggers it, not only the columns you name. If a different key is the one that collides, `Upsert` cannot find the row by your columns, and reports that it wrote nothing. Name the only unique key that can collide. It also takes no `WHERE`, so the update checks the model's filters, and the version of a copy that carries one, in each assignment, which keeps the stored value unless they hold for the row as it was. A copy that is out of date changes nothing and gets `ErrConcurrency`. When the update writes two or more of the columns those checks read, or a filter holds raw SQL or a subquery, the statement keeps the answer in the user variable `@ant_guard`. A proxy may then keep the session on one connection, and one that refuses user variables refuses the upsert. This reads the affected-row count, so leave the driver's `clientFoundRows` off, as it is by default. `InsertFrom` with `WithConflict` reads its rows from a derived table there, with columns renamed, since the update would take a column of the `SELECT` named as the table's for the table's own.

**Affected rows on MySQL and MariaDB.** The driver counts the rows an `UPDATE` changed, not the rows it matched, so a write that matches a row and leaves every value as it was counts zero. `SaveChanges`, and `Update` of an entity, read that count, and tell the two apart by asking whether the row is still there under the same conditions the write carried: a row still there saves successfully, so a put whose body equals the row is not a conflict. A bulk `Update`, and `UpdateMany`, return the count as the database gives it, so their `n` is the rows they changed rather than the rows they matched there: `if n == 0 { not found }` is wrong on these two, and `n` can be smaller than the number of rows the condition selected. Both follow the driver's count, so `clientFoundRows` would change the second and break the first, as the upsert above explains. `InsertMany` with `WithConflict` returns the driver's count too, in which an updated row counts two and an inserted one one: two rows updated and one inserted return 5.

**String escapes in raw SQL.** When `ant.Raw` and `SQLCond` scan raw SQL for `?` marks and `@name` arguments, a backslash escapes the next character in the string forms each database treats that way: MySQL and MariaDB in any `'...'` or `"..."` string, and PostgreSQL only inside `E'...'` or `e'...'`. SQLite and SQL Server use the doubled quote only. MySQL and MariaDB are read with the default `sql_mode`; under `NO_BACKSLASH_ESCAPES` a backslash is an ordinary character, and `SELECT 'C:\', @a` bound before and now fails with `does not use argument "a"`. That is a documented limit.

Names, comments and strings are left alone as each database writes them: a name in backticks on MySQL, MariaDB and SQLite, one in brackets on SQL Server and SQLite, a comment inside a comment on PostgreSQL and SQL Server, a `#` comment on MySQL and MariaDB, where `--` starts one only with a space after it, and `$tag$...$tag$` on PostgreSQL. `@@ROWCOUNT` and the like, and PostgreSQL's `@@`, are not arguments.

**Writes that read what they change.** The values and conditions of a bulk `Update` or `Delete` read the rows as they were before it, on every database. MySQL and MariaDB run `SET` from left to right, and they and SQLite can show a subquery the rows changed so far, so ant writes such a statement another way there: a value goes before the assignment of a column it reads, and where that is not enough, MySQL and MariaDB join the table to the keys and values worked out first. In an upsert that is not possible, so two columns that trade places in its `Set` return `ErrUnsupported` on those two. MySQL refuses an upsert's `Set` that reads its own table (error 1093), even through a derived table, so there ant writes the rows as `INSERT ... SELECT`, which MySQL allows. A `SELECT` has no `DEFAULT`, so `InsertMany` with such a `Set` and a column left to its default is refused with `ErrUnsupported`.

**`OUTPUT` on SQL Server.** SQL Server refuses it on a table with triggers, so a model that needs a key back cannot be inserted into one.

**Upserts on SQL Server.** There is no `ON CONFLICT`, so `Upsert`, and `InsertMany` and `InsertFrom` with `WithConflict`, return `ErrUnsupported`. Use `ant.Merge`, which ant writes with `WITH (HOLDLOCK)` there: without it, two `MERGE`s at once can both find no row, and both insert it.

**`MERGE` at once on PostgreSQL.** PostgreSQL's own documentation says a `MERGE` that inserts a row another one inserted meanwhile fails with a unique violation, which the application retries. `Upsert` has no such failure there.

**Retries.** `ant.IsRetryable`, and so `ant.Attempts`, take deadlocks and serialization failures on every database: `40001` and `40P01` on PostgreSQL, deadlocks on MySQL and MariaDB, error 1020 on MariaDB, which from 11.6 rolls a transaction back when a row it reads changed since its snapshot, deadlocks on SQL Server, and a busy database on SQLite.

**A context that ends during a statement, on MySQL and MariaDB.** On PostgreSQL, SQL Server and SQLite the driver stops the statement. go-sql-driver only closes the connection, and the server finishes what it was doing. A slow `SELECT` keeps running there, unless the DSN sets a limit: `max_execution_time=1000` on MySQL, which covers `SELECT` alone, or `max_statement_time=1` on MariaDB, which covers every statement. A write that is one statement outside a transaction, such as a bulk `Update` or a `SaveChanges` with one changed row, can still commit after ant returned the error. In a `Tx` the server rolls it back, since no `COMMIT` follows. `ant.WithRollbackOnCancel()` on `Open` gives each such write a transaction of its own, for two more round trips ([decision 287](decisions/287-a-canceled-write-is-rolled-back-on-request.md)). Its limits:

- The context cannot interrupt `BEGIN` or `COMMIT` once underway. Set `readTimeout` and `writeTimeout` in the DSN to bound the wait for the network.
- Once `COMMIT` is sent, the write may be stored even if the context ends, and if the connection fails then, the outcome is unknown.
- `Prune` commits each batch of 1,000 rows, so the batches before the canceled one stay deleted. Run it in a `Tx` and return its error to undo them all.

**A trigger that fails a statement and keeps its rows.** On SQL Server, a trigger that reports with `RAISERROR` and doesn't roll back leaves the rows in place, and on SQLite `RAISE(FAIL)` leaves those written before it. A write of several rows is in a transaction there, so ant rolls them back. A write that is one statement for one row, such as `Insert`, and a bulk `Update` or `Delete` are not, and what they wrote stays although ant returned the error. Use `THROW` or `RAISE(ABORT)` in the trigger, or write in a `Tx` ([decision 348](decisions/348-only-postgresql-writes-many-rows-with-no-transaction.md)).

**A raw transaction under `UseConn`, on MySQL and MariaDB.** `START TRANSACTION` commits the transaction already open on the connection, and ant cannot see one begun with raw SQL. A write that needs a transaction, as every write of one statement does with `ant.WithRollbackOnCancel()` and a context that can end, then commits the caller's earlier work. Begin a `*sql.Tx` and pass it to `ant.UseTx` instead.

**A nested read-only `Tx`.** A `Tx` inside another is a savepoint. On PostgreSQL `ant.ReadOnly()` holds there until the savepoint ends; MySQL, MariaDB, SQLite and SQL Server cannot make a transaction read-only once it has begun, so it returns `ant.ErrUnsupported`. `ant.Isolation` on a nested `Tx` is `ant.ErrNestedIsolation` everywhere.

**A read-only `Tx`.** `ant.ReadOnly()` on a transaction of its own makes PostgreSQL, MySQL and MariaDB refuse a write in it, which `KindOf` reports as `KindUnavailable`. SQLite's driver begins it as any other transaction, so a write in it goes through. SQL Server's driver refuses to begin it.

**A statement inside an `Each` loop in a transaction.** `Each` streams its rows on the transaction's one connection until the loop ends, and so on a context from `UseConn`. PostgreSQL, MySQL and MariaDB cannot run another statement there, and SQL Server waits for good once the rows pass the driver's buffer, so a statement in the loop returns `ant.ErrQueryInEach` on those four. SQLite runs it, and reads every row. Collect what the loop needs and act after it, or read the rows with `All` or `Chunk`.

**`FirstOrCreate` in a transaction.** When another writer inserted the row first, it is read `FOR UPDATE`, so changing it next takes no further lock. On MySQL and MariaDB the insert that lost already holds a shared lock on that row, so the row is read with a shared lock there, which every loser can take at once ([decision 259](decisions/259-firstorcreate-shares-the-lock-innodb-already-took.md)). Two of them that then both change the row deadlock, and MariaDB's snapshot isolation refuses every loser the row, as it is newer than the snapshot (error 1020). Both errors are retryable, so run such a transaction with `ant.Attempts`.

**Row locks.** `ForUpdate` and `ForShare` lock the rows a query returns. SQLite has no row locks, and refuses them with `ErrUnsupported`, except in a writable transaction from a context `Open` made with `_txlock=immediate` or `exclusive`: that transaction holds the database's write lock from its first statement, so the lock is left out of the SQL. A read-only transaction begins with a plain `BEGIN`, and ant cannot read the DSN of a pool given to `Wrap` or a transaction given to `UseTx`, so those still refuse. `Count`, `Exists`, the aggregates, and the total of `Page` read no rows to lock, and PostgreSQL refuses a lock on them, so they run without it on every database. With `IncludeJoined` the lock is on the query's own table (`FOR UPDATE OF`), since PostgreSQL refuses to lock the nullable side of a left join. MariaDB has no `OF` and locks the related rows as well. A lock on `Recursive`, `FromCTE`, `Values` or a set operation would hold nothing on any database, so it is `ErrUnsupported`, and so is one on the query that `Recursive` starts from, or on the first side of a set operation unless that side has a limit. PostgreSQL carries a lock on `From(q)` into the tables `q` reads; MySQL and MariaDB do not, so it is refused there, and so is a lock on a `RIGHT` or `FULL` join where either model has a filter, such as a soft delete. `From(q.ForUpdate())`, `FromCTE("free", q.ForUpdate())` and a locked query in `InSub` lock on all three ([decision 356](decisions/356-a-row-lock-that-would-hold-nothing-is-refused.md)).

**Writers at once on SQLite.** SQLite has one writer at a time. A second connection that writes fails at once with "database is locked" unless the DSN makes it wait, and a transaction that reads and then writes can fail even then, unless it takes the write lock when it begins: use `_pragma=busy_timeout(5000)&_txlock=immediate`. `PRAGMA journal_mode=WAL` lets readers go on while one writes; it stays with the file, so run it once rather than in the DSN, where every new connection would need the write lock to set it.

**`Truncate` on SQLite.** SQLite has no `TRUNCATE TABLE`, so `Truncate` runs `DELETE FROM`. Unlike PostgreSQL, MySQL, MariaDB and SQL Server, where `Truncate` refuses a table another table refers to, SQLite quietly cascades or nulls child rows when the foreign key carries `ON DELETE CASCADE` or `SET NULL`. `AUTOINCREMENT` counters are not reset on SQLite (same as sequences on PostgreSQL, unlike MySQL and SQL Server).

**Paging on SQL Server.** `OFFSET ... FETCH` needs an `ORDER BY`, so ant adds a meaningless one if the query has none, or `ORDER BY 1` after `Distinct`, which takes only items of the select list. SQL Server refuses a `Limit` of zero.

**Ordering on SQL Server.** SQL Server refuses an `ORDER BY` in a subquery, derived table or CTE without `OFFSET` (error 1033). There it cannot change which rows the nested query yields, so ant leaves it out of `Exists`, `InSub`, `SubOf`, `From`, `FromCTE`, `JoinSub` and the other nested queries, and keeps it when the nested query has a `Limit` or an `Offset`. `NULLS FIRST` and `NULLS LAST` are a `CASE` before the value on MySQL, MariaDB and SQL Server, written only when the order moves NULLs from where these databases put them, below every value. Under `Distinct` that `CASE` is outside the select list, which SQL Server refuses, so there `Asc().NullsLast()` and `Desc().NullsFirst()` return `ErrUnsupported`.

**Averages on SQL Server.** `AVG` there returns its argument's type, so the average of an integer column would lose its fraction. ant writes `AVG(CAST(x AS FLOAT))`, and `Avg`, `AvgOf`, and `AvgRelated` give the same number on every database.

**Integer arithmetic.** `Div` on an integer `Expr` cuts the fraction off, toward zero, on every database, as Go's `/` does. MySQL and MariaDB write it `DIV`, because their `/` divides exactly. PostgreSQL writes it `div(a, b)`, because the sum of a `bigint` is a `numeric` there, which `/` divides exactly. MySQL types a bare `?` beside a `DECIMAL`, such as a sum, as `DECIMAL(65,30)`, so a value bound in integer arithmetic is written `CAST(? AS SIGNED)` there. A float or decimal `Expr` keeps `/` (decision 190). SQLite keeps a whole decimal as an integer and divides two integers as integers, so there the left side of such a division is written `CAST(... AS REAL)`. An integer column of SQLite would also keep a fraction written to it, which then fails to read into an integer field, so where `SetExpr` or `InsertFrom` computes one with a float or a decimal, as `votes.DivExpr(amount)` does, a value that comes out as a float is written `CAST(ROUND(...) AS INTEGER)` there. One that comes out as an integer is left as it is, since `ROUND` would take the last digits of a count past 2^53. A half rounds away from zero, as `numeric` and `DECIMAL` do on PostgreSQL, MySQL and MariaDB. SQL Server cuts the fraction off.

**Grouping by an expression that binds values.** When a query is grouped by an expression such as `Coalesce(&Region, "none")` and also selects, filters or orders by it, each copy binding its value apart would make it a different expression to the database. PostgreSQL and SQL Server repeat the same numbered placeholders in every copy. MySQL and MariaDB have only `?`, so there `GROUP BY` names the selected copy by its position, and `HAVING` and `ORDER BY` name it by its alias. SQLite matches the copies by itself. An expression grouped by but not selected has no copy to name, so on MySQL and MariaDB `Having` on it fails, and on MySQL `Order` does too. Select it as well (decision 189).

**`Recursive` on SQL Server.** A recursive `WITH` there has no `RECURSIVE` and joins its parts only with `UNION ALL`, which keeps a row each time it is reached and never ends a cycle. So each row carries the path of keys that reached it, a row already on its path is not followed again, and the query reads one row per key, as `UNION` gives elsewhere. The path also lets ant lift SQL Server's limit of 100 levels, with `OPTION (MAXRECURSION 0)`. `Count` and `Exists` put the `WITH` at the start of their statement, the only place SQL Server takes one.

**Long `In` lists.** A list of more values than the database takes parameters in one statement goes on PostgreSQL as one array, `= ANY($1)`, when its values are plain and of one type. Elsewhere, and for a list of secrets or of mixed types, the driver refuses it, at 65535 on MySQL and MariaDB, 32766 on SQLite, and about 2100 on SQL Server: use `InSub`, or split the list.

**Values the drivers cannot take.** These are limits of `database/sql` or of a driver, which ant does not work around:

- Only pgx converts a slice, a map or a plain struct: a `[]string` to `text[]`, a map or a struct to `jsonb`. The MySQL, SQLite and SQL Server drivers take only what `database/sql` converts, so on those four `Open` refuses such a field, naming it, unless its type has a `driver.Valuer` and an `sql.Scanner`. `ant.JSON[T]` stores one as JSON on every database. A field that is only read, such as a `readonly` `map[string]any` from a JSON column, needs only to be read, which ant does (decision 152).

- When pgx runs in `exec` or `simple_protocol` mode, it has no statement description to tell it the type of each parameter. For writes to a model, ant supplies a map with string keys as JSON for a `json` or `jsonb` column and a slice of `github.com/google/uuid.UUID` as an array of strings for a `uuid[]` column. A map stored as another type, such as `hstore`, keeps its own encoding. Raw SQL arguments have no field to supply this information.

- SQLite has no decimal type. A `decimal.Decimal` in a `NUMERIC` column with a fraction is stored as a `REAL`, which keeps 15 significant digits: one with more is refused with a `*dialect.RangeError` (`KindInvalid`) rather than stored rounded (decision 235). `SumOf` and `Sum` add floats there, too: 1.10 + 2.20 reads back as 3.3000000000000003. The other four databases add decimals exactly. On SQLite, keep money in integer cents, or in a `TEXT` column summed in Go: a `TEXT` column compares as text, so a filter or `HAVING` on it orders lexically, with `"9"` past `"10"`. A `decimal.Decimal` argument compared with an expression, as in `HAVING` on a `Sum`, is written `CAST(? AS NUMERIC)`, because the driver binds the decimal's string `Value` as TEXT and an expression's result has no affinity to convert it (#384).
- The drivers of all five databases send a `decimal.Decimal` as text, which a database reads as a number beside a column and nowhere else. So a decimal in `Coalesce` or in a result of `Case` is cast: to `numeric` on PostgreSQL, where every result of the `Case` is a value, and on SQLite, and to `decimal(65,30)` on MySQL and MariaDB and `decimal(38,18)` on SQL Server, as in the rows of `Values`. MariaDB also reads the text as a float in `+`, `-` and `*`, which keeps 15 digits, so there a decimal in `Inc`, `Plus` and the like is cast too. It isn't in a division, which keeps more digits as a float (decision 369).
- A `float32` is a `FLOAT` on MySQL and MariaDB, which the driver reads as text in a query with no arguments, with 6 significant digits: `math.MaxFloat32` reads back as `3.40282e+38`. A query with arguments reads it exactly. Keep a value that needs more digits in a `float64`.
- A `uint64` above `math.MaxInt64` is refused by the SQLite and SQL Server drivers, through `database/sql`: `uint64 values with high bit set are not supported`. pgx and the MySQL driver take one, into PostgreSQL's `numeric(20,0)`, which ant makes for a `uint64`, and MySQL's `BIGINT UNSIGNED`. A `uint` above it is refused there too, not stored as a negative number. A key the database generates stays a signed `bigint` on every database, as an identity must be an integer there, so it holds no `uint64` above `math.MaxInt64`, and a foreign key takes the type of the key it refers to.
- SQL Server compares `varbinary` values without their trailing zero bytes, so `Eq` with an empty `[]byte` also matches one zero byte.
- On SQL Server a `json.RawMessage` binds as text, for the `nvarchar(max)` column ant gives it. In a `varbinary` column use a `[]byte`.
- A `secure.Exact`, which rows are looked up by, is a `varchar(512)` on MySQL and MariaDB and an `nvarchar(512)` on SQL Server, as an index there needs a length, and `text` on PostgreSQL and SQLite. A value of up to about 340 bytes fits.
- `ant.JSON`, `secure.Value` and `secure.Exact` refuse text that is not valid UTF-8, as a text column does: `encoding/json` would store U+FFFD in its place.
- pgx writes a pointer to a nil `json.RawMessage` as the JSON `null`, not as `NULL`.
- pgx writes a 16-byte `net.IP` that holds an IPv4 address, as `net.ParseIP` returns, to an `inet` as `::ffff:10.0.0.1`, which `<<` against an IPv4 network does not match. Call `To4` on it, or use `netip.Addr`.

**Values ant converts.** `database/sql` cannot fill some types from what the drivers give, so ant reads them itself, wherever it scans a row:

- A `time.Duration`, `*time.Duration` or `sql.Null[time.Duration]` reads an integer as nanoseconds, and PostgreSQL's text for an `interval`, which pgx hands over, in each `IntervalStyle`. A year counts 365.25 days, a month left over 30 and a day 24 hours, as `EXTRACT(EPOCH FROM ...)` counts them. An infinite interval, or one past about 292 years, is an error. An interval keeps microseconds, so the nanoseconds below one are cut toward zero when pgx writes it.
- A `net.IP`, `*net.IP` or `sql.Null[net.IP]` reads bytes as they are, and the text of an `inet` or `cidr` as an address. One with a netmask, such as `10.0.0.1/24`, is an error: read it into a `netip.Prefix`.
- A `netip.Addr`, `netip.Prefix`, a pointer to one or an `sql.Null` of one binds as its text and reads back from it on MySQL, MariaDB, SQLite and SQL Server, where no driver converts it, as pgx does on PostgreSQL; the zero value is `NULL` on all five (decision 258).
- A named byte slice, such as `json.RawMessage`, a pointer to one or an `sql.Null` of one, reads text as its bytes, and `NULL` as nil, as a `[]byte` does.
- A `float64`, `*float64` or `sql.Null[float64]` reads an interval as its nanoseconds, so `Avg`, `AvgOf` and `AvgRelated` of a `time.Duration` give nanoseconds from an `interval` column, whose `AVG` is an interval, as they do from an integer one.
- A map with string keys reads JSON with `json.Number` for the numbers in its interfaces, as `ant.JSON` does, so a large integer keeps its digits.

**Times.** SQLite stores times as text, and SQL Server's `DATETIME2` has no zone, so ant binds UTC on both to keep one clock. It does so on PostgreSQL too, where a `timestamptz` keeps the instant whatever the zone, but a `timestamp` keeps only the clock it is given ([decision 303](decisions/303-postgresql-binds-times-in-utc-and-a-date-keeps-its-day.md)). That holds whatever holds the time: `*time.Time`, `sql.NullTime`, an `sql.Null` of a time, a pointer to one, or an interface holding one, types built on them such as `ant.DeletedAt`, and arguments of raw queries, each element of an `IN` list and of a PostgreSQL array included. A column whose model declares it `date`, or `date[]` on PostgreSQL, takes the day the time shows in its own zone on every database, so a local midnight is that day and not the one before, and a condition or a key with any time of that day finds it ([decision 304](decisions/304-a-date-is-the-day-a-time-shows-on-every-database.md)). ant does not know the type of a raw query's argument, so give a `date` column there a time in UTC, or text such as `2026-01-02`. A `driver.Valuer` of your own is passed as it is, so have it give a time in UTC. MySQL's driver does the same. The zero time is stored and read back as such on every database; on MySQL it is bound as `0001-01-01 00:00:00`, since the server refuses the `0000-00-00` its driver writes ([decision 260](decisions/260-mysql-stores-the-zero-time-as-the-first-of-january-of-year-one.md)), and a `TIMESTAMP` column, which starts in 1970, takes neither. A time read back is held in UTC on every database, in each of those shapes, though pgx decodes `TIMESTAMPTZ` in the process's zone. SQLite stores a time as text: ant writes it as `2006-01-02 15:04:05.999999999+00:00`, which `date()`, `julianday()` and `strftime()` read (decision 235).

`Past` and `Future` use `UTC_TIMESTAMP(6)` on MySQL and MariaDB, and `SYSUTCDATETIME()` on SQL Server. SQLite binds one host UTC time per rendered statement in the layout of its stored timestamps. PostgreSQL keeps its transaction clock, in UTC for a column whose model declares it `timestamp`, which has no zone. `Today` compares with `UTC_DATE()` on MySQL and MariaDB, and with `CURRENT_DATE` on PostgreSQL, which puts both sides in the session's time zone, except for a column declared `timestamp`, where it is the UTC date too. A PostgreSQL `timestamp` column that the model does not declare is compared on the session's clock, since ant does not know its type. On MySQL and MariaDB all three need a column that reads as UTC. The times ant writes do. A time the server makes, with `DEFAULT CURRENT_TIMESTAMP` or `ON UPDATE CURRENT_TIMESTAMP`, is on the session's clock, and a `TIMESTAMP` column is read in the time zone of the session that reads it, so both need every session in UTC: `loc` does not set that, `time_zone=%27%2B00%3A00%27` in the DSN does. A `DATE` column holds a day with no time zone, and there `Today` means the UTC day. For the day where your users are, use `Eq` with a date you compute.

**Timestamp defaults on MySQL and MariaDB.** A `time.Time` column is `datetime(6)`. With `ant:"default=CURRENT_TIMESTAMP"`, ant writes `DEFAULT CURRENT_TIMESTAMP(6)` to match that precision. The same rule applies to a bare `NOW` and to `timestamp(n)` columns. An explicit precision in the default stays as written.

**Length.** `ant.Length` counts characters on every database: `LENGTH` on PostgreSQL and SQLite, `CHAR_LENGTH` on MySQL and MariaDB, whose `LENGTH` counts bytes, and `LEN` on SQL Server with each space replaced by another character, since `LEN` leaves out trailing spaces. A column the model declares with `.Fixed(n)` keeps the plain `LEN` there, so its padding is not counted. A `CHAR` or `NCHAR` column the model does not declare with `.Fixed(n)` counts its padding on SQL Server, so its `Length` is always the full width. SQL Server counts an emoji as two unless the column's collation is one for supplementary characters. `ant.Func[int]("LENGTH", ...)` is still the database's own function.

**Text comparison.** Each database compares text by the column's collation, and the defaults differ, so the same `Eq`, `Like` and unique index match different rows. Measured on each server's default, with `José` and `ant` stored:

| | `Eq(&Name, "jose")` finds `José` | `Eq(&Name, "ANT")` finds `ant` | `Like(&Name, "JOS%")` finds `José` | A unique `ant@x.io` refuses `ANT@x.io` |
|---|---|---|---|---|
| PostgreSQL | No | No | No | No |
| MySQL, `utf8mb4_0900_ai_ci` | Yes | Yes | Yes | Yes |
| MariaDB, `utf8mb4_uca1400_ai_ci` | Yes | Yes | Yes | Yes |
| SQLite, `BINARY` | No | No | Yes, ASCII letters only | No |
| SQL Server, `SQL_Latin1_General_CP1_CI_AS` | No | Yes | Yes | Yes |

`ILike` ignores case on every database: natively on PostgreSQL, and as `LOWER(column) LIKE LOWER(pattern)` on the others. SQLite's `LOWER` folds ASCII letters only, so there `ILike(&Name, "JOSÉ")` does not find `José`. Accents count on PostgreSQL, SQLite and SQL Server, and not under MySQL's and MariaDB's defaults. For the same rows everywhere, give the column the collation you mean in its DDL, or store a normalized copy, such as an email in lower case, and compare that. `Collate` sets one for a single comparison, by a name each database spells its own way. SQL Server takes the name bare, so there it must be letters, digits and underscores, such as `Latin1_General_BIN`.

`Include`, `IncludeOne` and `Load` give a related row to the parents whose text key the database matched it to, also where the keys differ in case or in trailing spaces, as a foreign key under these defaults allows. Keys that differ only in accents are still compared exactly, so under MySQL's and MariaDB's defaults a row whose key differs from its parent's that way is left out ([decision 307](decisions/307-include-attaches-what-the-database-matched-by-collation.md)).

**Updates in `SaveChanges`.** On PostgreSQL and SQLite, rows of one model whose same columns changed are written up to 200 at a time, as `UPDATE ... FROM` a list of values. On MySQL, MariaDB and SQL Server each changed row is a statement of its own.

**Parameters.** Limits differ: 65,535 on PostgreSQL and MySQL, 32,766 on SQLite, and about 2,100 on SQL Server, where ant stays at 2,000. `InsertMany`, `SaveChanges`, and `Include` split their work to fit. On PostgreSQL an `Include` binds its keys as one array. Your own `In` with a long list does not.

**JSON.** A probe into an `ant.JSON` column, as `&Users.Meta.V.Address.City`, and `ant.JSONText`, `JSONContains`, `JSONHasKey`, `JSONHas` and `JSONLength` work on all five databases, each in its own syntax (decisions 217 and 218): `->`/`->>` and jsonb operators on PostgreSQL, `JSON_EXTRACT`, `JSON_VALUE` and `JSON_CONTAINS` on MySQL (8.0.21 or later) and MariaDB, `json_extract`, `json_type` and `json_each` on SQLite, and `JSON_VALUE`, `JSON_QUERY` and `OPENJSON` on SQL Server. A missing key and a JSON null read as NULL everywhere. What still differs:

- PostgreSQL's conditions need a `jsonb` column, as `ant.JSON`'s is; reading values works on `json` too. On a `json` column, `JSONHas`, `JSONHasKey`, `JSONLength` and `JSONContains` fail with PostgreSQL's own error.
- `JSONContains` on MySQL and MariaDB uses `JSON_CONTAINS`, which also matches a scalar or an object inside a nested array, as `{"a":["x"]}` containing `{"a":"x"}`, and on MariaDB an array inside one, as `[1]` containing `[[1]]`; PostgreSQL's `@>`, and ant's spelled-out condition on SQLite and SQL Server, match a scalar in an array only at the path asked for. On SQLite and SQL Server it is one `EXISTS` per array element of the value, and a number compares as a float on SQL Server.
- A time inside a document compares in UTC: to the microsecond on PostgreSQL, MySQL and MariaDB, the millisecond on SQLite, and 100 ns on SQL Server. A time with nanoseconds the database drops matches nothing on PostgreSQL and SQL Server, which round the stored text, as a plain time column does.
- A `uint`, `uint64` or `uintptr` compares as `numeric` on PostgreSQL, `UNSIGNED` on MySQL and MariaDB and `decimal(20, 0)` on SQL Server. SQLite reads one past the largest int64 as a real: it compares by that value, and reading it into a `uint64` fails.
- A type that writes its own JSON, as a decimal or a uuid, is read as text: `Eq`, `Ne`, `In` and `Like` work, `Gt`, `Gte`, `Lt`, `Lte` and `Between` are refused with `ErrJSONPath`, and `OrderBy` orders it as text.
- A key that encoding/json escapes (`<`, `>`, `&`, U+2028, U+2029) or a control character (below U+0020, DEL), or one that starts with `-`, is refused with `ErrJSONPath` on every database, in a json tag and in `JSONText` and `JSONHasKey`: SQL Server and MariaDB do not find it.
- `After` cannot order by a probe into a document, and says so with `ErrJSONPath`; `Page` and `Chunk` can.
- A whole JSON column compares with `Eq`, `Ne` and `In` on every database: as a document on PostgreSQL and MySQL, where key order and spacing do not count, and as the text stored on the others.
- SQL Server's `JSON_VALUE` reads a string of at most 4000 characters, and a longer one as NULL.
- SQL Server's JSON functions fail on a document that is not an object or an array, such as the `null` an empty pointer, map or slice is stored as. ant reads a short one as NULL: `CASE WHEN DATALENGTH(column) > 8 OR ISJSON(column) = 1 THEN column END`. A computed column indexed for a JSON condition has to read it the same way. A longer string or number as the whole document still fails.
- Text inside a document compares case-sensitively on PostgreSQL, SQLite and MySQL (`utf8mb4_bin`), and by the connection's collation on MariaDB and the database's on SQL Server, which ignore case by default.
- `JSONText` of an object or an array gives its JSON text on PostgreSQL, MySQL, MariaDB and SQLite, and NULL on SQL Server, whose `JSON_VALUE` reads only scalars.
- A key path, never a value, is written into the statement, quoted, so an expression index on the same expression serves the query. On MySQL and MariaDB a path with a backslash or a double quote in a key is bound instead, since a literal there reads a backslash by `sql_mode`.

**Types.** `postgres.Array`, `postgres.JSONSet`, `postgres.Vector`, and the rest of `dialect/postgres` need PostgreSQL. A `postgres.Array` holds plain values, so reading an array with a NULL element is an error, not the text `NULL`, `false`, or zero. `Collate` quotes its name, which SQL Server does not accept.

**Column types.** On PostgreSQL, `EnsureCreated` and migrations give a type PostgreSQL has a column for that column: `time.Duration` is `interval`, `net.IP` and `netip.Addr` are `inet`, `netip.Prefix` is `cidr`, `json.RawMessage` and a map with string keys are `jsonb`, `github.com/shopspring/decimal`'s `Decimal` is `numeric`, and 16 bytes that `Value` gives as bytes, such as `ulid.ULID`, are `bytea`. A slice of a type that maps is an array of it, as `[]string` is `text[]`, unless the slice is a `Valuer` or a `Scanner`, which says itself how it is stored. `Enum` on such a slice makes the column an array of the enum. A `netip.Addr` or `netip.Prefix` column allows `NULL`, which pgx writes for the zero value. A `cidr` refuses a prefix with bits set past its mask: call `Masked` on it, or name the column `inet`.

Before ant mapped them, a `time.Duration` was `bigint` and a `net.IP` and a `json.RawMessage` were `bytea`. The next `diff` changes such a column, and converts its values as ant stored them: nanoseconds to an interval, the bytes of an address to `inet`, and JSON text to `jsonb`. To keep the column as it is, name its type, as `b.Column(&Hooks.Timeout).Type("bigint")`: the values read back from it as before.

## Migrations

`diff`, `up`, `drift`, `script`, `EnsureCreated` and `SchemaOf` work on every database. What one cannot do, `diff` refuses with `schema.ErrUnsupported` and the reason, when it writes the file, not when it runs. Decisions [195](decisions/195-migrations-run-on-every-database.md) to [199](decisions/199-sql-server-defaults-dependents-and-identity.md) give the reasons.

| | PostgreSQL | MySQL | MariaDB | SQLite | SQL Server |
| --- | --- | --- | --- | --- | --- |
| Enums | A type | `ENUM(...)` | `ENUM(...)` | Text and a `CHECK` | `nvarchar` and a `CHECK` |
| Sequences | Yes | No | No | No | Yes |
| Partial indexes | Yes | No | No | Yes | Yes |
| Expression indexes | Yes | Yes | No | Yes | No |
| `INCLUDE` columns | Yes | No | No | No | Yes |
| Comments | Yes | Yes | Yes | Ignored | `MS_Description` |
| Schemas | Yes | Yes | Yes | No | Yes |
| A column that gains or loses identity | Yes | Yes | Yes | Rebuilds the table | No |

**Waiting for a lock.** On PostgreSQL and SQL Server, a statement of a migration that runs in a transaction gives up on a lock after 5 seconds, and the migration rolls back. `migrate up --lock-timeout 1m` waits longer, and `0` has no limit; `ANT_LOCK_TIMEOUT` and `Config.LockTimeout` set the same. A migration with no transaction, which is every one that changes a table on MySQL and MariaDB, waits as long as the server lets it unless you set a limit, as giving up would leave it partway. SQLite waits for the `busy_timeout` of its DSN. On PostgreSQL, `diff` also warns about each change that keeps a table locked while it reads or writes all of it.

**MySQL and MariaDB** commit around every statement that changes a table, so no transaction can hold a migration that has one. `diff` writes such a file with `-- ant:no-transaction` and a comment that says so. If it fails partway, what ran stays: `up` records the file as failed and names the statement, and refuses to go on until you either finish the file by hand and run `migrate baseline <version>`, or undo what ran and run `migrate repair` so `up` runs it again. A file that only changes rows keeps its transaction. A key on a `text` or `blob` column, or one longer than 3072 bytes, which is 768 characters of utf8mb4, is refused when the migration is written, as the server would refuse it after the table was made; MariaDB takes a unique key of any length, and an index of the start of a long column ([decision 262](decisions/262-a-key-innodb-cannot-hold-is-refused-by-diff.md)). Replacing a numbered primary key works: the old column stops counting before it loses the key, and the new one counts once it has it, since the server numbers a column only while it has a key ([decision 250](decisions/250-mysql-numbers-a-column-only-while-it-has-a-key.md)). MySQL refuses to rename a column that a check, a generated column, an index on an expression or another column's default reads, so `diff --rename` writes one `ALTER TABLE` that renames the column and writes those again, or three when a foreign key is on the column or points at it ([decision 276](decisions/276-what-reads-a-renamed-column-is-made-again.md)). MySQL copies the table for it, or reads all of it, and writes to the table wait, unless only a default reads the column; the file warns about it. MariaDB follows a rename by itself. `drift` makes temporary tables to see how the server spells the models' expressions, so its user needs the `CREATE TEMPORARY TABLES` privilege.

**SQLite** changes a column's type, nullability, default, key or checks by rebuilding the table, the way [SQLite's documentation](https://www.sqlite.org/lang_altertable.html#otheralter) gives: a new table, the rows copied, the old one dropped and the new one renamed. The file says so in a comment, and runs with foreign keys off, checking every row before it commits. SQLite cannot rename a constraint, so `drift` compares constraints by what they say.

**SQL Server** finds a default by its column, so a default made by hand, with a name SQL Server gave it, is dropped too. A new nullable column with a default is added `WITH VALUES`, so the rows already there get it, as on the other databases. Changing a column's type drops the indexes, keys and checks on it, and makes them again after, as renaming one does with the checks and filtered indexes that read it. SQL Server changes nothing about a computed column, nor the name, type or nullability of a column that one reads, so a computed column is dropped and added again around a rename or a change of either, which puts it last in the table; the file warns about it ([decision 276](decisions/276-what-reads-a-renamed-column-is-made-again.md)). A column cannot gain or lose `IDENTITY`. A migration file may split its batches with `GO` lines, as SQL Server's own tools write them. A unique constraint or index allows one `NULL`, where the other databases allow many. `diff` warns about one on a nullable column, and gives the filtered index that allows many: `b.Index(&Users.Phone).Unique().Where("[phone] IS NOT NULL")`, in place of the `unique` tag.

**Foreign keys on SQL Server.** SQL Server refuses `ON DELETE` or `ON UPDATE` `CASCADE` and `SET NULL` on a key that refers to its own table, so ant reports one when it builds the schema, and names the column. Use `NoAction`, and clear the children in code or with a trigger. The same goes for a many-to-many relation between a table and itself, as both keys of the join table ant makes cascade: make the join table a model of its own, with `NoAction` on one of the keys. ant does not look for longer cycles, or two cascading paths to one table, so a migration that makes one fails on the server, which names it.

**Column types.** A `string` with no length is `varchar(255)` on MySQL and MariaDB and `nvarchar(255)` on SQL Server, which can index it; set a length, or a type, for more. A `uuid.UUID` is `char(36)` on all three. A type like `ulid.ULID`, 16 bytes that `Value` gives as bytes, is `binary(16)`, and a `net.IP` is `varbinary(16)`; the server compares both as bytes ([decision 317](decisions/317-a-value-fits-the-column-ant-made-for-it.md)). [Decision 196](decisions/196-column-types-per-database.md) has the whole table.

## Drivers

Import a driver in your application. ant does not choose one for you, with one exception: `dialect/mysql` imports `go-sql-driver/mysql`, because it has no other way to read the driver's error numbers.

```go
import _ "github.com/jackc/pgx/v5/stdlib"     // PostgreSQL
import _ "github.com/go-sql-driver/mysql"     // MySQL and MariaDB
import _ "modernc.org/sqlite"                 // SQLite
import _ "github.com/microsoft/go-mssqldb"    // SQL Server
```

On PostgreSQL, also import `_ "github.com/skudra-go/ant/dialect/postgres/pgxext"` for faster reads: queries then run on pgx itself rather than through `database/sql`, with the same results ([decision 267](decisions/267-pgxext-runs-queries-on-pgx-itself.md)). It works with pgx's own `database/sql` driver, not one that wraps it, as some tracing drivers do; with those, reads run as before. A write that needs a transaction, such as `SaveChanges`, also sends its `BEGIN` together with its first statement, which spares a round trip ([decision 347](decisions/347-with-pgxext-begin-goes-with-the-first-statement.md)).

Use `parseTime=true` and leave `loc` at its default, UTC, in a MySQL or MariaDB DSN. `ant.Open` requires both time parsing and a fixed UTC location. It accepts `loc=UTC` and fixed UTC aliases such as `loc=Etc%2FUTC`. It rejects `loc=Local`, even on a UTC host, and zones with seasonal offsets such as `loc=Europe%2FLondon`. Review existing time values before switching a database from a local clock to UTC. With `ant.Wrap`, configure the application-owned pool with these settings.

A SQLite DSN names all three connection settings, as in `_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate`; `ant.Open` refuses an incomplete DSN so foreign keys stay on and concurrent writes wait for locks and begin immediately. The driver's `_busy_timeout` / `_timeout` shorthand is also accepted for `busy_timeout`; empty values do not count as a choice. `foreign_keys(0)`, `busy_timeout(0)`, and `_txlock=deferred` are explicit opt-outs.

`go-mssqldb`, as of v1.11.2, rolls a transaction back with the context it began with, and if that context has ended, it leaves a goroutine reading the connection after the connection went back to the pool, where the next statement races it. ant begins its own transactions, from `Tx`, `Begin`, `SaveChanges`, and `DryRun`, on a context that does not end, on a connection taken with yours, and rolls them back itself when yours ends, so they never meet this. A transaction you begin yourself and pass to `UseTx` can: on SQL Server, end it before its context does.

## Adding a dialect

A dialect implements `dialect.Dialect`. Its `Render` calls `dialect.Render`, and its `Syntax` method lists what differs from PostgreSQL, so it states only its differences. See `dialect/sqlite/sqlite.go`, which is about 70 lines. `dialect.RegisterErrors` connects its error codes. Migrations are a separate value, `schema.Dialect`, made of five parts: Names, Types, DDL, Inspector and Runner. A dialect provides it with a `Migrations()` method, and a project can replace one part of a built-in dialect with `ant.WithMigrations`. `schema/schematest` checks the result on a live database ([decision 194](decisions/194-migration-support-is-made-of-replaceable-parts.md)).
