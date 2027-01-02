package dialect

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skudra-go/ant/internal/errs"
	"github.com/skudra-go/ant/internal/valuer"
	"github.com/skudra-go/ant/qb"
)

// Render converts a statement to SQL using d's placeholders and quoting.
// Dialects call it from their Render method, and describe what differs with
// Syntax.
func Render(d Dialect, stmt qb.Statement) (string, []any, error) {
	r := &renderer{
		d:   d,
		s:   SyntaxOf(d),
		ctx: context.Background(),
		sql: buffers.Get().(*bytes.Buffer),
	}
	r.fast, _ = d.(Appender)

	if c, ok := stmt.(qb.Contextual); ok {
		r.ctx, stmt = c.Context, c.Statement
	}

	switch s := stmt.(type) {
	case *qb.Select:
		r.top = s
		r.selectStmt(s)
	case *qb.Insert:
		r.insert(s)
	case *qb.Update:
		r.update(s)
	case *qb.Delete:
		r.delete(s)
	case *qb.Merge:
		r.merge(s)
	default:
		r.fail("statement", stmt)
	}

	text := ""

	if r.err == nil {
		text = r.sql.String()
	}

	// The text is a copy, so the buffer goes back for the next statement,
	// unless one huge statement made it too large to be worth keeping.
	if r.sql.Cap() <= maxPooledBuffer {
		r.sql.Reset()
		buffers.Put(r.sql)
	}

	if r.err != nil {
		return "", nil, r.err
	}

	return text, r.args, nil
}

// buffers holds the buffers statements are written into, so that rendering one
// allocates its text once, at its final size, and not a buffer that grows.
var buffers = sync.Pool{New: func() any { return new(bytes.Buffer) }}

const maxPooledBuffer = 64 << 10

type renderer struct {
	d    Dialect
	s    *Syntax
	fast Appender // d, if it writes identifiers and placeholders in place
	ctx  context.Context
	sql  *bytes.Buffer
	args []any
	err  error
	now  time.Time

	deferred []*qb.Deferred

	top          *qb.Select // the statement itself, when it is a SELECT
	rows         *qb.Select // the SELECT of an INSERT, whose order is the statement's
	duplicateKey bool       // inside ON DUPLICATE KEY UPDATE
	returned     bool       // the CASE about to be written is a column of top

	// keyed holds, with RecursiveUnionAll, the key of each recursive CTE in
	// scope that is read once per key, by its lowered name, and unbounded that
	// one was written, so the recursion needs no depth limit.
	keyed     map[string][]string
	unbounded bool

	// writing is the table an UPDATE or DELETE writes, with WrapSelfReads, while
	// its values and conditions render. read records that a subquery among them
	// reads it, maybe that it may, as raw SQL, a name a CTE may have, or a name
	// in a schema only one side gives can, and inner that one is already being
	// rendered.
	writing *qb.TableRef
	read    bool
	maybe   bool
	inner   bool

	// apart says that a derived table which keeps a read of the written table
	// apart from the write is being written, on a database with WrapSelfReads.
	apart bool

	// assigned holds, while a value of SET is watched, the assignments of the
	// statement, and sets the ones whose columns the value reads. nested counts
	// the SELECTs being written within a watched part.
	assigned []qb.Assignment
	sets     []setRead
	nested   int

	// lazies records what Lazy conditions built while a subquery was first
	// written, and replay hands them out again when it is written a second time,
	// so that each is built once.
	lazies    []built
	replay    []built
	recording bool

	// applying holds the keys of the Lazy conditions being written, which those
	// inside them may not start again.
	applying []any

	// grouped holds, while the select list, GROUP BY, HAVING and ORDER BY of a
	// SELECT grouped by an expression are written, what makes each copy of that
	// expression the same one to the database.
	grouped *grouping
}

// grouping makes the copies of a GROUP BY expression in one SELECT match. An
// expression that binds values, such as COALESCE(region, $1), is a different
// one in each place it binds them apart, so the database refuses to select,
// filter or order by the grouped value (#434). Where placeholders are numbered,
// each copy is written with the text of the first, which binds the values once.
// Otherwise, with GroupsBySelected, GROUP BY names the select item holding the
// same expression by its position, and HAVING and ORDER BY by its alias.
type grouping struct {
	exprs    []qb.Expr     // the GROUP BY expressions that are not plain columns
	text     []string      // each one's SQL, once written, where numbered
	selected []qb.Selected // the select list, where a copy may be named
	numbered bool
	named    bool // HAVING or ORDER BY, where an alias names a copy
}

// grouping gives what makes the copies of s's GROUP BY expressions match, or
// nil where nothing needs to.
func (r *renderer) grouping(s *qb.Select) *grouping {
	var exprs []qb.Expr

	for _, e := range s.GroupBy {
		if _, ok := e.(qb.Column); !ok {
			exprs = append(exprs, e)
		}
	}

	if len(exprs) == 0 {
		return nil
	}

	numbered := r.d.Placeholder(1) != r.d.Placeholder(2)

	if !numbered && !r.s.GroupsBySelected {
		return nil
	}

	return &grouping{
		exprs:    exprs,
		text:     make([]string, len(exprs)),
		selected: s.Columns,
		numbered: numbered,
	}
}

// position is the place, counted from 1, of the select item holding e, or 0.
// After a *, which is many columns, an item's place is not its column's.
func (g *grouping) position(e qb.Expr) int {
	if slices.ContainsFunc(g.selected, func(s qb.Selected) bool {
		_, star := s.Value.(qb.Star)

		return star
	}) {
		return 0
	}

	return slices.IndexFunc(g.selected, func(s qb.Selected) bool {
		return reflect.DeepEqual(s.Value, e)
	}) + 1
}

// write writes e as a copy of a GROUP BY expression, and reports whether it was
// one.
func (g *grouping) write(r *renderer, e qb.Expr) bool {
	i := slices.IndexFunc(g.exprs, func(x qb.Expr) bool { return reflect.DeepEqual(x, e) })

	switch {
	case i < 0:
		return false
	case g.numbered && g.text[i] != "":
		r.write(g.text[i])
	case g.numbered:
		start := r.sql.Len()
		r.node(e)
		g.text[i] = string(r.sql.Bytes()[start:])
	default:
		at := g.position(e)
		if !g.named || at == 0 || g.selected[at-1].Alias == "" {
			return false
		}

		r.quote(g.selected[at-1].Alias)
	}

	return true
}

// built is what one Lazy condition gave.
type built struct {
	cond qb.Cond
	err  error
}

// build gives a Lazy condition's result, from a recording if there is one.
func (r *renderer) build(c qb.Lazy) (qb.Cond, error) {
	if len(r.replay) > 0 {
		b := r.replay[0]
		r.replay = r.replay[1:]

		if r.recording {
			r.lazies = append(r.lazies, b)
		}

		return b.cond, b.err
	}

	cond, err := c.Build(r.ctx)

	if r.recording {
		r.lazies = append(r.lazies, built{cond, err})
	}

	return cond, err
}

func (r *renderer) fail(kind string, node any) {
	if r.err == nil {
		r.err = fmt.Errorf("ant: unknown %s %T", kind, node)
	}
}

// need fails the statement if the database lacks f.
func (r *renderer) need(f Feature) {
	if r.err == nil && r.s.Lacks(f) {
		r.err = fmt.Errorf("%w: %s on %s", errs.ErrUnsupported, f, r.d.Name())
	}
}

func (r *renderer) write(s string) { r.sql.WriteString(s) }

func (r *renderer) quote(ident string) {
	if r.fast != nil {
		r.sql.Write(r.fast.AppendQuote(r.sql.AvailableBuffer(), ident))

		return
	}

	r.write(r.d.Quote(ident))
}

func (r *renderer) bind(v any) {
	v = boundValue(r.s, v)

	if r.args == nil {
		r.args = make([]any, 0, 8)
	}

	r.args = append(r.args, v)

	if r.fast != nil {
		r.sql.Write(r.fast.AppendPlaceholder(r.sql.AvailableBuffer(), len(r.args)))

		return
	}

	r.write(r.d.Placeholder(len(r.args)))
}

// Arg returns v as Render binds it for d: by pointer if only its pointer
// converts itself, and in UTC where d's database drops a time's zone. It lets a
// caller that keeps a statement's text bind new values to it, as ant's cache of
// statement shapes does.
func Arg(d Dialect, v any) any { return boundValue(SyntaxOf(d), v) }

func boundValue(s *Syntax, v any) any {
	v, day := unmarked(v)

	if s.BindInt8AsInt64 {
		v = coerceInt8Kind(v)
	}

	if s.DecimalDigits > 0 && !plain(v) {
		v = exactDecimal(v, s.DecimalDigits)
	}

	if s.PlainValues {
		v = checkedUint(v)
	}

	if plain(v) {
		return v
	}

	if s.PlainValues {
		if text, ok := netipText(v); ok {
			return text
		}
	} else if unwrapped, ok := netipUnwrap(v); ok {
		return unwrapped
	} else if inner, ok := bareNull(v); ok {
		if v = inner; plain(v) {
			return v
		}
	}

	if s.TypedBytes {
		v = typedBytes(v)
	}

	v = addressed(unnameSlice(v))

	switch {
	case s.UTCTimes && day:
		v = utc(v, valuer.DayOf)
	case s.UTCTimes:
		v = utc(v, time.Time.UTC)
	}

	switch {
	case s.TimeLayout != "":
		v = timeText(v, func(at time.Time) any { return at.Format(s.TimeLayout) })
	case s.ZeroTime != "":
		v = timeText(v, func(at time.Time) any {
			if at.IsZero() {
				return s.ZeroTime
			}

			return at
		})
	}

	return v
}

