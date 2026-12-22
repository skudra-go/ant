---
id: 267
title: "With pgxext imported, queries run on pgx itself"
area: performance
status: active
tags: [pgxext, pgx, postgres, exec.Reader, scan, Each, allocations]
issues: [531]
related: [71, 141]
changed_by: []
code: [internal/exec/reader.go, dialect/postgres/pgxext/read.go, internal/pgfake/pgfake.go, tx.go, query.go]
tests: [dialect/postgres/pgxext/read_test.go, dialect/postgres/pgxext/read_ant_test.go, tests/benchmarks/budget_test.go]
---

# 267. With pgxext imported, queries run on pgx itself

**In short:** a program that imports `dialect/postgres/pgxext`, for its features or as `_`, has its reads run on the pgx connection under `database/sql`'s pool; the values, errors, transactions and interceptors are the same.

## Decision

Most of what a large read cost over PostgreSQL's own time was `database/sql`: a lock and a few lookups for each row, and a plan for each column of it. pgx's driver takes the connection apart no faster than that API lets it.

**On by import.** The root package and `dialect/postgres` import no driver (decision 71), so `pgxext` registers a reader for pgx's driver when it is imported, as drivers register themselves. `Open`, `Wrap` and the exported API do not change. A pool whose driver is not pgx's, or wraps it, as a tracing driver does, is read as before.

**One call for a whole result.** `database/sql` lets the driver's connection be used only inside `Conn.Raw`. Holding it row by row would let a transaction's rollback in between two rows, so the query runs and its rows are copied, as they came, in one call, and are decoded when they are scanned. A result is thus in memory twice while it is read, and the buffer is used again if it is under 1 MB. `Each`, which promises not to hold the rows, stays on `database/sql`.

**The same values.** Integers, floats, booleans, text, JSON, `bytea` and times are decoded straight into the field when that gives what `database/sql` would. Anything else takes the route pgx's driver takes: a `driver.Value` and `sql.ConvertAssign`, or pgx's own plan for a `[]string` and the like. `TestReadsWhatDatabaseSQLReads` reads each kind of column into each kind of destination both ways, and compares values and errors.

**Transactions.** ant holds the connection of a transaction it began, so its queries run there. Inside the call, pgx says whether the transaction is still open; if not, the query goes to the `*sql.Tx`, which refuses it. A transaction from `UseTx` or `UseExecutor`, and a connection from `UseConn`, stay on `database/sql`.

**Statements that return no rows** stay on `database/sql`: what it adds to them is lost in the round trip.

CI runs the PostgreSQL tests on both paths; `ANT_TEST_DATABASE_SQL=1` picks `database/sql`. `internal/pgfake` is a server in the test's own process, so the comparison and the budget need no database.
