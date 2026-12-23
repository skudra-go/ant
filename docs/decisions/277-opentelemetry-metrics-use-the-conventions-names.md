---
id: 277
title: "OpenTelemetry metrics use the conventions' names"
area: observability
status: active
tags: [otel, metrics, NewMetrics, ObservePool, db.client.operation.duration, db.client.connection.count, error.type, KindOf, pool]
issues: [526]
related: [71, 97, 206, 207, 227]
changed_by: []
code: [contrib/otel/metrics.go, contrib/otel/otel.go, metrics/metrics.go]
tests: [contrib/otel/metrics_test.go]
---

# 277. OpenTelemetry metrics use the conventions' names

**In short:** `contrib/otel` records statements in `db.client.operation.duration` with `NewMetrics`, and a pool in `db.client.connection.count` and `db.client.connection.limit` with `ObservePool`; only the pool's waits, which the conventions have no fitting metric for, get names of ant's.

## Decision

`contrib/otel` had spans only, and the roadmap told OpenTelemetry users to publish `metrics.Snapshot` through a meter of their own (#526). `NewMetrics` returns an interceptor for a `metric.Meter`. The names, units and descriptions come from OpenTelemetry's own `dbconv` package rather than strings of ant's, so a dashboard made for any other client reads them. The bucket bounds are the ones the conventions ask for, since the SDK's defaults are meant for milliseconds.

It is a second interceptor and not an option of `Tracer`, because many services want metrics for every statement and traces for a few, and neither needs the other's provider. Both take the same options, as those name the database. Interceptors share one context, so with both set a histogram's exemplars point at the statement's span in either order.

`db.collection.name` is always there when ant knows the table, where `metrics.ByTable` is opt-in: nobody has series to keep yet, the conventions ask for it, and it is bounded by the number of models. A view can drop it. The SQL is never an attribute.

`error.type` is `ant.KindOf`'s name (`Conflict`, `Unavailable`), so one alert works on every database. `db.response.status_code` is the database's own code, so it is not `ant.SQLState`, which translates every database's codes to PostgreSQL's: a MySQL duplicate key would claim to have answered 23505. It is read through the method the driver's error offers, `SQLState` on PostgreSQL's drivers and `SQLErrorNumber` on SQL Server's. MySQL's and SQLite's drivers have the number in a field or behind a type of their own, and importing them would compile them into every program that uses the module (decision 71), so those leave the attribute out.

`ObservePool` is a function and not an option, because the interceptor is made before `ant.Open` and the pool after it. It takes the pool's name, which the conventions require and which ant cannot know, and refuses an empty one: two pools without names would be added up as one. A pool without a maximum reports no limit, rather than a limit of 0.

The conventions measure waits as a histogram of single waits, and `sql.DBStats` keeps only totals. A histogram cannot be built from those, and a name of ant's inside OpenTelemetry's `db.client.connection` namespace could later mean something else, so the totals are `ant.pool.waits` and `ant.pool.wait_time`.