// netipText writes a netip value as its text, and the zero value as NULL, as
// pgx writes it: a driver that converts only what database/sql does has no
// conversion of its own for a netip.Addr or a netip.Prefix, whose columns are
// text on those databases (#501). A secret's value is converted the same way,
// so that it stays hidden in logs.
func netipText(v any) (any, bool) {
	switch t := v.(type) {
	case netip.Addr:
		return addrText(t)
	case *netip.Addr:
		if t == nil {
			return nil, true
		}

		return addrText(*t)
	case netip.Prefix:
		return prefixText(t)
	case *netip.Prefix:
		if t == nil {
			return nil, true
		}

		return prefixText(*t)
	case sql.Null[netip.Addr]:
		if !t.Valid {
			return nil, true
		}

		return addrText(t.V)
	case sql.Null[*netip.Addr]:
		if !t.Valid || t.V == nil {
			return nil, true
		}

		return addrText(*t.V)
	case sql.Null[netip.Prefix]:
		if !t.Valid {
			return nil, true
		}

		return prefixText(t.V)
	case sql.Null[*netip.Prefix]:
		if !t.Valid || t.V == nil {
			return nil, true
		}

		return prefixText(*t.V)
	case qb.Secret:
		if text, ok := netipText(t.V); ok {
			return qb.Secret{V: text}, true
		}
	case *qb.Secret:
		if t != nil {
			if text, ok := netipText(t.V); ok {
				return &qb.Secret{V: text}, true
			}
		}
	}

	return nil, false
}

// netipUnwrap takes a sql.Null around a netip value apart for a driver that
// converts the value itself: pgx encodes a netip.Addr for inet but has no
// encoding for the wrapper around it, so a valid one binds as the value and
// an invalid one as NULL (#501).
func netipUnwrap(v any) (any, bool) {
	switch t := v.(type) {
	case sql.Null[netip.Addr]:
		if !t.Valid {
			return nil, true
		}

		return t.V, true
	case sql.Null[*netip.Addr]:
		if !t.Valid || t.V == nil {
			return nil, true
		}

		return *t.V, true
	case sql.Null[netip.Prefix]:
		if !t.Valid {
			return nil, true
		}

		return t.V, true
	case sql.Null[*netip.Prefix]:
		if !t.Valid || t.V == nil {
			return nil, true
		}

		return *t.V, true
	case qb.Secret:
		if inner, ok := netipUnwrap(t.V); ok {
			return qb.Secret{V: inner}, true
		}
	case *qb.Secret:
		if t != nil {
			if inner, ok := netipUnwrap(t.V); ok {
				return &qb.Secret{V: inner}, true
			}
		}
	}

	return nil, false
}

func addrText(addr netip.Addr) (any, bool) {
	if !addr.IsValid() {
		return nil, true
	}

	return addr.String(), true
}

func prefixText(prefix netip.Prefix) (any, bool) {
	if !prefix.IsValid() {
		return nil, true
	}

	return prefix.String(), true
}

// timeText writes a time, which utc has put in UTC, as write gives it, and one
// a secret holds as well, so that it stays hidden in logs.
func timeText(v any, write func(time.Time) any) any {
	switch t := v.(type) {
	case time.Time:
		return write(t)
	case qb.Secret:
		if at, ok := t.V.(time.Time); ok {
			return qb.Secret{V: write(at)}
		}
	case *qb.Secret:
		if at, ok := t.V.(time.Time); ok {
			return &qb.Secret{V: write(at)}
		}
	}

	return v
}

// plain reports whether v is of a type that binds as it is: one with no Value
// method on it or on its pointer, and no time inside. Most bound values are, and
// telling so here saves each of them two lookups by reflection.
func plain(v any) bool {
	switch v.(type) {
	case nil, string, []byte, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64,
		*string, *bool, *int, *int32, *int64, *float64:
		return true
	}

	return false
}

// derived runs after a derived table is written, with read saying whether a
// sure read of the written table came before it. A sure read found inside it
// counts only as one that may need the wrapper: MySQL 8.0 and 8.4 materialize
// such a derived table before the write, though the manual says the optimizer
// may merge one into the outer query. So the subquery is still wrapped where it
// can be, but not refused where it cannot.
func (r *renderer) derived(read bool) {
	if r.read && !read {
		r.read, r.maybe = false, true
	}
}

func (r *renderer) table(t *qb.TableRef) {
	if w := r.writing; w != nil && strings.EqualFold(t.Name, w.Name) {
		switch {
		case t.Name == w.Name && t.Schema == w.Schema:
			r.read = true
		case strings.EqualFold(t.Schema, w.Schema), t.Schema == "" || w.Schema == "":
			// The same table only if names that differ in case are folded, as
			// MySQL's lower_case_table_names decides, and if the one with no
			// schema is in the other's, neither of which the renderer can tell.
			r.maybe = true
		}
	}

	if t.Schema != "" {
		r.quote(t.Schema)
		r.write(".")
	}

	r.quote(t.Name)
}

// list writes items separated by commas.
func list[T any](r *renderer, items []T, write func(T)) {
	for i, item := range items {
		if i > 0 {
			r.write(", ")
		}

		write(item)
	}
}

func (r *renderer) expr(e qb.Expr) {
	if r.grouped != nil && r.grouped.write(r, e) {
		return
	}

	r.node(e)
}

// node writes e itself, where expr may write a copy of a GROUP BY expression
// another way.
func (r *renderer) node(e qb.Expr) {
	switch e := e.(type) {
	case qb.Column:
		switch {
		case r.duplicateKey && e.Alias == "excluded":
			r.write("VALUES(")
			r.quote(e.Name)
			r.write(")")

			return
		case e.Alias != "":
			r.quote(e.Alias)
			r.write(".")
		case e.Table != nil:
			r.quote(e.Table.Name)
			r.write(".")
		}

		if r.assigned != nil {
			r.noteColumn(e)
		}

		r.quote(e.Name)
	case qb.Param:
		r.bind(e.Value)
	case *qb.Param:
		r.bind(e.Value)
	case qb.Star:
		r.write("*")
	case qb.Now:
		switch {
		case e.WithoutZone && r.s.NowWithoutZone != "":
			r.write(r.s.NowWithoutZone)
		case r.s.Now != "":
			r.write(r.s.Now)
		case r.d.Name() == "sqlite" && r.s.TimeLayout != "":
			if r.now.IsZero() {
				r.now = time.Now().UTC()
			}

			r.bind(r.now)
		default:
			r.write("CURRENT_TIMESTAMP")
		}
	case qb.CurrentDate:
		switch {
		case e.WithoutZone && r.s.NowWithoutZone != "":
			r.write("CAST(" + r.s.NowWithoutZone + " AS date)")
		case r.s.CurrentDate != "":
			r.write(r.s.CurrentDate)
		default:
			r.write("CURRENT_DATE")
		}
	case qb.Default:
		r.need(DefaultKeyword)
		r.write("DEFAULT")
	case qb.Func:
		r.function(e)
	case qb.Fragment:
		r.fragment(e)
	case qb.Binary:
		r.binary(e)
	case qb.Subquery:
		r.write("(")
		r.related(e.Select, e.Deferred, false)
		r.write(")")
	case qb.Case:
		returned, typed := r.returned, r.s.ValueType != nil && valuer.OnlyParams(e)
		r.returned = false

		result := func(e qb.Expr) {
			if typed {
				e = r.typedValue(e, returned)
			}

			_, isCase := e.(qb.Case)
			r.returned = returned && isCase

			r.decimalValue(e)
		}

		r.write("CASE")

		for _, w := range e.Whens {
			r.write(" WHEN ")
			r.cond(w.If)
			r.write(" THEN ")
			result(w.Then)
		}

		if e.Else != nil {
			r.write(" ELSE ")
			result(e.Else)
		}

		r.write(" END")
	case qb.Collate:
		r.expr(e.Value)
		r.write(" COLLATE ")

		if !r.s.BareCollation {
			r.quote(e.Collation)

			return
		}

		if !bareName(e.Collation) {
			if r.err == nil {
				r.err = fmt.Errorf(
					"ant: collation %q is not a name %s takes",
					e.Collation,
					r.d.Name(),
				)
			}

			return
		}

		r.write(e.Collation)
	case qb.Cast:
		if e.Enum && r.s.NoEnumTypes || e.Untyped && r.valueType(e.Value, true) == "" {
			r.expr(e.Value)

			return
		}

		r.write("CAST(")
		r.expr(e.Value)
		r.write(" AS ")

		if e.Enum {
			r.quote(e.Type)
		} else {
			r.write(e.Type)
		}

		r.write(")")
	case qb.Row:
		r.write("(")
		list(r, e.Values, r.expr)
		r.write(")")
	case qb.Exists:
		if r.s.NoBooleans {
			r.write("CASE WHEN ")
			r.cond(e)
			r.write(" THEN 1 ELSE 0 END")

			return
		}

		r.cond(e)
	case qb.JSONValue:
		r.jsonValue(e)
	case qb.JSONLength:
		r.jsonLength(e)
	default:
		r.fail("expression", e)
	}
}

// typedValue returns a bound value with a cast to its type, if it needs one.
func (r *renderer) typedValue(e qb.Expr, returned bool) qb.Expr {
	if name := r.valueType(e, returned); name != "" {
		return qb.Cast{Value: e, Type: name}
	}

	return e
}

// valueType returns the type that Syntax.ValueType gives a bound value, or "" if
// it needs none or e is not one.
func (r *renderer) valueType(e qb.Expr, returned bool) string {
	p, ok := qb.ParamOf(e)
	if !ok || r.s.ValueType == nil {
		return ""
	}

	return r.s.ValueType(p.Value, returned)
}

