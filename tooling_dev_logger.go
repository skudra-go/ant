package ant

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

// WithDevelopmentLogger writes one readable line per statement to w, with the
// call site, duration and row count when known. Color is enabled for character
// devices unless NO_COLOR is nonempty. A nil level means Debug; a *slog.LevelVar can change
// the level at runtime. SlowThreshold marks slow statements, and LogValues
// substitutes supported values into the displayed SQL. Redacted arguments stay
// hidden, including in driver errors.
func WithDevelopmentLogger(w io.Writer, level slog.Leveler, options ...LogOption) Option {
	if level == nil {
		level = slog.LevelDebug
	}

	handler := &developmentHandler{
		Handler: slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}),
		out:     w,
		color:   developmentColor(w),
	}
	logger := slog.New(handler)
	l := logging{logger: logger}
	l.configure(options)

	return func(s *settings) {
		log := l
		dev := &developmentLog{dialect: s.dialect}

		if log.sensitive {
			dev.literals, _ = schema.Of(s.dialect)
		}

		log.dev = dev
		s.interceptors = append(s.interceptors, &log)
	}
}

type developmentLog struct {
	dialect  dialect.Dialect
	literals *schema.Dialect
}

type developmentCallerKey struct{}

func developmentCaller() string {
	var pcs [32]uintptr

	var fallback runtime.Frame

	for skip := 2; ; skip += len(pcs) {
		n := runtime.Callers(skip, pcs[:])
		frames := runtime.CallersFrames(pcs[:n])

		for {
			f, more := frames.Next()
			internal := strings.HasPrefix(f.Function, antPackage+".") ||
				strings.HasPrefix(f.Function, antPackage+"/internal/")

			if f.File != "" && !internal {
				if fallback.File == "" {
					fallback = f
				}

				if !standardCaller(f, developmentMainModule) {
					return callerLocation(f)
				}
			}

			if !more {
				break
			}
		}

		if n < len(pcs) {
			return callerLocation(fallback)
		}
	}
}

var developmentMainModule = sync.OnceValue(func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}

	return info.Main.Path
})

var developmentStandardSource = sync.OnceValue(func() string {
	pc := reflect.ValueOf(runtime.GC).Pointer()

	file, _ := runtime.FuncForPC(pc).FileLine(pc)
	if !filepath.IsAbs(file) {
		return ""
	}

	return filepath.Dir(filepath.Dir(file)) + string(filepath.Separator)
})

func standardCaller(f runtime.Frame, mainModule func() string) bool {
	if src := developmentStandardSource(); src != "" && filepath.IsAbs(f.File) {
		return strings.HasPrefix(filepath.Clean(f.File), src)
	}

	function, _, _ := strings.Cut(f.Function, "[")

	first, _, qualified := strings.Cut(function, "/")
	if qualified && strings.Contains(first, ".") || strings.HasPrefix(function, "main.") {
		return false
	}

	main := mainModule()

	return main == "" ||
		(!strings.HasPrefix(function, main+".") && !strings.HasPrefix(function, main+"/"))
}

func callerLocation(f runtime.Frame) string {
	if f.File == "" {
		return ""
	}

	dir, name := filepath.Split(f.File)

	return filepath.Base(dir) + "/" + name + ":" + strconv.Itoa(f.Line)
}

func (l *logging) logDevelopment(ctx context.Context, level slog.Level, s *Statement, o Outcome) {
	if !l.logger.Enabled(ctx, level) {
		return
	}

	caller, _ := ctx.Value(developmentCallerKey{}).(string)

	var literal func(any) (string, bool)

	if l.sensitive {
		literal = func(value any) (string, bool) {
			text := l.dev.literal(value)

			return text, text != ""
		}
	}

	preview := dialect.PreviewSQL(l.dev.dialect, s.SQL, s.Args, literal)

	attrs := []slog.Attr{
		slog.String(
			"caller",
			caller,
		),
		slog.String("sql", preview.Text),
		slog.Duration("duration", o.Duration),
	}

	if rows, ok := o.Rows(); ok {
		attrs = append(attrs, slog.Int64("rows", rows))
	}

	if o.Err != nil {
		detail := SafeErrorText(o.Err)

		if l.sensitive && !preview.HidesArguments {
			detail = strings.TrimPrefix(o.Err.Error(), "ERROR: ")
		}

		attrs = append(attrs, slog.String("error", detail))
	}

	l.logger.LogAttrs(ctx, level, "", attrs...)
}

