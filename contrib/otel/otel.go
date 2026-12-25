// Package otel traces and measures ant's statements with OpenTelemetry. It is a
// module of its own, so that ant itself has no such dependency.
//
//	db, err := ant.Open[AppDB](ctx, mysql.Dialect, dsn,
//		ant.WithInterceptor(otel.New(tracer, otel.WithDialect(mysql.Dialect))))
//
// Each statement becomes a span under the caller's, named after the kind of
// statement, with its SQL in db.query.text, its operation in
// db.operation.name, the table ant built it for in db.collection.name, and the
// rows a SELECT returned in db.response.returned_rows. Values are never
// recorded, and a failed span carries SafeErrorText rather than the driver's
// raw message, which can quote a bound value; WithErrorValues opts into the
// full text. A failed span also has the error.type and db.response.status_code
// that NewMetrics records, ant.KindOf's name and the database's own code.
//
// NewMetrics records how long the same statements take, and ObservePool the
// connections of a pool, both under the names OpenTelemetry's conventions give
// them.
package otel

import (
	"context"
	"strings"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type spanKey struct{}

// safeError is the value-free error recorded on a span. Its stable named type
// keeps the exception event's type useful instead of the generic
// errors.errorString, while its text is ant.SafeErrorText and cannot carry a
// bound value quoted by the driver.
type safeError struct{ text string }

func (e safeError) Error() string { return e.text }

// Tracer is an ant.Interceptor that starts a span per statement.
type Tracer struct {
	tracer      trace.Tracer
	system      string
	systemName  string
	namespace   string
	errorValues bool
}

// New returns an interceptor for tracer. Spans say db.system and
// db.system.name are postgresql unless an option names the database.
func New(tracer trace.Tracer, options ...Option) *Tracer {
	t := &Tracer{tracer: tracer, system: "postgresql", systemName: "postgresql"}

	for _, o := range options {
		o(t)
	}

	return t
}

// Option configures a Tracer, and Metrics, which reads the ones that name the
// database.
type Option func(*Tracer)

// WithDialect sets db.system and db.system.name from the dialect the context
// uses, in OpenTelemetry's spelling: postgresql, mysql, mariadb, sqlite, and
// mssql for db.system or microsoft.sql_server for db.system.name. A dialect ant
// does not ship gives its own name, and a nil one changes nothing.
//
//	otel.New(tracer, otel.WithDialect(mysql.Dialect))
func WithDialect(d dialect.Dialect) Option {
	return func(t *Tracer) {
		if d == nil {
			return
		}

		name := d.Name()
		t.system, t.systemName = name, name

		if system, ok := systems[name]; ok {
			t.system = system
		}

		if systemName, ok := systemNames[name]; ok {
			t.systemName = systemName
		}
	}
}

// WithSystem sets db.system as given, and db.system.name to the same name,
// or to its stable spelling for a legacy one: microsoft.sql_server for mssql.
func WithSystem(system string) Option {
	return func(t *Tracer) {
		t.system, t.systemName = system, system

		if stable, ok := stableNames[system]; ok {
			t.systemName = stable
		}
	}
}

// stableNames maps the db.system values OpenTelemetry renamed to their
// db.system.name spelling.
var stableNames = map[string]string{"mssql": "microsoft.sql_server"}

// WithNamespace sets db.namespace, the name of the database the context is
// connected to, which spans otherwise leave out.
//
//	otel.New(tracer, otel.WithNamespace("shop"))
func WithNamespace(namespace string) Option {
	return func(t *Tracer) { t.namespace = namespace }
}

// WithErrorValues records the driver's full error text in the span status and
// exception event. By default the span gets only ant.SafeErrorText, because a
// driver message can quote a bound value (a duplicate key or a bad value) and
// leak a sensitive column. Enable this only when the tracing backend is
// trusted to hold that data.
func WithErrorValues() Option { return func(t *Tracer) { t.errorValues = true } }

// systems maps ant's dialect names to OpenTelemetry's db.system values.
var systems = map[string]string{
	"postgres":  "postgresql",
	"mysql":     "mysql",
	"mariadb":   "mariadb",
	"sqlite":    "sqlite",
	"sqlserver": "mssql",
}

// systemNames maps ant's dialect names to OpenTelemetry's db.system.name values.
var systemNames = map[string]string{
	"postgres":  "postgresql",
	"mysql":     "mysql",
	"mariadb":   "mariadb",
	"sqlite":    "sqlite",
	"sqlserver": "microsoft.sql_server",
}

// Before implements ant.Interceptor.
func (t *Tracer) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	name := metrics.Operation(s.SQL)

	attributes := make([]attribute.KeyValue, 0, 6)
	attributes = append(
		attributes,
		attribute.String("db.system", t.system),
		attribute.String("db.system.name", t.systemName),
		attribute.String("db.query.text", s.SQL),
	)

	if name != "query" {
		attributes = append(
			attributes,
			attribute.String("db.operation.name", strings.ToUpper(name)),
		)
	}

	if s.Table != "" {
		attributes = append(attributes, attribute.String("db.collection.name", s.Table))
	}

	if t.namespace != "" {
		attributes = append(attributes, attribute.String("db.namespace", t.namespace))
	}

	ctx, span := t.tracer.Start(
		ctx,
		"db."+name,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attributes...),
	)

	return context.WithValue(ctx, spanKey{}, span), nil
}

// After implements ant.Interceptor.
func (t *Tracer) After(ctx context.Context, s *ant.Statement, o ant.Outcome) {
	span, ok := ctx.Value(spanKey{}).(trace.Span)
	if !ok {
		return
	}

	if rows, ok := o.Rows(); ok && metrics.Operation(s.SQL) == "select" {
		span.SetAttributes(attribute.Int64("db.response.returned_rows", rows))
	}

	if o.Err != nil {
		span.SetAttributes(attribute.String("error.type", ant.KindOf(o.Err).String()))

		if code := statusCode(o.Err); code != "" {
			span.SetAttributes(attribute.String("db.response.status_code", code))
		}

		if t.errorValues {
			span.RecordError(o.Err)
			span.SetStatus(codes.Error, o.Err.Error())
		} else {
			// The raw driver text can quote bound values, so record the
			// value-free classification instead of o.Err directly.
			safe := ant.SafeErrorText(o.Err)
			span.RecordError(safeError{text: safe})
			span.SetStatus(codes.Error, safe)
		}
	}

	span.End()
}