func (r *renderer) function(f qb.Func) {
	name := f.Name
	if renamed, ok := r.s.Functions[name]; ok {
		name = renamed
	}

	before, after := name+"(", ")"

	count := r.s.CharLength

	if f.Fixed != nil && *f.Fixed && r.s.FixedCharLength != "" {
		count = r.s.FixedCharLength
	}

	if f.Chars && count != "" {
		before, after, _ = strings.Cut(count, "?")
	}

	r.write(before)

	if f.Distinct {
		r.write("DISTINCT ")
	}

	// The average of whole numbers has a fraction everywhere but where AVG
	// gives back its argument's type.
	float := r.s.FloatAvg && f.Name == "AVG"
	if float {
		r.write("CAST(")
	}

	switch {
	case len(f.Filter) > 0 && r.s.NoFilter:
		r.filtered(f)
	case f.Name == "COALESCE":
		list(r, f.Args, r.decimalValue)
	default:
		list(r, f.Args, r.expr)
	}

	if float {
		r.write(" AS FLOAT)")
	}

	r.write(after)

	if len(f.Filter) > 0 && !r.s.NoFilter {
		r.write(" FILTER (WHERE ")
		r.joined(f.Filter, " AND ", "1 = 1")
		r.write(")")
	}

	if f.Over != nil {
		r.write(" OVER (")

		if len(f.Over.PartitionBy) > 0 {
			r.write("PARTITION BY ")
			list(r, f.Over.PartitionBy, r.expr)
		}

		if len(f.Over.OrderBy) > 0 {
			if len(f.Over.PartitionBy) > 0 {
				r.write(" ")
			}

			r.write("ORDER BY ")
			list(r, f.Over.OrderBy, r.order)
		} else if r.s.OffsetFetch && f.Name == "ROW_NUMBER" {
			// SQL Server refuses to number rows in no order, as it refuses to
			// page them.
			if len(f.Over.PartitionBy) > 0 {
				r.write(" ")
			}

			r.write("ORDER BY (SELECT NULL)")
		}

		r.write(")")
	}
}

// filtered writes an aggregate's argument for a database with no FILTER. A CASE
// with no ELSE gives NULL for other rows, and aggregates skip NULL, so the two
// mean the same.
func (r *renderer) filtered(f qb.Func) {
	r.write("CASE WHEN ")
	r.joined(f.Filter, " AND ", "1 = 1")
	r.write(" THEN ")

	if len(f.Args) == 1 && f.Args[0] == (qb.Star{}) {
		r.write("1")
	} else {
		list(r, f.Args, r.expr)
	}

	r.write(" END")
}

func (r *renderer) fragment(f qb.Fragment) {
	if f.Needs != "" {
		r.need(Feature(f.Needs))
	}

	// Raw SQL cannot be read, so naming the table counts as maybe reading it,
	// where a subquery can: outside one, the name only qualifies a column.
	if w := r.writing; w != nil && namesTable(f.SQL, w.Name) &&
		(r.nested > 0 || namesTable(f.SQL, "select")) {
		r.maybe = true
	}

	if r.assigned != nil {
		r.noteText(f.SQL)
	}

	esc := lexis(r.d)

	// With arguments, each ? outside a quoted region takes one, and the counts
	// must match: a ? left over would reach the database as a syntax error far
	// from its cause, or take a value meant for a later one. With none, as for
	// PostgreSQL's jsonb ? operator, every ? is written as it is.
	if marks := fragmentMarks(f.SQL, esc); len(f.Args) > 0 && marks != len(f.Args) {
		if r.err == nil {
			r.err = fmt.Errorf(
				"ant: SQL fragment %q has %d ? marks and %d arguments",
				f.SQL,
				marks,
				len(f.Args),
			)
		}

		return
	}

	args := f.Args

	for i := 0; i < len(f.SQL); {
		if end := skipQuoted(f.SQL, i, esc); end > i {
			r.write(f.SQL[i:end])
			i = end

			continue
		}

		if f.SQL[i] == '?' && len(args) > 0 {
			r.expr(args[0])
			args = args[1:]
		} else {
			r.sql.WriteByte(f.SQL[i])
		}

		i++
	}
}

// fragmentMarks counts the ? marks of raw SQL outside quoted regions.
func fragmentMarks(text string, esc *Syntax) int {
	n := 0

	for i := 0; i < len(text); {
		if end := skipQuoted(text, i, esc); end > i {
			i = end

			continue
		}

		if text[i] == '?' {
			n++
		}

		i++
	}

	return n
}

// namesTable reports whether raw SQL names table, in any case, as MySQL reads
// it: as a whole word, or quoted in backticks, whatever schema qualifies it,
// since telling a schema from whatever else comes before a dot would take
// parsing the SQL. A name inside a string literal or a comment does not count. How MySQL splits SQL into literals depends on the
// SQL mode, which the renderer does not know: a backslash escapes a quote unless
// NO_BACKSLASH_ESCAPES is set, and ANSI_QUOTES makes double quotes a name rather
// than a string. So the SQL is read in every mode, and a name found in any of
// them counts. Wrapping a subquery that did not need it costs a derived table,
// and missing one fails the write with error 1093.
func namesTable(q, table string) bool {
	for _, backslash := range []bool{true, false} {
		for _, ansiQuotes := range []bool{true, false} {
			if namesTableIn(q, table, backslash, ansiQuotes) {
				return true
			}
		}
	}

	return false
}

// namesTableIn is namesTable in one SQL mode. Its comments are MySQL's: # and
// -- to the end of the line, where -- needs a space or a control character
// after it, and /* */, except that /*! */ holds SQL that MySQL runs, so that is
// read on, past the version it may start with.
func namesTableIn(q, table string, backslash, ansiQuotes bool) bool {
	word := func(c byte) bool {
		return isNameByte(c, false) || c == '$' || c >= 0x80
	}

	lineEnd := func(i int) int {
		if end := strings.IndexByte(q[i:], '\n'); end >= 0 {
			return i + end
		}

		return len(q)
	}

	for i := 0; i < len(q); {
		c := q[i]
		rest := q[i:]

		switch {
		case c == '`' || (c == '"' && ansiQuotes):
			name, end := mysqlQuoted(q, i, false)
			if strings.EqualFold(name, table) {
				return true
			}

			i = end
		case c == '\'' || c == '"':
			_, i = mysqlQuoted(q, i, backslash)
		case c == '#':
			i = lineEnd(i)
		case strings.HasPrefix(rest, "--") && (len(rest) == 2 || rest[2] <= ' '):
			i = lineEnd(i)
		case strings.HasPrefix(rest, "/*!"):
			i += len("/*!")

			// A version may come first, of five digits, which MySQL 8.4 reads,
			// or six, as a later version may, and the SQL may follow it with no
			// space between. Both are read, as either may be the server's.
			digits := 0
			for i+digits < len(q) && '0' <= q[i+digits] && q[i+digits] <= '9' {
				digits++
			}

			for _, version := range []int{5, 6} {
				j := i + version
				if version > digits || j == len(q) || !word(q[j]) {
					continue
				}

				end := j
				for end < len(q) && word(q[end]) {
					end++
				}

				if strings.EqualFold(q[j:end], table) {
					return true
				}
			}

			if digits >= 5 {
				i += 5
			}
		case strings.HasPrefix(rest, "/*"):
			if end := strings.Index(rest[2:], "*/"); end >= 0 {
				i += 2 + end + 2
			} else {
				i = len(q)
			}
		case word(c):
			j := i + 1

			for j < len(q) && word(q[j]) {
				j++
			}

			if strings.EqualFold(q[i:j], table) {
				return true
			}

			i = j
		default:
			i++
		}
	}

	return false
}

// mysqlQuoted reads the quoted text that starts at q[i], and returns it and the
// index after its closing quote. A doubled quote stands for one, and with
// backslash, a backslash takes the character after it as it is.
func mysqlQuoted(q string, i int, backslash bool) (string, int) {
	quote := q[i]

	var text strings.Builder

	for j := i + 1; j < len(q); j++ {
		switch {
		case backslash && q[j] == '\\' && j+1 < len(q):
			j++
		case q[j] == quote && j+1 < len(q) && q[j+1] == quote:
			j++
		case q[j] == quote:
			return text.String(), j + 1
		}

		text.WriteByte(q[j])
	}

	return text.String(), len(q)
}

// binary writes arithmetic, and keeps arithmetic on integers integer
// arithmetic on each database (IntegerDiv, CastIntegers), and a division of
// decimals from becoming one (FloatDiv).
func (r *renderer) binary(e qb.Binary) {
	op := " " + e.Op + " "

	if e.Integer && e.Op == "/" {
		switch r.s.IntegerDiv {
		case "DIV":
			op = " DIV "
		case "div":
			r.write("div(")
			r.expr(e.Left)
			r.write(", ")
			r.operand(e, e.Right)
			r.write(")")

			return
		}
	}

	r.write("(")

	if e.Op == "/" && !e.Integer && r.s.FloatDiv {
		r.write("CAST(")
		r.expr(e.Left)
		r.write(" AS REAL)")
	} else {
		r.operand(e, e.Left)
	}

	r.write(op)
	r.operand(e, e.Right)
	r.write(")")
}

// operand writes one side of e, a bound integer cast where CastIntegers asks and a bound
// decimal where FloatText does.
func (r *renderer) operand(e qb.Binary, x qb.Expr) {
	// A division is rounded in any type, and a decimal's keeps fewer digits than a float's.
	if r.s.FloatText && e.Op != "/" {
		// No wider than the value: the digits of both sides add up in a product, and
		// the database has room for so many.
		whole, fraction, ok := r.boundDecimal(x)
		if ok && whole+fraction <= 65 && fraction <= 38 {
			x = qb.Cast{
				Value: x,
				Type:  fmt.Sprintf("decimal(%d,%d)", max(whole+fraction, 1), fraction),
			}
		}
	}

	p, ok := qb.ParamOf(x)
	if !e.Integer || !r.s.CastIntegers || !ok {
		r.expr(x)

		return
	}

	v := p.Value
	if secret, ok := v.(qb.Secret); ok {
		v = secret.V
	}

	kind := "SIGNED"

	if n := reflect.Indirect(reflect.ValueOf(v)); n.CanUint() && n.Uint() > math.MaxInt64 {
		kind = "UNSIGNED"
	}

	r.write("CAST(")
	r.expr(x)
	r.write(" AS " + kind + ")")
}

