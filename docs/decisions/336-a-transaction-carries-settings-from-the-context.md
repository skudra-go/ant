---
id: 336
title: "A transaction carries settings from the context"
area: transactions
status: active
tags: [WithTxSetting, row-level-security, tenant, set_config, UseTx, UseConn, security]
issues: [527]
related: [39, 208, 226]
changed_by: []
code: [tx_settings.go, tx.go, ant.go, internal/exec/setting.go, dialect/syntax.go, dialect/postgres/postgres.go]
tests: [tests/conformance/transactions/tx_setting_test.go, tests/features/lifecycle/row_level_security_test.go]
---

# 336. A transaction carries settings from the context

**In short:** `WithTxSetting` runs `set_config(name, value, true)` in each transaction, and gives a statement outside one a transaction of its own, so that PostgreSQL's row-level security knows the request's tenant and no connection keeps it.

## Decision

A global filter works on the queries ant writes. Raw SQL, a query with `IgnoreFilters` and another program on the same database are past it. PostgreSQL's row-level security covers them all, but a policy has to know whose request it is, and a pool shares its connections among requests (#527).

- **The setting is local to a transaction.** PostgreSQL drops it at `COMMIT` and `ROLLBACK`, so no path, not even a panic or a lost connection, leaves a tenant behind for the next request.
- **A statement outside a transaction gets one.** That takes four round trips in place of one. The doc comment says so, and to use a `Tx` for what belongs together.
- **It is done below everything else**, in the executor that stands for the pool, for a connection from `UseConn` and for each replica. So every statement of ant passes it, whichever call it came from. The whole PostgreSQL suite passes with a setting switched on for every context.
- **An error of the function stops the statement.** A request with no tenant is refused, unless the function returns an empty string for it on purpose.
- **A transaction from `UseTx` or `UseExecutor`** gets the setting before the first statement ant runs in it, since ant has no context when it joins.
- **The value is the one of the context a transaction begins with.** A statement with another context inside it does not change the setting.

The option belongs to `ant` and not to the `postgres` package, since an `Option` can only be made there. A dialect says how it makes a setting in `Syntax.TxSetting`, and one that does not refuses the option when the context opens.

## Rejected alternatives

- **A setting of the session, made when a connection leaves the pool and cleared when it returns.** `database/sql` lets a driver reset a connection only when it is taken, and code that takes one through `DB` would find the last tenant on it. A pooler such as PgBouncer in transaction mode would give it to another client.
- **pgx's `BeforeAcquire`.** It exists on pgxpool alone, and gets no context of the request for a connection that is opened in the background.
- **Setting it again when a statement's context has another value.** It would compare on each statement, and a transaction that works for two tenants is more often a mistake.
- **Showing `BEGIN`, the setting and `COMMIT` to interceptors.** A logger would show four statements for each one, and the setting may name a person.
