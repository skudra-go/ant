package otel

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.45.0/dbconv"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/metrics"
)

// durationBounds are the histogram's upper bounds in seconds, those
// OpenTelemetry's database conventions ask for. A view can replace them.
var durationBounds = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5, 10}

// Metrics is an ant.Interceptor that records how long each statement took.
type Metrics struct {
	duration   dbconv.ClientOperationDuration
	systemName string
	namespace  string
}

// NewMetrics returns an interceptor that records each statement in meter's
// db.client.operation.duration histogram, whose count is also the number of
// statements. It takes New's options; WithErrorValues changes nothing, as
// metrics never carry an error's text.
//
//	m, err := otel.NewMetrics(provider.Meter("shop"), otel.WithDialect(mysql.Dialect))
//	db, err := ant.Open[AppDB](ctx, mysql.Dialect, dsn, ant.WithInterceptor(m))
//
// A sample has db.system.name, and where ant knows them db.operation.name,
// db.collection.name (the statement's one table) and db.namespace. A failed
// statement adds error.type, which is ant.KindOf's name for the error, and
// db.response.status_code: the SQLSTATE on PostgreSQL and the error number on
// SQL Server. The other drivers offer no code without importing them.
//
// The SQL is left out, so the number of series grows with the models and not
// with the queries.
func NewMetrics(meter metric.Meter, options ...Option) (*Metrics, error) {
	duration, err := dbconv.NewClientOperationDuration(
		meter,
		metric.WithExplicitBucketBoundaries(durationBounds...),
	)
	if err != nil {
		return nil, err
	}

	// The options describe a Tracer, and the database they name is the same.
	named := New(nil, options...)

	return &Metrics{
		duration:   duration,
		systemName: named.systemName,
		namespace:  named.namespace,
	}, nil
}

// Before implements ant.Interceptor.
func (m *Metrics) Before(ctx context.Context, _ *ant.Statement) (context.Context, error) {
	return ctx, nil
}

// After implements ant.Interceptor. The context holds the statement's span when
// a Tracer is also set, in either order, so a histogram can link to a trace.
func (m *Metrics) After(ctx context.Context, s *ant.Statement, o ant.Outcome) {
	attributes := make([]attribute.KeyValue, 0, 5)

	if name := metrics.Operation(s.SQL); name != "query" {
		attributes = append(attributes, m.duration.AttrOperationName(strings.ToUpper(name)))
	}

	if s.Table != "" {
		attributes = append(attributes, m.duration.AttrCollectionName(s.Table))
	}

	if m.namespace != "" {
		attributes = append(attributes, m.duration.AttrNamespace(m.namespace))
	}

	if o.Err != nil {
		kind := dbconv.ErrorTypeAttr(ant.KindOf(o.Err).String())
		attributes = append(attributes, m.duration.AttrErrorType(kind))

		if code := statusCode(o.Err); code != "" {
			attributes = append(attributes, m.duration.AttrResponseStatusCode(code))
		}
	}

	m.duration.Record(
		ctx,
		o.Duration.Seconds(),
		dbconv.SystemNameAttr(m.systemName),
		attributes...,
	)
}

// statusCode returns the code the database itself gave for err, or "" when the
// driver does not offer one. ant.SQLState would not do: it translates every
// database's codes to PostgreSQL's, and db.response.status_code is the
// database's own.
func statusCode(err error) string {
	if e, ok := errors.AsType[interface {
		error
		SQLState() string
	}](err); ok {
		if state := e.SQLState(); isSQLState(state) {
			return state
		}

		return ""
	}

	if e, ok := errors.AsType[interface {
		error
		SQLErrorNumber() int32
	}](err); ok {
		return strconv.FormatInt(int64(e.SQLErrorNumber()), 10)
	}

	return ""
}

// isSQLState reports whether state has the shape of a SQLSTATE, five upper case
// letters and digits, so that a driver's free text never becomes a series.
func isSQLState(state string) bool {
	if len(state) != 5 {
		return false
	}

	for _, r := range state {
		if (r < '0' || r > '9') && (r < 'A' || r > 'Z') {
			return false
		}
	}

	return true
}

// ObservePool reports pool's connections through meter whenever metrics are
// collected. Name tells one pool from another, so give each replica's its own.
//
//	_, err = otel.ObservePool(provider.Meter("shop"), db.DB(), "primary")
//
// It reports db.client.connection.count, by the state used or idle, and
// db.client.connection.limit when the pool has a maximum. OpenTelemetry's
// metric for waits is a histogram of single waits, and database/sql only keeps
// totals, so those have names of ant's: ant.pool.waits and ant.pool.wait_time,
// in seconds. Waits that grow are the usual sign of a pool that is too small.
//
// Unregister on the result stops the reports, for a pool that closes before the
// program ends.
func ObservePool(meter metric.Meter, pool *sql.DB, name string) (metric.Registration, error) {
	if pool == nil {
		return nil, errors.New("otel: ObservePool needs an open pool, such as db.DB()")
	}

	if name == "" {
		return nil, errors.New("otel: ObservePool needs a name for the pool")
	}

	count, err := dbconv.NewClientConnectionCountObservable(meter)
	if err != nil {
		return nil, err
	}

	limit, err := dbconv.NewClientConnectionLimitObservable(meter)
	if err != nil {
		return nil, err
	}

	waits, err := meter.Int64ObservableCounter(
		"ant.pool.waits",
		metric.WithUnit("{wait}"),
		metric.WithDescription("How often a caller waited for a connection from the pool."),
	)
	if err != nil {
		return nil, err
	}

	waitTime, err := meter.Float64ObservableCounter(
		"ant.pool.wait_time",
		metric.WithUnit("s"),
		metric.WithDescription("How long callers have waited for a connection from the pool."),
	)
	if err != nil {
		return nil, err
	}

	named := count.AttrClientConnectionPoolName(name)
	used := metric.WithAttributes(
		named,
		count.AttrClientConnectionState(dbconv.ClientConnectionStateUsed),
	)

	idle := metric.WithAttributes(
		named,
		count.AttrClientConnectionState(dbconv.ClientConnectionStateIdle),
	)

	whole := metric.WithAttributes(named)

	return meter.RegisterCallback(
		func(_ context.Context, o metric.Observer) error {
			stats := pool.Stats()

			o.ObserveInt64(count.Inst(), int64(stats.InUse), used)
			o.ObserveInt64(count.Inst(), int64(stats.Idle), idle)
			o.ObserveInt64(waits, stats.WaitCount, whole)
			o.ObserveFloat64(waitTime, stats.WaitDuration.Seconds(), whole)

			if stats.MaxOpenConnections > 0 {
				o.ObserveInt64(limit.Inst(), int64(stats.MaxOpenConnections), whole)
			}

			return nil
		},
		count.Inst(),
		limit.Inst(),
		waits,
		waitTime,
	)
}