func (r *renderer) selected(s qb.Selected) {
	if s.Whole && r.s.StoresFractions {
		r.rounded(s.Alias)
	} else {
		r.expr(s.Value)
	}

	if s.Alias != "" {
		r.write(" AS ")
		r.quote(s.Alias)
	}
}

// part returns the conditions that pick a part of a table, without a Lazy one
// that turned out to match every row. The others are built here, once, since a
// condition may not be built again as it is written.
func (r *renderer) part(conds []qb.Cond) []qb.Cond {
	out := make([]qb.Cond, 0, len(conds))

	for _, c := range conds {
		// A keyed one is a model's filter, whose key the renderer must see.
		if lazy, ok := c.(qb.Lazy); ok && lazy.Key == nil {
			built, err := r.build(lazy)
			if err != nil {
				if r.err == nil {
					r.err = err
				}

				return out
			}

			if built == nil {
				continue
			}

			c = built
		}

		out = append(out, c)
	}

	return out
}

// exceptAlias names the derived table that CopyExcept adds.
const exceptAlias = "ant_except"

func isExcept(s qb.SetOp) bool { return s.Kind == "EXCEPT" }

func (r *renderer) source(s qb.Source) {
	if s.Sub != nil && s.Table != nil {
		where := r.part(s.Sub.Where)

		if len(where) == 0 {
			s.Sub = nil
		} else {
			sub := *s.Sub
			sub.Where = where
			s.Sub = &sub
		}
	}

	switch {
	case s.Joined != nil:
		r.write("(")
		r.source(s.Joined.From)

		for _, j := range s.Joined.Joins {
			r.join(j)
		}

		r.write(")")
	case s.Sub != nil:
		read := r.read

		r.write("(")

		if r.s.CopyExcept && slices.ContainsFunc(s.Sub.Sets, isExcept) {
			r.write("SELECT * FROM (")
			r.selectStmt(s.Sub)
			r.write(") AS ")
			r.quote(exceptAlias)
			r.write(" LIMIT " + r.s.Unlimited)
		} else {
			r.selectStmt(s.Sub)
		}

		r.write(")")
		r.derived(read)
	case s.Name != "":
		// A name may be the written table itself, or a CTE, which may read it.
		if r.writing != nil && strings.EqualFold(s.Name, r.writing.Name) {
			r.maybe = true
		}

		key, keyed := r.keyed[strings.ToLower(s.Name)]
		if !keyed {
			r.quote(s.Name)

			break
		}

		r.keyedSource(s.Name, key)

		if s.Alias == "" {
			r.write(" AS ")
			r.quote(s.Name)
		}
	case s.Raw != nil:
		r.write("(")
		r.fragment(*s.Raw)
		r.write(")")
	case s.Values != nil && r.s.ValuesUnion:
		r.valuesUnion(s.Values)
	case s.Values != nil:
		r.write("(VALUES ")
		r.typedNulls(s.Values)

		list(r, s.Values.Rows, func(row []qb.Expr) {
			r.write("(")
			list(r, row, r.expr)
			r.write(")")
		})

		r.write(")")
	default:
		r.table(s.Table)
	}

	if s.Alias != "" {
		r.write(" AS ")
		r.quote(s.Alias)
	}

	if s.Values != nil && !r.s.ValuesUnion {
		r.write(" (")
		list(r, s.Values.Columns, r.quote)
		r.write(")")
	}
}

// typedNulls writes the first row of a VALUES list with Like: the columns of a
// NULL row of that table. PostgreSQL gives each column of a VALUES list the type
// its typed values have, so the bound ones after it get the type they would get if
// assigned to the table's column, whatever that is in the database. A cast to a
// name without a schema finds a built-in type before the table's, so the columns
// of a table that shares its name with one are read from the table itself, which
// needs SELECT on them (#625).
func (r *renderer) typedNulls(v *qb.Values) {
	if v.Like == nil || r.s.UntypedValues {
		return
	}

	builtin := v.Like.Schema == "" && isBuiltinType(v.Like.Name)

	r.write("(")

	list(r, v.Of, func(column string) {
		if builtin {
			r.write("(SELECT ")
			r.quote(column)
			r.write(" FROM ")
			r.table(v.Like)
			r.write(" LIMIT 0)")

			return
		}

		r.write("(NULL::")
		r.table(v.Like)
		r.write(").")
		r.quote(column)
	})

	r.write("), ")
}

// valuesUnion writes VALUES rows as SELECTs, the first of which names the columns.
func (r *renderer) valuesUnion(v *qb.Values) {
	r.write("(")

	for i, row := range v.Rows {
		if i > 0 {
			r.write(" UNION ALL ")
		}

		r.write("SELECT ")

		for j, value := range row {
			if j > 0 {
				r.write(", ")
			}

			r.expr(value)

			if i == 0 {
				r.write(" AS ")
				r.quote(v.Columns[j])
			}
		}
	}

	r.write(")")
}

var joinWords = map[qb.JoinKind]string{
	qb.InnerJoin: " JOIN ",
	qb.LeftJoin:  " LEFT JOIN ",
	qb.RightJoin: " RIGHT JOIN ",
	qb.FullJoin:  " FULL JOIN ",
	qb.CrossJoin: " CROSS JOIN ",
}

func (r *renderer) join(j qb.Join) {
	if j.Kind == qb.FullJoin {
		r.need(FullJoin)
	}

	// A filtered Cartesian product is an inner join. Some dialects
	// reject an ON clause after CROSS JOIN.
	if j.Kind == qb.CrossJoin && len(j.On) > 0 {
		j.Kind = qb.InnerJoin
	}

	r.write(joinWords[j.Kind])

	if j.Lateral {
		r.need(LateralJoin)
		r.write("LATERAL ")
	}

	r.source(j.Source)

	switch {
	case len(j.Using) > 0:
		r.write(" USING (")
		list(r, j.Using, r.quote)
		r.write(")")
	case len(j.On) > 0:
		r.write(" ON ")
		r.joined(j.On, " AND ", "1 = 1")
	case j.Kind != qb.CrossJoin:
		r.write(" ON 1 = 1")
	}
}

func safeComment(s string) string {
	var b strings.Builder

	b.Grow(len(s))

	for i := 0; i < len(s); i++ {
		if i > 0 && (s[i-1] == '/' && s[i] == '*' || s[i-1] == '*' && s[i] == '/') {
			b.WriteByte(' ')
		}

		b.WriteByte(s[i])
	}

	return b.String()
}

func (r *renderer) selectStmt(s *qb.Select) {
	// An enclosing SELECT's grouping is not this one's, and comes back after it.
	outer, grouped := r.grouped, r.grouping(s)
	r.grouped = nil
	r.nested++

	defer func() {
		r.grouped = outer
		r.nested--
	}()

	hint := ""

	if s.Hint != "" {
		hint = "/*+ " + safeComment(s.Hint) + " */ "
	}

	if !r.s.HintInSelect {
		r.write(hint)
	}

	if s.Comment != "" {
		r.write("/* " + safeComment(s.Comment) + " */ ")
	}

	if len(s.With) > 0 {
		if s != r.top {
			r.need(SubqueryWith)
		}

		r.write("WITH ")

		if s.Recursive && !r.s.RecursiveUnionAll {
			r.write("RECURSIVE ")
		}

		keyed := r.keyed

		defer func() { r.keyed = keyed }()

		list(r, s.With, func(c qb.CTE) {
			r.quote(c.Name)
			r.write(" AS (")

			if !s.Recursive || !r.s.RecursiveUnionAll || len(c.Key) == 0 {
				r.selectStmt(c.Select)
				r.write(")")

				return
			}

			r.paths(c)
			r.write(")")

			// Only after its own members, which must read every row they reach.
			r.keyed = maps.Clone(r.keyed)

			if r.keyed == nil {
				r.keyed = map[string][]string{}
			}

			r.keyed[strings.ToLower(c.Name)] = c.Key
		})

		r.write(" ")
	}

	r.write("SELECT ")

	if r.s.HintInSelect {
		r.write(hint)
	}

	if s.Distinct {
		r.write("DISTINCT ")
	}

	r.grouped = grouped

	// Not with list, as a function that holds s is one more allocation for each
	// query.
	for i, c := range s.Columns {
		if i > 0 {
			r.write(", ")
		}

		// A set operation may give the column the type of another SELECT's.
		_, isCase := c.Value.(qb.Case)
		r.returned = isCase && s == r.top && len(s.Sets) == 0

		r.selected(c)
	}

	r.grouped = nil

	if s.From.Table != nil || s.From.Sub != nil || s.From.Name != "" || s.From.Raw != nil ||
		s.From.Values != nil || s.From.Joined != nil {
		r.write(" FROM ")
		r.source(s.From)
	}

	for _, j := range s.Joins {
		r.join(j)
	}

	r.where(s.Where)

	r.grouped = grouped

	if len(s.GroupBy) > 0 {
		r.write(" GROUP BY ")

		list(r, s.GroupBy, func(e qb.Expr) {
			if grouped != nil && !grouped.numbered {
				if at := grouped.position(
					e,
				); at > 0 &&
					slices.ContainsFunc(grouped.exprs, func(x qb.Expr) bool {
						return reflect.DeepEqual(x, e)
					}) {
					r.write(strconv.Itoa(at))

					return
				}
			}

			r.expr(e)
		})
	}

	if grouped != nil {
		grouped.named = true
	}

	if len(s.Having) > 0 {
		r.write(" HAVING ")
		r.joined(s.Having, " AND ", "1 = 1")
	}

	r.grouped = nil

	for _, set := range s.Sets {
		r.write(" " + set.Kind + " ")

		if set.All {
			r.write("ALL ")
		}

		if r.s.BareSets {
			r.selectStmt(set.Select)

			continue
		}

		r.write("(")
		r.selectStmt(set.Select)
		r.write(")")
	}

	if len(s.Order) > 0 && r.ordered(s) {
		if s.Distinct && slices.ContainsFunc(s.Order, r.movesNulls) {
			r.need(DistinctNullsOrder)
		}

		r.write(" ORDER BY ")

		r.grouped = grouped
		list(r, s.Order, r.order)
		r.grouped = nil
	}

	r.paging(s)

	if s.Lock != nil {
		r.need(RowLocks)

		if r.err == nil && !r.lockable(s, *s.Lock) {
			r.err = errLocksNothing
		}

		if s.Lock.Mode == "SHARE" && r.s.LockInShareMode {
			r.write(" LOCK IN SHARE MODE")
		} else {
			if s.Lock.Mode == "SHARE" {
				r.need(ShareLocks)
			}

			r.write(" FOR " + s.Lock.Mode)
		}

		if s.Lock.Of != "" && !r.s.NoLockOf {
			r.write(" OF ")
			r.quote(s.Lock.Of)
		}

		switch {
		case s.Lock.NoWait:
			r.write(" NOWAIT")
		case s.Lock.SkipLocked:
			r.write(" SKIP LOCKED")
		}
	}

	// The paths end every cycle, so the recursion needs no limit but the depth
	// of the data, which SQL Server caps at 100 unless told otherwise.
	if s == r.top && r.unbounded {
		r.write(" OPTION (MAXRECURSION 0)")
	}
}