func (d *developmentLog) literal(value any) string {
	if d.literals == nil || d.literals.Types == nil {
		return ""
	}

	switch v := value.(type) {
	case nil:
		return "NULL"
	case time.Time:
		switch d.dialect.Name() {
		case "postgres":
			return d.literals.Literal(v.Truncate(time.Microsecond).Format(time.RFC3339Nano))
		case "sqlite":
			return d.literals.Literal(v.UTC().Format(dialect.SyntaxOf(d.dialect).TimeLayout))
		case "mariadb":
			if v.IsZero() {
				return d.literals.Literal("0000-00-00")
			}
		case "sqlserver":
			v = v.Truncate(100 * time.Nanosecond)
		case "mysql":
		default:
			return ""
		}

		return d.literals.Literal(v.UTC().Format("2006-01-02 15:04:05.999999999"))
	}

	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.String:
		return d.literals.Literal(v.String())
	case reflect.Bool:
		return d.literals.Literal(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.Type() == reflect.TypeFor[time.Duration]() && d.dialect.Name() == "postgres" {
			return ""
		}

		return strconv.FormatInt(v.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		if f := v.Float(); !math.IsInf(f, 0) && !math.IsNaN(f) {
			return strconv.FormatFloat(f, 'g', -1, v.Type().Bits())
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			if v.IsNil() {
				return "NULL"
			}

			digits := hex.EncodeToString(v.Bytes())

			switch d.dialect.Name() {
			case "postgres":
				return "decode('" + digits + "', 'hex')"
			case "sqlite", "mysql", "mariadb":
				return "X'" + digits + "'"
			case "sqlserver":
				return "0x" + digits
			}
		}
	}

	return ""
}

type developmentHandler struct {
	slog.Handler
	out   io.Writer
	mu    sync.Mutex
	color bool
}

func developmentColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}

	f, ok := w.(*os.File)
	if !ok || f == nil {
		return false
	}

	info, err := f.Stat()

	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// Handle writes a development statement as one line.
func (h *developmentHandler) Handle(_ context.Context, r slog.Record) error {
	var (
		caller, sql, detail string
		duration            time.Duration
		rows                int64
	)

	counted := false

	r.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "caller":
			caller = a.Value.String()
		case "sql":
			sql = a.Value.String()
		case "duration":
			duration = a.Value.Duration()
		case "rows":
			rows, counted = a.Value.Int64(), true
		case "error":
			detail = a.Value.String()
		}

		return true
	})

	var line strings.Builder
	line.WriteString(r.Time.Format("15:04:05"))
	line.WriteByte(' ')

	if caller != "" {
		h.field(&line, "36", caller)
		line.WriteByte(' ')
	}

	h.field(&line, "35", fmt.Sprintf("%.2fms", float64(duration)/float64(time.Millisecond)))
	line.WriteByte(' ')

	color := "32"

	switch r.Level {
	case slog.LevelError:
		color = "31"
		h.field(&line, color, "ERROR "+detail)
		line.WriteByte(' ')
	case slog.LevelWarn:
		color = "33"
		h.field(&line, color, "SLOW")
		line.WriteByte(' ')
	}

	if counted {
		line.WriteString("rows:")
		line.WriteString(strconv.FormatInt(rows, 10))
		line.WriteByte(' ')
	}

	h.field(&line, color, sql)
	line.WriteByte('\n')
	h.mu.Lock()
	defer h.mu.Unlock()

	_, err := io.WriteString(h.out, line.String())

	return err
}

func (h *developmentHandler) field(line *strings.Builder, color, value string) {
	if h.color {
		line.WriteString("\x1b[" + color + "m")
	}

	for _, r := range value {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control) {
			quoted := strconv.QuoteRuneToASCII(r)
			line.WriteString(quoted[1 : len(quoted)-1])
		} else {
			line.WriteRune(r)
		}
	}

	if h.color {
		line.WriteString("\x1b[0m")
	}
}
