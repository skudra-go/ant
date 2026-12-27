package ant

import (
	"context"
	"database/sql/driver"
	"log/slog"
	"reflect"
	"time"

	"github.com/skudra-go/ant/internal/exec"
)

// Statement is one SQL statement on its way to the database. An interceptor can
// change it. Args holds real values, so take care what you record.
type Statement = exec.Statement

// Outcome is what happened to a statement. For a query, Duration runs until the
// database answers; the final After is delivered when the rows close, and Err
// includes an error found while reading them.
type Outcome = exec.Outcome

// Interceptor observes every statement a context runs, for logging, metrics,
// and tracing. Before can return a new context, as tracing needs, and an error
// from it stops the statement. EnsureCreated's schema introspection is a
// documented exception; see exec.Interceptor.
type Interceptor = exec.Interceptor

// WithInterceptor adds an interceptor. Several run in order, and After runs in
// reverse order. An interceptor must not commit or roll back the transaction
// whose statement it sees.
func WithInterceptor(i Interceptor) Option {
	return func(s *settings) { s.interceptors = append(s.interceptors, i) }
}

// logging is the Interceptor from WithLogger.
type logging struct {
	logger    *slog.Logger
	slow      time.Duration
	sensitive bool
	dev       *developmentLog
}

// Before implements Interceptor.
func (l *logging) Before(
	ctx context.Context,
	_ *Statement,
) (context.Context, error) {
	if l.dev != nil && l.logger.Enabled(ctx, slog.LevelError) {
		ctx = context.WithValue(ctx, developmentCallerKey{}, developmentCaller())
	}

	return ctx, nil
}

// After implements Interceptor.
func (l *logging) After(ctx context.Context, s *Statement, o Outcome) {
	level, message := l.severity(o)

	if l.dev != nil {
		l.logDevelopment(ctx, level, s, o)

		return
	}

	attrs := []slog.Attr{
		slog.String("sql", s.SQL),
		slog.Duration("duration", o.Duration),
		slog.Int("args", len(s.Args)),
	}

	if rows, ok := o.Rows(); ok {
		attrs = append(attrs, slog.Int64("rows", rows))
	}

	if l.sensitive {
		attrs = append(attrs, slog.Any("values", loggedArgs(s.Args)))
	}

	if o.Err != nil {
		// The driver's message can quote a bound value, including a .Sensitive()
		// one. Keep it only when the caller explicitly opted into values.
		detail := SafeErrorText(o.Err)

		if l.sensitive {
			detail = o.Err.Error()
		}

		attrs = append(attrs, slog.String("error", detail))
	}

	l.logger.LogAttrs(ctx, level, message, attrs...)
}

func (l *logging) severity(o Outcome) (slog.Level, string) {
	switch {
	case o.Err != nil:
		return slog.LevelError, "ant: statement failed"
	case l.slow > 0 && o.Duration >= l.slow:
		return slog.LevelWarn, "ant: slow statement"
	default:
		return slog.LevelDebug, "ant: statement"
	}
}

// LogOption configures WithLogger and WithDevelopmentLogger.
type LogOption func(*logging)

// SlowThreshold logs statements at or over d at warning level.
func SlowThreshold(d time.Duration) LogOption { return func(l *logging) { l.slow = d } }

// LogValues includes argument values and the driver's full error text in logs.
// Both are left out by default, because they may be passwords or personal
// data: a database error can quote a bound value (a duplicate key, a bad
// value). Without LogValues a failed statement logs SafeErrorText instead.
// WithDevelopmentLogger also uses SafeErrorText when it hides an argument.
func LogValues() LogOption { return func(l *logging) { l.sensitive = true } }

// WithLogger logs every statement to logger: failures at error level, slow ones
// at warning level, and the rest at debug level. A statement with a row count
// (Outcome.Rows) logs it as rows. Argument values and the driver's raw error
// text are never logged unless LogValues asks; failures log the value-free
// SafeErrorText classification instead (#424).
func WithLogger(logger *slog.Logger, options ...LogOption) Option {
	l := &logging{logger: logger}
	l.configure(options)

	return WithInterceptor(l)
}

func (l *logging) configure(options []LogOption) {
	for _, option := range options {
		option(l)
	}
}

// loggedArgs returns args as a log shows them: a pointer as what it points at,
// or nil, and a driver.Valuer as the value it gives the database. A value that
// says how it logs, as a sensitive one does, is what it says: a slog.Handler does
// not ask a value inside a list.
func loggedArgs(args []any) []any {
	out := make([]any, len(args))

	for i, arg := range args {
		out[i] = loggedArg(arg)
	}

	return out
}

func loggedArg(arg any) any {
	for range 8 { // a pointer to a Valuer that gives a pointer, and so on
		v := reflect.ValueOf(arg)
		if v.Kind() == reflect.Pointer && v.IsNil() {
			return nil
		}

		if _, ok := arg.(slog.LogValuer); ok {
			return slog.AnyValue(arg).Resolve().Any()
		}

		if valuer, ok := arg.(driver.Valuer); ok {
			value, err := valuer.Value()
			if err != nil {
				return arg
			}

			arg = value

			continue
		}

		if v.Kind() != reflect.Pointer {
			return arg
		}

		arg = v.Elem().Interface()
	}

	return arg
}