var errLocksNothing = fmt.Errorf(
	"%w: a row lock on a CTE, set operation or derived table does not hold the rows it reads: "+
		"lock the query it reads, as in From(q.ForUpdate()), "+
		"or read the keys and then lock with Where(ant.In(...)).ForUpdate()",
	errs.ErrUnsupported,
)

// lockable reports whether lock, written after s, holds the rows that s reads. No
// database carries one into a CTE, and those that carry it into a derived table
// say so with LocksDerived. On the others the derived table can hold the same
// lock itself. After a set operation the lock is not on the rows of s: MySQL
// locks those of the last member. What raw SQL reads is unknown, so it counts as
// a derived table that can be locked. The joined rows of a RIGHT or FULL join are
// ones s reads in their own right, and a model with a filter is joined there as a
// derived table.
func (r *renderer) lockable(s *qb.Select, lock qb.Lock) bool {
	from := s.From

	for _, j := range s.Joins {
		if (j.Kind == qb.RightJoin || j.Kind == qb.FullJoin) && j.Source.Sub != nil &&
			!r.s.LocksDerived && !holds(j.Source.Sub, lock) {
			return false
		}
	}

	switch {
	case len(s.Sets) > 0, from.Name != "", from.Values != nil:
		return false
	case from.Sub != nil:
		return (holds(from.Sub, lock) || r.s.LocksDerived) && r.lockable(from.Sub, lock)
	case from.Raw != nil:
		return r.s.LocksDerived
	default:
		return true
	}
}

// holds reports whether s takes lock itself.
func holds(s *qb.Select, lock qb.Lock) bool { return s.Lock != nil && *s.Lock == lock }

// pathColumn carries a row's path in a CTE written by paths, and onceColumn
// numbers the rows of one key where it is read.
const (
	pathColumn = "ant_path"
	onceColumn = "ant_n"
)

// paths writes a recursive CTE for a database that joins the members of one only
// with UNION ALL, as SQL Server does, so that it gives what UNION would. Each
// member also selects the path of keys that reached its row, and a member that
// reads the CTE skips a row whose key is on the path already, which ends a
// cycle. A row reached by two paths, as from two starting rows, is read once,
// by keyedSource.
func (r *renderer) paths(c qb.CTE) {
	r.unbounded = true

	anchor := *c.Select
	anchor.Sets = nil

	anchor.Columns = append(slices.Clip(anchor.Columns), qb.Selected{
		Value: startPath(&anchor, c.Key),
		Alias: pathColumn,
	})

	r.selectStmt(&anchor)

	for _, set := range c.Select.Sets {
		member := *set.Select
		member.Columns = slices.Clip(member.Columns)

		if !reads(&member, c.Name) {
			member.Columns = append(member.Columns, qb.Selected{Value: startPath(&member, c.Key)})
		} else {
			key := keyText(&member, c.Key)
			path := qb.Column{Alias: c.Name, Name: pathColumn}

			member.Columns = append(member.Columns, qb.Selected{
				Value: qb.Fragment{
					SQL:  "CAST(CONCAT(?, ?, '/') AS varchar(max))",
					Args: []qb.Expr{path, key},
				},
			})

			member.Where = append(slices.Clip(member.Where), qb.Fragment{
				SQL:  "CHARINDEX(CONCAT('/', ?, '/'), ?) = 0",
				Args: []qb.Expr{key, path},
			})
		}

		r.write(" " + set.Kind + " ")

		if set.All || set.Kind == "UNION" {
			r.write("ALL ")
		}

		if r.s.BareSets {
			r.selectStmt(&member)

			continue
		}

		r.write("(")
		r.selectStmt(&member)
		r.write(")")
	}
}

// startPath is the path of a row that starts a recursive CTE written by paths.
func startPath(s *qb.Select, key []string) qb.Expr {
	return qb.Fragment{
		SQL:  "CAST(CONCAT('/', ?, '/') AS varchar(max))",
		Args: []qb.Expr{keyText(s, key)},
	}
}

// keyText is the text of the key of s's row on a path: the bytes of each column
// in hex, in which neither separator can occur.
func keyText(s *qb.Select, key []string) qb.Expr {
	from := s.From.Alias

	switch {
	case from != "":
	case s.From.Table != nil:
		from = s.From.Table.Name
	default:
		from = s.From.Name
	}

	var sql strings.Builder

	args := make([]qb.Expr, len(key))

	for i, column := range key {
		if i > 0 {
			sql.WriteString(", ':', ")
		}

		sql.WriteString("CONVERT(varchar(max), CAST(? AS varbinary(max)), 2)")

		args[i] = qb.Column{Alias: from, Name: column}
	}

	return qb.Fragment{SQL: sql.String(), Args: args}
}

// reads reports whether s reads the CTE named name, as a recursive member does.
func reads(s *qb.Select, name string) bool {
	if strings.EqualFold(s.From.Name, name) {
		return true
	}

	return slices.ContainsFunc(s.Joins, func(j qb.Join) bool {
		return strings.EqualFold(j.Source.Name, name)
	})
}

// keyedSource writes a read of a CTE written by paths, which may hold a row once
// for each path that reached it, keeping one row per key.
func (r *renderer) keyedSource(name string, key []string) {
	r.write("(SELECT * FROM (SELECT *, ROW_NUMBER() OVER (PARTITION BY ")
	list(r, key, r.quote)
	r.write(" ORDER BY (SELECT NULL)) AS ")
	r.quote(onceColumn)
	r.write(" FROM ")
	r.quote(name)
	r.write(") AS ")
	r.quote(name)
	r.write(" WHERE ")
	r.quote(onceColumn)
	r.write(" = 1)")
}

// ordered reports whether s's ORDER BY is written. A database with NoNestedOrder
// refuses one in a subquery, derived table or CTE with no paging, where it
// cannot change which rows s yields, so there it is left out.
func (r *renderer) ordered(s *qb.Select) bool {
	return !r.s.NoNestedOrder || s == r.top || s == r.rows || s.Limit != nil || s.Offset != nil
}

// movesNulls reports whether o places NULLs where a database with NoNullsOrder
// does not put them itself, below every value.
func (r *renderer) movesNulls(o qb.Order) bool {
	return r.s.NoNullsOrder &&
		(o.Nulls == qb.NullsLast && !o.Desc || o.Nulls == qb.NullsFirst && o.Desc)
}

func (r *renderer) paging(s *qb.Select) {
	switch {
	case s.Limit == nil && s.Offset == nil:
	case r.s.OffsetFetch:
		// Under DISTINCT an ORDER BY item must be in the select list, which
		// (SELECT NULL) is not, so the first column orders the rows instead.
		switch {
		case len(s.Order) > 0:
		case s.Distinct:
			r.write(" ORDER BY 1")
		default:
			r.write(" ORDER BY (SELECT NULL)")
		}

		r.write(" OFFSET ")

		if s.Offset != nil {
			r.bind(*s.Offset)
		} else {
			r.write("0")
		}

		r.write(" ROWS")

		if s.Limit != nil {
			r.write(" FETCH NEXT ")
			r.bind(*s.Limit)
			r.write(" ROWS ONLY")
		}
	default:
		if s.Limit != nil {
			r.write(" LIMIT ")
			r.bind(*s.Limit)
		} else if r.s.Unlimited != "" {
			r.write(" LIMIT " + r.s.Unlimited)
		}

		if s.Offset != nil {
			r.write(" OFFSET ")
			r.bind(*s.Offset)
		}
	}
}

func (r *renderer) order(o qb.Order) {
	if r.s.NoNullsOrder {
		if r.movesNulls(o) {
			r.write("CASE WHEN ")
			r.expr(o.Value)

			if o.Nulls == qb.NullsFirst {
				r.write(" IS NULL THEN 0 ELSE 1 END, ")
			} else {
				r.write(" IS NULL THEN 1 ELSE 0 END, ")
			}
		}

		o.Nulls = qb.NullsDefault
	}

	r.expr(o.Value)

	if o.Desc {
		r.write(" DESC")
	}

	switch o.Nulls {
	case qb.NullsFirst:
		r.write(" NULLS FIRST")
	case qb.NullsLast:
		r.write(" NULLS LAST")
	}
}

func (r *renderer) assignments(set []qb.Assignment) {
	list(r, set, func(a qb.Assignment) {
		r.quote(a.Column)
		r.write(" = ")
		r.assignedValue(a)
	})
}

// assignedValue writes the value of an assignment. One to round is named by a
// subquery first, so that it is computed once.
func (r *renderer) assignedValue(a qb.Assignment) {
	if !a.Whole || !r.s.StoresFractions {
		r.expr(a.Value)

		return
	}

	r.write("(SELECT ")
	r.rounded(wholeAlias)
	r.write(" FROM (SELECT ")
	r.expr(a.Value)
	r.write(" AS ")
	r.quote(wholeAlias)
	r.write("))")
}

// wholeAlias names a value that assignedValue rounds.
const wholeAlias = "ant_n"

// rounded writes the column name, rounded to an integer if it is a float. An
// integer is left as it is, since ROUND makes it a float, which holds no more
// than 53 bits of it.
func (r *renderer) rounded(name string) {
	r.write("CASE typeof(")
	r.quote(name)
	r.write(") WHEN 'real' THEN CAST(ROUND(")
	r.quote(name)
	r.write(") AS INTEGER) ELSE ")
	r.quote(name)
	r.write(" END")
}

func (r *renderer) returning(items []qb.Selected) {
	if len(items) > 0 && !r.s.Output {
		r.write(" RETURNING ")
		list(r, items, r.selected)
	}
}

// output writes returned columns where OUTPUT goes, before a statement's rows or
// conditions. Row is INSERTED or DELETED.
func (r *renderer) output(items []qb.Selected, row string) {
	if len(items) == 0 || !r.s.Output {
		return
	}

	r.write(" OUTPUT ")

	list(r, items, func(s qb.Selected) {
		column, ok := s.Value.(qb.Column)
		if !ok {
			r.fail("returned value", s.Value)

			return
		}

		r.write(row + ".")
		r.quote(column.Name)

		if s.Alias != "" {
			r.write(" AS ")
			r.quote(s.Alias)
		}
	})
}

func (r *renderer) insert(s *qb.Insert) {
	// Room for a value in every cell, so that a large INSERT does not grow its
	// arguments step by step.
	if r.args == nil && len(s.Rows) > 1 {
		r.args = make([]any, 0, len(s.Rows)*len(s.Columns))
	}

	if len(s.Returning) > 0 {
		r.need(ReturningInsert)
	}

	r.write("INSERT INTO ")
	r.table(s.Table)

	if len(s.Columns) > 0 {
		r.write(" (")
		list(r, s.Columns, r.quote)
		r.write(")")
	}

	r.output(s.Returning, "INSERTED")

	switch {
	case s.From != nil:
		r.write(" ")
		r.rows = r.insertSelect(s)
		r.selectStmt(r.rows)
	case len(s.Rows) > 0 && r.updateReadsTable(s):
		r.rowsSelect(s.Rows)
	case len(s.Rows) == 0 && r.s.EmptyValues:
		r.write(" VALUES ()")
	case len(s.Rows) == 0:
		r.write(" DEFAULT VALUES")
	default:
		r.write(" VALUES ")

		list(r, s.Rows, func(row []qb.Expr) {
			r.write("(")
			list(r, row, r.expr)
			r.write(")")
		})
	}

	if s.Conflict != nil {
		r.conflict(s)
	}

	r.returning(s.Returning)
}

// insertSelect returns the SELECT of an INSERT ... SELECT, ready for a conflict
// clause after it. SQLite reads the ON of an ON CONFLICT that follows a FROM as
// a join's, so a SELECT with no WHERE gets one that every row meets. MySQL and
// MariaDB see the SELECT's columns in ON DUPLICATE KEY UPDATE, where one named
// as the table's is ambiguous, so the rows come from a derived table whose
// columns have names of their own, as rowsSelect gives them. A database that would
// store a fraction in an integer column rounds the rows of a derived table too: the
// value may be an aggregate, which a subquery around it alone would compute over its
// own rows.
func (r *renderer) insertSelect(s *qb.Insert) *qb.Select {
	if r.s.StoresFractions && slices.ContainsFunc(s.From.Columns, func(c qb.Selected) bool {
		return c.Whole
	}) {
		return roundedRows(s)
	}

	switch {
	case s.Conflict == nil:
		return s.From
	case r.s.DuplicateKey:
		inner := *s.From
		inner.Columns = make([]qb.Selected, len(s.From.Columns))

		for i, c := range s.From.Columns {
			inner.Columns[i] = qb.Selected{Value: c.Value, Alias: fmt.Sprintf("ant_c%d", i+1)}
		}

		return &qb.Select{
			Columns: []qb.Selected{{Value: qb.Star{}}},
			From:    qb.Source{Sub: &inner, Alias: "ant_rows"},
		}
	case len(s.From.Where) > 0:
		return s.From
	}

	from := *s.From
	from.Where = []qb.Cond{qb.Fragment{SQL: "1 = 1"}}

	return &from
}

// roundedRows returns a SELECT that reads the rows of s from a derived table and
// rounds the columns marked Whole.
func roundedRows(s *qb.Insert) *qb.Select {
	inner := *s.From
	inner.Columns = slices.Clone(s.From.Columns)

	outer := &qb.Select{
		Columns: make([]qb.Selected, len(inner.Columns)),
		From:    qb.Source{Sub: &inner, Alias: rowsAlias},
	}

	for i, c := range inner.Columns {
		outer.Columns[i] = qb.Selected{
			Value: qb.Column{Name: c.Alias},
			Alias: c.Alias,
			Whole: c.Whole,
		}

		inner.Columns[i].Whole = false
	}

	if s.Conflict != nil {
		outer.Where = []qb.Cond{qb.Fragment{SQL: "1 = 1"}}
	}

	return outer
}

func (r *renderer) conflict(s *qb.Insert) {
	c := s.Conflict

	if r.err == nil && r.s.Lacks(OnConflict) {
		if !r.s.Lacks(Merge) {
			r.err = fmt.Errorf(
				"%w: %s on %s; use ant.Merge",
				errs.ErrUnsupported,
				OnConflict,
				r.d.Name(),
			)
		} else {
			r.need(OnConflict)
		}
	}

	if r.s.DuplicateKey {
		r.duplicate(s)

		return
	}

	r.write(" ON CONFLICT")

	if len(c.Columns) > 0 {
		r.write(" (")
		list(r, c.Columns, r.quote)
		r.write(")")
		r.where(c.Target)
	}

	if len(c.Set) == 0 {
		r.write(" DO NOTHING")
	} else {
		r.write(" DO UPDATE SET ")
		r.assignments(c.Set)
		r.where(c.Where)
	}
}

// updateReadsTable reports whether the conflict update of s may read the table
// it writes, on a database that refuses that unless the rows come from a SELECT,
// as MySQL does even through a derived table, error 1093. It writes the update
// once to see, and takes the SQL back, keeping what its Lazy conditions built
// for when it is written for real.
func (r *renderer) updateReadsTable(s *qb.Insert) bool {
	if !r.s.WrapSelfReads || !r.s.DuplicateKey || s.Conflict == nil || len(s.Conflict.Set) == 0 {
		return false
	}

	start, args := r.sql.Len(), len(r.args)

	// Inner keeps subqueries from wrapping themselves, which would not help. A
	// subquery there is as good as nested: its raw SQL may read the table.
	r.writing, r.inner, r.read, r.maybe = s.Table, true, false, false
	r.recording, r.lazies = true, nil

	r.duplicateKey = true
	r.assignments(s.Conflict.Set)
	r.duplicateKey = false

	sure, reads := r.read, r.read || r.maybe

	r.sql.Truncate(start)
	r.args = r.args[:args]
	r.writing, r.inner, r.read, r.maybe = nil, false, false, false
	r.recording, r.replay, r.lazies = false, r.lazies, nil

	if !reads {
		return false
	}

	// A SELECT has no DEFAULT. A read that may not be one is left to MySQL.
	for _, row := range s.Rows {
		if slices.ContainsFunc(row, func(e qb.Expr) bool { return e == qb.Default{} }) {
			if sure && r.err == nil {
				r.err = fmt.Errorf(
					"%w: an upsert that reads its own table and leaves a column to its default, on %s",
					errs.ErrUnsupported,
					r.d.Name(),
				)
			}

			return false
		}
	}

	return true
}

// rowsSelect writes the rows of an INSERT as a SELECT from a derived table,
// whose columns have names of their own, so the conflict update reads no column
// of it by mistake.
func (r *renderer) rowsSelect(rows [][]qb.Expr) {
	r.write(" SELECT * FROM (")

	for i, row := range rows {
		if i > 0 {
			r.write(" UNION ALL ")
		}

		r.write("SELECT ")

		for j, value := range row {
			if j > 0 {
				r.write(", ")
			}

			r.expr(value)

			if i == 0 {
				r.write(" AS ")
				r.quote(fmt.Sprintf("ant_c%d", j+1))
			}
		}
	}

	r.write(") AS ant_rows")
}

// duplicate writes an upsert for a database that has no DO NOTHING and no target:
// any unique key triggers it, and setting a column to itself does nothing.
func (r *renderer) duplicate(s *qb.Insert) {
	c := s.Conflict
	if len(c.Where) > 0 {
		r.need(ConflictWhere)
	}

	r.write(" ON DUPLICATE KEY UPDATE ")

	if len(c.Set) == 0 {
		r.quote(s.Columns[0])
		r.write(" = ")
		r.quote(s.Columns[0])

		return
	}

	r.duplicateKey = true
	r.assignConflict(s)
	r.duplicateKey = false
}

// writes renders the values and conditions of a write on table, watching its
// subqueries for reads of table if the database needs them wrapped.
func (r *renderer) writes(table *qb.TableRef, body func()) {
	if r.s.WrapSelfReads {
		r.writing = table

		defer func() { r.writing = nil }()
	}

	body()
}

// related writes the subquery of an Exists or a Subquery, and builds it first if
// it is deferred.
func (r *renderer) related(s *qb.Select, d *qb.Deferred, exists bool) {
	if d == nil {
		r.subquery(s, exists)

		return
	}

	r.deferredSelect(d, func(built *qb.Select) { r.subquery(built, exists) })
}

// deferredSelect builds d and calls write with it, unless it is being written
// already, which would never end.
func (r *renderer) deferredSelect(d *qb.Deferred, write func(built *qb.Select)) {
	if r.err != nil {
		return
	}

	origin := d.Origin()
	if slices.Contains(r.deferred, origin) {
		r.err = fmt.Errorf("%w: cyclic relation condition", errs.ErrBadSchema)

		return
	}

	built, err := d.Build()
	if err != nil {
		r.err = err

		return
	}

	r.deferred = append(r.deferred, origin)

	defer func() { r.deferred = r.deferred[:len(r.deferred)-1] }()

	write(built)
}

// subquery writes the SELECT of IN, EXISTS, or a scalar subquery. MySQL refuses
// an UPDATE or DELETE whose subquery reads the table being written, at any
// depth, but reads a derived table, which it materializes before writing. So
// there such a subquery is wrapped in one, and NO_MERGE keeps the optimizer from
// folding it back in.
func (r *renderer) subquery(s *qb.Select, exists bool) {
	if r.writing == nil || r.inner {
		r.selectStmt(s)

		return
	}

	start, args := r.sql.Len(), len(r.args)
	r.read, r.maybe, r.inner = false, false, true
	r.recording, r.lazies = true, nil

	r.selectStmt(s)

	r.recording = false

	derived, columns := derivable(s, exists)

	switch {
	case !r.read && !r.maybe:
		r.inner, r.lazies = false, nil

		return
	case derived == nil && r.read:
		if r.err == nil {
			r.err = fmt.Errorf(
				"%w: a SELECT * beside other columns, or over a join or a set, that reads the table being written, on %s",
				errs.ErrUnsupported,
				r.d.Name(),
			)
		}

		r.inner, r.lazies = false, nil

		return
	case derived == nil:
		// A read the renderer is not sure of does not refuse a write that may
		// not need the wrapper: the subquery stays as it was written, and if it
		// reads the table, MySQL says so.
		r.inner, r.lazies = false, nil

		return
	}

	// Written again inside the wrapper, which names its columns itself, as IN,
	// EXISTS, and a value read them by position.
	r.sql.Truncate(start)
	r.args = r.args[:args]
	r.replay = r.lazies

	r.apart = true

	r.write("SELECT /*+ NO_MERGE(materialized) */ * FROM (")
	r.selectStmt(derived)

	r.apart = false

	r.write(") AS materialized")

	if columns > 0 {
		r.write("(")

		for i := range columns {
			if i > 0 {
				r.write(", ")
			}

			r.quote(fmt.Sprintf("ant_c%d", i+1))
		}

		r.write(")")
	}

	r.inner, r.replay, r.lazies = false, nil, nil
}

// derivable returns s as a derived table takes it, and how many columns the
// derived table must name itself, or 0 if their own names do. A derived table
// needs unique names, which MySQL makes up for a column with none, from its SQL.
// One column is unique however it is named. Of several, two may share a name,
// or have none the renderer can tell, as an expression or raw SQL has not, and
// then the derived table's own column list, which MySQL takes from 8.0.19,
// names them.
// The subquery keeps its select list either way, so what refers to a column by
// name, as ORDER BY and HAVING can, still finds the same one. A star cannot be
// counted. In EXISTS its columns matter only to what reads them, so
// SELECT * there becomes SELECT 1 unless grouping, ordering, an offset, or a set
// reads the columns. A star over one table is left as it is, with the table's
// names, which are unique. One beside other columns, or over a join or a set,
// may name a column twice, which a derived table refuses, so that is nil.
func derivable(s *qb.Select, exists bool) (*qb.Select, int) {
	star := func(c qb.Selected) bool {
		_, ok := c.Value.(qb.Star)

		return ok
	}

	if !slices.ContainsFunc(s.Columns, star) {
		if len(s.Columns) < 2 {
			return s, 0
		}

		seen := map[string]bool{}

		for _, c := range s.Columns {
			name := strings.ToLower(c.Alias)

			if column, ok := c.Value.(qb.Column); ok && name == "" {
				name = strings.ToLower(column.Name)
			}

			if name == "" || seen[name] {
				return s, len(s.Columns)
			}

			seen[name] = true
		}

		return s, 0
	}

	simple := exists && len(s.GroupBy) == 0 && len(s.Having) == 0 && len(s.Order) == 0 &&
		s.Offset == nil && len(s.Sets) == 0 && !slices.ContainsFunc(s.Columns, func(c qb.Selected) bool {
		return !star(c)
	})

	switch {
	case simple:
		out := *s
		out.Columns = []qb.Selected{{Value: qb.Fragment{SQL: "1"}}}

		return &out, 0
	case len(s.Columns) > 1 || len(s.Joins) > 0 || len(s.Sets) > 0:
		return nil, 0
	}

	return s, 0
}

func (r *renderer) merge(s *qb.Merge) {
	r.need(Merge)
	r.write("MERGE INTO ")
	r.table(s.Table)

	if r.s.MergeHoldLock {
		r.write(" WITH (HOLDLOCK)")
	}

	r.write(" USING ")
	r.source(s.Using)
	r.write(" ON ")
	r.joined(s.On, " AND ", "1 = 1")

	actions := s.Actions

	if r.s.MergeOnce {
		actions = oneOfEach(s.Table, actions)
	}

	for _, a := range actions {
		if a.Matched {
			r.write(" WHEN MATCHED")
		} else {
			r.write(" WHEN NOT MATCHED")
		}

		if len(a.If) > 0 {
			r.write(" AND ")
			r.joined(a.If, " AND ", "1 = 1")
		}

		r.write(" THEN ")

		switch {
		case a.Delete:
			r.write("DELETE")
		case len(a.Set) > 0:
			r.write("UPDATE SET ")
			r.assignments(a.Set)
		case len(a.Columns) > 0:
			r.write("INSERT (")
			list(r, a.Columns, r.quote)
			r.write(") VALUES (")
			list(r, a.Values, r.expr)
			r.write(")")
		default:
			r.write("DO NOTHING")
		}
	}

	if r.s.MergeSemicolon {
		r.write(";")
	}
}

// oneOfEach returns actions with one update and one delete of matched rows at most,
// for a database that takes no more. A row still gets the first action that fits it:
// a CASE over the conditions, in their order, picks which.
func oneOfEach(table *qb.TableRef, actions []qb.MergeAction) []qb.MergeAction {
	var updates, deletes, others []qb.MergeAction

	// Which is 1 for a row to update, and 2 for one to delete.
	var which qb.Case

	for _, a := range actions {
		if !a.Matched {
			others = append(others, a)

			continue
		}

		kind := "1"

		if a.Delete {
			deletes, kind = append(deletes, a), "2"
		} else {
			updates = append(updates, a)
		}

		which.Whens = append(which.Whens, qb.When{
			If:   qb.And{Children: a.If},
			Then: qb.Fragment{SQL: kind},
		})
	}

	if len(updates) < 2 && len(deletes) < 2 {
		return actions
	}

	is := func(kind string) []qb.Cond {
		return []qb.Cond{qb.Compare{Left: which, Op: qb.OpEq, Right: qb.Fragment{SQL: kind}}}
	}

	var out []qb.MergeAction

	if len(updates) > 0 {
		out = append(out, qb.MergeAction{
			Matched: true,
			If:      is("1"),
			Set:     firstThatFits(table, updates),
		})
	}

	if len(deletes) > 0 {
		out = append(out, qb.MergeAction{Matched: true, If: is("2"), Delete: true})
	}

	return append(out, others...)
}

// firstThatFits returns the assignments of the first of updates whose condition a row
// meets. A column that one does not assign keeps its value.
func firstThatFits(table *qb.TableRef, updates []qb.MergeAction) []qb.Assignment {
	var out []qb.Assignment

	for _, u := range updates {
		for _, a := range u.Set {
			if slices.ContainsFunc(out, func(o qb.Assignment) bool {
				return o.Column == a.Column
			}) {
				continue
			}

			value := qb.Case{}

			for _, other := range updates {
				var then qb.Expr = qb.Column{Table: table, Name: a.Column}

				for _, o := range other.Set {
					if o.Column == a.Column {
						then = o.Value
					}
				}

				value.Whens = append(value.Whens, qb.When{
					If:   qb.And{Children: other.If},
					Then: then,
				})
			}

			out = append(out, qb.Assignment{Column: a.Column, Value: value})
		}
	}

	return out
}

func (r *renderer) where(conds []qb.Cond) {
	if len(conds) > 0 {
		r.write(" WHERE ")
		r.joined(conds, " AND ", "1 = 1")
	}
}

// joined writes conds separated by sep, or empty when there are none.
func (r *renderer) joined(conds []qb.Cond, sep, empty string) {
	if len(conds) == 0 {
		r.write(empty)

		return
	}

	for i, c := range conds {
		if i > 0 {
			r.write(sep)
		}

		r.cond(c)
	}
}

var operators = map[qb.Op]string{
	qb.OpEq:    " = ",
	qb.OpNe:    " <> ",
	qb.OpGt:    " > ",
	qb.OpGte:   " >= ",
	qb.OpLt:    " < ",
	qb.OpLte:   " <= ",
	qb.OpLike:  " LIKE ",
	qb.OpILike: " ILIKE ",
}

// escape writes a LIKE's ESCAPE clause. The character is ant's own, set by
// the root's literal matches, never a caller's text.
func (r *renderer) escape(c rune) {
	if c == 0 {
		return
	}

	r.write(" ESCAPE '" + string(c) + "'")
}

// compare takes its node as a value, so that neither form it is held in is put in
// an interface again.
func (r *renderer) compare(c qb.Compare) {
	// LIKE reads a JSON column as text, and its pattern is no document.
	_, column := c.Left.(qb.Column)
	like := c.Op == qb.OpLike || c.Op == qb.OpILike

	if bind := r.jsonOperand(c.Left); bind != nil && !(column && like) {
		c.Right = bind(c.Right)
	}

	if c.Op == qb.OpILike && r.s.NoILike {
		r.write("LOWER(")
		r.expr(c.Left)
		r.write(") LIKE LOWER(")
		r.expr(c.Right)
		r.write(")")
		r.escape(c.Escape)

		return
	}

	r.expr(c.Left)
	r.write(operators[c.Op])
	// A decimal bound beside a plain column compares through the column's
	// affinity; beside an expression it needs the cast (#384).
	_, leftIsColumn := c.Left.(qb.Column)
	if r.s.CastNumeric && c.Decimal && !leftIsColumn {
		r.write("CAST(")
		r.expr(c.Right)
		r.write(" AS NUMERIC)")
	} else {
		r.expr(c.Right)
	}

	r.escape(c.Escape)
}

func (r *renderer) cond(c qb.Cond) {
	switch c := c.(type) {
	case qb.Compare:
		r.compare(c)
	case *qb.Compare:
		r.compare(*c)
	case qb.In:
		if bind := r.jsonOperand(c.Left); bind != nil && c.List() {
			values := make([]qb.Expr, len(c.Values))

			for i, v := range c.Values {
				values[i] = bind(v)
			}

			c.Values = values
		}

		r.in(c)
	case qb.Between:
		if bind := r.jsonOperand(c.Left); bind != nil {
			c.Low, c.High = bind(c.Low), bind(c.High)
		}

		r.expr(c.Left)
		r.write(" BETWEEN ")
		r.expr(c.Low)
		r.write(" AND ")
		r.expr(c.High)
	case qb.IsNull:
		r.expr(c.Left)

		if c.Negate {
			r.write(" IS NOT NULL")
		} else {
			r.write(" IS NULL")
		}
	case qb.Exists:
		if c.Negate {
			r.write("NOT ")
		}

		r.write("EXISTS (")
		r.related(c.Select, c.Deferred, true)
		r.write(")")
	case qb.Fragment:
		r.write("(")
		r.fragment(c)
		r.write(")")
	case qb.Lazy:
		if c.Key != nil {
			if slices.Contains(r.applying, c.Key) {
				r.write(r.constant(true))

				return
			}

			r.applying = append(r.applying, c.Key)

			defer func() { r.applying = r.applying[:len(r.applying)-1] }()
		}

		built, err := r.build(c)

		switch {
		case err != nil:
			if r.err == nil {
				r.err = err
			}
		case built == nil:
			r.write(r.constant(true))
		default:
			r.cond(built)
		}
	case qb.And:
		r.group(c.Children, " AND ", r.constant(true))
	case qb.Or:
		r.group(c.Children, " OR ", r.constant(false))
	case qb.Not:
		r.write("NOT (")
		r.cond(c.Child)
		r.write(")")
	case qb.JSONHasKey:
		r.jsonHasKey(c)
	case qb.JSONContains:
		r.jsonContains(c)
	default:
		r.fail("condition", c)
	}
}

// constant returns a condition that always holds, or never does.
//
// MySQL folds a literal one as it prepares the statement. If that drops a
// subquery which reads the table being written, it refuses the write with error
// 1093, though a derived table holds the read. It learns the number of the
// connection, which starts at 1, only when the statement runs.
func (r *renderer) constant(holds bool) string {
	switch {
	case r.apart && holds:
		return "CONNECTION_ID() > 0"
	case r.apart:
		return "CONNECTION_ID() = 0"
	case holds:
		return "1 = 1"
	}

	return "1 = 0"
}

func (r *renderer) group(conds []qb.Cond, sep, empty string) {
	r.write("(")
	r.joined(conds, sep, empty)
	r.write(")")
}

// in renders membership. SQL has no empty list, so an empty list renders as a
// constant: nothing is a member of it. A paged subquery goes inside a derived
// table where the database refuses LIMIT in IN, as MySQL and MariaDB do.
func (r *renderer) in(c qb.In) {
	if d := c.Deferred; d != nil {
		r.deferredSelect(d, func(built *qb.Select) {
			c.Sub, c.Deferred = built, nil
			r.in(c)
		})

		return
	}

	if c.Sub == nil && len(c.Values) == 0 {
		if c.Negate {
			r.write(r.constant(true))
		} else {
			r.write(r.constant(false))
		}

		return
	}

	if row, ok := c.Left.(qb.Row); ok && c.Sub == nil && r.s.NoRowIn {
		r.rowIn(row, c)

		return
	}

	// A list too long for the statement's parameters goes as one array, and one
	// asked for as an array, unless a lone value makes = the plainer condition.
	if c.Sub == nil && !r.s.NoArrayParams {
		var (
			array any
			ok    bool
		)

		if c.Array && len(c.Values) > 1 {
			array, ok = plainArray(c.Values)
		}

		if !ok && len(r.args)+len(c.Values) > r.s.ParameterLimit() {
			array, ok = arrayOf(c.Values)
		}

		if ok {
			r.expr(c.Left)

			if c.Negate {
				r.write(" <> ALL(")
			} else {
				r.write(" = ANY(")
			}

			r.bind(array)
			r.write(")")

			return
		}
	}

	r.expr(c.Left)

	if c.Negate {
		r.write(" NOT")
	}

	r.write(" IN (")

	switch {
	case c.Sub == nil:
		list(r, c.Values, r.expr)
	case (c.Sub.Limit != nil || c.Sub.Offset != nil) && r.s.WrapLimitedIn:
		// An offset alone is still written with a LIMIT, which IN refuses too.
		inner, read := r.inner, r.read
		r.inner = true

		r.write("SELECT * FROM (")
		r.selectStmt(c.Sub)
		r.write(") AS limited")

		r.inner = inner
		r.derived(read)
	default:
		r.subquery(c.Sub, false)
	}

	r.write(")")
}

// plainArray is arrayOf for values that all convert to integers, or all to text,
// which a driver binds as an array of the column's type whatever that is. Hidden
// values give a hidden array.
func plainArray(values []qb.Expr) (any, bool) {
	first, ok := qb.ParamOf(values[0])
	if !ok {
		return nil, false
	}

	if _, hidden := first.Value.(qb.Secret); hidden {
		array, ok := plainArray(revealed(values))

		return qb.Secret{V: array}, ok
	}

	// The keys of most models, with no reflection.
	switch first.Value.(type) {
	case int64:
		return arrayAs[int64](values)
	case string:
		return arrayAs[string](values)
	}

	array, ok := arrayOf(values)
	if !ok {
		return nil, false
	}

	switch array.(type) {
	case []int64, []string:
		return array, true
	}

	return nil, false
}

// revealed returns values with those that secrets hold in their place.
func revealed(values []qb.Expr) []qb.Expr {
	out := make([]qb.Expr, len(values))

	for i, e := range values {
		out[i] = e

		if p, ok := qb.ParamOf(e); ok {
			if secret, ok := p.Value.(qb.Secret); ok {
				out[i] = qb.Param{Value: secret.V}
			}
		}
	}

	return out
}

// arrayAs returns values as a slice of V, or false if one is not a V.
func arrayAs[V any](values []qb.Expr) (any, bool) {
	out := make([]V, len(values))

	for i, e := range values {
		p, ok := qb.ParamOf(e)
		if !ok {
			return nil, false
		}

		if out[i], ok = p.Value.(V); !ok {
			return nil, false
		}
	}

	return out, true
}

// arrayOf returns values as a slice of the type each converts to, for a driver
// to bind as one array, or false if one is not a plain value, as a secret, a
// NULL, or a column is not, or if they differ in type.
func arrayOf(values []qb.Expr) (any, bool) {
	var out reflect.Value

	for i, e := range values {
		p, ok := qb.ParamOf(e)
		if !ok {
			return nil, false
		}

		v := addressed(p.Value)

		if _, secret := v.(qb.Secret); secret {
			return nil, false
		}

		v, err := valuer.Of(v)
		if err != nil {
			return nil, false
		}

		rv := reflect.ValueOf(v)

		switch {
		case !rv.IsValid():
			return nil, false
		case i == 0:
			out = reflect.MakeSlice(reflect.SliceOf(rv.Type()), 0, len(values))
		case rv.Type() != out.Type().Elem():
			return nil, false
		}

		out = reflect.Append(out, rv)
	}

	return out.Interface(), true
}

// rowIn spells out (a, b) IN ((1, 2), (3, 4)) as a list of ORs.
func (r *renderer) rowIn(left qb.Row, c qb.In) {
	if c.Negate {
		r.write("NOT ")
	}

	r.write("(")

	for i, value := range c.Values {
		row, ok := value.(qb.Row)
		if !ok || len(row.Values) != len(left.Values) {
			r.fail("row", value)

			return
		}

		if i > 0 {
			r.write(" OR ")
		}

		r.write("(")

		for j, column := range left.Values {
			if j > 0 {
				r.write(" AND ")
			}

			r.expr(column)
			r.write(" = ")
			r.expr(row.Values[j])
		}

		r.write(")")
	}

	r.write(")")
}

// Numbered returns a numbered placeholder, such as "$1" or "@p1".
func Numbered(prefix string, n int) string {
	return prefix + strconv.Itoa(n)
}

// bareName reports whether s is a name of letters, digits and underscores, which
// is safe to write without quotes.
func bareName(s string) bool {
	if s == "" {
		return false
	}

	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}

	return true
}
