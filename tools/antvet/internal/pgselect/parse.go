package pgselect

// unsupported is what the parser panics with on anything it does not read with
// certainty. Check recovers it, and the statement is left alone.
type unsupported struct{}

// query is a SELECT statement: its CTEs, its arms joined by UNION, INTERSECT or
// EXCEPT, and what follows them.
type query struct {
	ctes  []cte
	arms  []*core
	order []*expr // ORDER BY of the whole statement
	tail  []*expr // LIMIT, OFFSET, FETCH
}

// cte is one WITH query.
type cte struct {
	name ident
	body *query
}

// core is one arm of a query: a SELECT, a parenthesized query, or VALUES.
type core struct {
	sub    *query // a parenthesized arm
	values []*expr

	items []item
	from  []source
	exprs []*expr // WHERE, HAVING, DISTINCT ON, WINDOW
	group []*expr // GROUP BY, which may name an output column
}

// item is one entry of a select list.
type item struct {
	star  bool // * or name.*
	e     *expr
	alias *ident
}

// ident is a name as PostgreSQL reads it.
type ident struct {
	name   string
	quoted bool
}

// colRef is a column reference, such as name, u.name, or s.users.name.
type colRef []ident

// expr holds what the resolver needs of an expression: the columns it names and
// the subqueries in it, and, if it is one column alone, perhaps cast, that one.
type expr struct {
	refs []colRef
	subs []*query
	bare colRef

	operands int
	plain    bool // no operator but :: has been seen
}

// source is one entry of a FROM list.
type source interface{ source() }

// table is a table or view named in FROM.
type table struct {
	schema  *ident
	name    ident
	alias   *ident
	renamed bool // the alias renames its columns
}

// derived is a source whose columns the resolver does not know: a subquery, a
// function, or a parenthesized join with an alias.
type derived struct {
	query   *query
	args    []*expr // a function's arguments
	lateral bool
	inner   source // a parenthesized join
	name    *ident
}

// join is two sources joined.
type join struct {
	left, right source
	on          *expr
	using       []ident
	alias       *ident // USING (...) AS alias
}

func (*table) source()   {}
func (*derived) source() {}
func (*join) source()    {}

// parser reads tokens into a query.
type parser struct {
	toks []token
	i    int
}

func (p *parser) peek() token { return p.toks[p.i] }

func (p *parser) at(n int) token {
	if p.i+n < len(p.toks) {
		return p.toks[p.i+n]
	}

	return token{kind: tEOF}
}

func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tEOF {
		p.i++
	}

	return t
}

// isKw reports whether t is the keyword kw, which is never quoted.
func isKw(t token, kw string) bool { return t.kind == tIdent && !t.quoted && t.text == kw }

func (p *parser) kw(kw string) bool { return isKw(p.peek(), kw) }

func (p *parser) punct(s string) bool {
	t := p.peek()

	return t.kind == tPunct && t.text == s
}

func (p *parser) op(s string) bool {
	t := p.peek()

	return t.kind == tOp && t.text == s
}

// accept consumes the keyword kw if it comes next.
func (p *parser) accept(kw string) bool {
	if p.kw(kw) {
		p.next()

		return true
	}

	return false
}

func (p *parser) expectKw(kw string) {
	if !p.accept(kw) {
		panic(unsupported{})
	}
}

func (p *parser) expect(punct string) {
	if !p.punct(punct) {
		panic(unsupported{})
	}

	p.next()
}

// name reads an identifier, quoted or not, keyword or not.
func (p *parser) name() ident {
	t := p.next()
	if t.kind != tIdent {
		panic(unsupported{})
	}

	return ident{t.text, t.quoted}
}

// alias reads an alias written with AS, or a bare one that is no keyword.
func (p *parser) alias() *ident {
	if p.accept("as") {
		id := p.name()

		return &id
	}

	t := p.peek()
	if t.kind == tIdent && (t.quoted || !reserved[t.text] && !clause[t.text]) {
		p.next()

		return &ident{t.text, t.quoted}
	}

	return nil
}

// parse reads a whole statement, with an optional ; at its end.
func parse(toks []token) *query {
	p := &parser{toks: toks}
	q := p.query()

	if p.punct(";") {
		p.next()
	}

	if p.peek().kind != tEOF {
		panic(unsupported{})
	}

	return q
}

func (p *parser) query() *query {
	q := &query{}

	if p.accept("with") {
		p.accept("recursive")

		for {
			c := cte{name: p.name()}

			if p.punct("(") {
				p.next()
				p.names()
				p.expect(")")
			}

			p.expectKw("as")

			if p.accept("not") {
				p.expectKw("materialized")
			} else {
				p.accept("materialized")
			}

			p.expect("(")
			c.body = p.query()
			p.expect(")")

			q.ctes = append(q.ctes, c)

			if !p.punct(",") {
				break
			}

			p.next()
		}
	}

	q.arms = append(q.arms, p.arm())

	for p.kw("union") || p.kw("intersect") || p.kw("except") {
		p.next()

		if !p.accept("all") {
			p.accept("distinct")
		}

		q.arms = append(q.arms, p.arm())
	}

	if p.accept("order") {
		p.expectKw("by")
		q.order = p.sortList()
	}

	for {
		switch {
		case p.accept("limit"):
			if !p.accept("all") {
				q.tail = append(q.tail, p.expr())
			}
		case p.accept("offset"):
			q.tail = append(q.tail, p.expr())

			if !p.accept("row") {
				p.accept("rows")
			}
		case p.accept("fetch"):
			if !p.accept("first") {
				p.expectKw("next")
			}

			if !p.kw("row") && !p.kw("rows") {
				q.tail = append(q.tail, p.expr())
			}

			if !p.accept("row") {
				p.expectKw("rows")
			}

			if p.accept("with") {
				p.expectKw("ties")
			} else {
				p.expectKw("only")
			}
		case p.accept("for"):
			p.locking()
		default:
			return q
		}
	}
}

// locking reads what follows FOR: UPDATE, NO KEY UPDATE, SHARE, KEY SHARE,
// then OF tables, NOWAIT, or SKIP LOCKED.
func (p *parser) locking() {
	switch {
	case p.accept("update"), p.accept("share"):
	case p.accept("no"):
		p.expectKw("key")
		p.expectKw("update")
	case p.accept("key"):
		p.expectKw("share")
	default:
		panic(unsupported{})
	}

	if p.accept("of") {
		for {
			p.name()

			if p.punct(".") {
				p.next()
				p.name()
			}

			if !p.punct(",") {
				break
			}

			p.next()
		}
	}

	if !p.accept("nowait") && p.accept("skip") {
		p.expectKw("locked")
	}
}

// names reads a list of identifiers, as the columns of a CTE or an alias.
func (p *parser) names() []ident {
	var out []ident

	for {
		out = append(out, p.name())

		if !p.punct(",") {
			return out
		}

		p.next()
	}
}

func (p *parser) arm() *core {
	c := &core{}

	switch {
	case p.punct("("):
		p.next()
		c.sub = p.query()
		p.expect(")")

		return c
	case p.accept("values"):
		for {
			p.expect("(")
			c.values = append(c.values, p.exprList()...)
			p.expect(")")

			if !p.punct(",") {
				return c
			}

			p.next()
		}
	}

	p.expectKw("select")

	if p.accept("distinct") {
		if p.accept("on") {
			p.expect("(")
			c.exprs = append(c.exprs, p.exprList()...)
			p.expect(")")
		}
	} else {
		p.accept("all")
	}

	if !p.kw("from") && !p.endOfArm() {
		for {
			c.items = append(c.items, p.item())

			if !p.punct(",") {
				break
			}

			p.next()
		}
	}

	if p.accept("from") {
		for {
			c.from = append(c.from, p.fromItem())

			if !p.punct(",") {
				break
			}

			p.next()
		}
	}

	if p.accept("where") {
		c.exprs = append(c.exprs, p.expr())
	}

	if p.accept("group") {
		p.expectKw("by")

		if !p.accept("all") {
			p.accept("distinct")
		}

		c.group = p.exprList()
	}

	if p.accept("having") {
		c.exprs = append(c.exprs, p.expr())
	}

	if p.accept("window") {
		for {
			p.name()
			p.expectKw("as")
			p.expect("(")
			c.exprs = append(c.exprs, p.windowSpec())
			p.expect(")")

			if !p.punct(",") {
				break
			}

			p.next()
		}
	}

	return c
}

// endOfArm reports whether the arm ends here, as an empty select list does.
func (p *parser) endOfArm() bool {
	t := p.peek()

	return t.kind == tEOF || t.kind == tPunct && (t.text == ")" || t.text == ";") ||
		t.kind == tIdent && !t.quoted && clause[t.text]
}

func (p *parser) item() item {
	if p.op("*") {
		p.next()

		return item{star: true}
	}

	// name.*, whose name the resolver does not check.
	if t := p.peek(); t.kind == tIdent && p.at(1).kind == tPunct && p.at(1).text == "." &&
		p.at(2).kind == tOp && p.at(2).text == "*" {
		p.i += 3

		return item{star: true}
	}

	e := p.expr()

	return item{e: e, alias: p.alias()}
}

func (p *parser) fromItem() source {
	left := p.fromPrimary()

	for {
		natural := p.accept("natural")

		var cross bool

		switch {
		case p.accept("cross"):
			cross = true
		case p.accept("inner"):
		case p.accept("left"), p.accept("right"), p.accept("full"):
			p.accept("outer")
		}

		if !p.accept("join") {
			if natural || cross {
				panic(unsupported{})
			}

			return left
		}

		j := &join{left: left, right: p.fromPrimary()}

		if !natural && !cross {
			switch {
			case p.accept("on"):
				j.on = p.expr()
			case p.accept("using"):
				p.expect("(")
				j.using = p.names()
				p.expect(")")

				if p.accept("as") {
					id := p.name()
					j.alias = &id
				}
			default:
				panic(unsupported{})
			}
		}

		left = j
	}
}

func (p *parser) fromPrimary() source {
	lateral := p.accept("lateral")

	if p.punct("(") {
		p.next()

		if p.kw("select") || p.kw("with") || p.kw("values") {
			d := &derived{query: p.query(), lateral: lateral}
			p.expect(")")
			d.name = p.alias()
			p.columnAliases()

			return d
		}

		inner := p.fromItem()
		p.expect(")")

		if name := p.alias(); name != nil {
			p.columnAliases()

			return &derived{inner: inner, name: name}
		}

		return inner
	}

	p.accept("only")

	first := p.name()
	if !first.quoted && reserved[first.name] {
		panic(unsupported{})
	}

	parts := []ident{first}

	for p.punct(".") {
		p.next()
		parts = append(parts, p.name())
	}

	if p.punct("(") {
		// A function: its arguments may name the sources before it.
		e := &expr{plain: true}
		p.call(e, parts)

		if p.accept("with") {
			p.expectKw("ordinality")
		}

		d := &derived{args: []*expr{e}, lateral: true, name: p.alias()}
		if d.name == nil {
			d.name = &parts[len(parts)-1]
		}

		p.columnAliases()

		return d
	}

	if len(parts) > 2 {
		panic(unsupported{}) // a database name before the schema
	}

	// name * reads a table's descendants too, which have its columns.
	if p.op("*") {
		p.next()
	}

	t := &table{name: parts[len(parts)-1]}

	if len(parts) == 2 {
		t.schema = &parts[0]
	}

	t.alias = p.alias()
	t.renamed = p.columnAliases()

	return t
}

// columnAliases reads the list of column names, or of column definitions, that
// may follow an alias.
func (p *parser) columnAliases() bool {
	if !p.punct("(") {
		return false
	}

	depth := 0

	for {
		t := p.next()

		switch {
		case t.kind == tEOF:
			panic(unsupported{})
		case t.kind == tPunct && t.text == "(":
			depth++
		case t.kind == tPunct && t.text == ")":
			depth--

			if depth == 0 {
				return true
			}
		}
	}
}

// sortList reads ORDER BY's list.
func (p *parser) sortList() []*expr {
	var out []*expr

	for {
		out = append(out, p.expr())

		switch {
		case p.accept("asc"), p.accept("desc"):
		case p.accept("using"):
			if p.peek().kind != tOp {
				panic(unsupported{})
			}

			p.next()
		}

		if p.accept("nulls") {
			if !p.accept("first") {
				p.expectKw("last")
			}
		}

		if !p.punct(",") {
			return out
		}

		p.next()
	}
}

func (p *parser) exprList() []*expr {
	var out []*expr

	for {
		out = append(out, p.expr())

		if !p.punct(",") {
			return out
		}

		p.next()
	}
}

// frameWords are the words of a window frame.
var frameWords = map[string]bool{
	"range":     true,
	"rows":      true,
	"groups":    true,
	"between":   true,
	"and":       true,
	"unbounded": true,
	"preceding": true,
	"following": true,
	"current":   true,
	"row":       true,
	"exclude":   true,
	"no":        true,
	"others":    true,
	"ties":      true,
	"group":     true,
}

// windowSpec reads what is inside OVER (...) or WINDOW w AS (...), up to the
// closing parenthesis, into one expression.
func (p *parser) windowSpec() *expr {
	e := &expr{}

	if t := p.peek(); t.kind == tIdent && (t.quoted ||
		!p.kw("partition") && !p.kw("order") && !frameWords[t.text]) {
		p.next() // the window it builds on
	}

	if p.accept("partition") {
		p.expectKw("by")

		for _, x := range p.exprList() {
			e.merge(x)
		}
	}

	if p.accept("order") {
		p.expectKw("by")

		for _, x := range p.sortList() {
			e.merge(x)
		}
	}

	for !p.punct(")") {
		if t := p.peek(); t.kind == tIdent && !t.quoted && frameWords[t.text] {
			p.next()

			continue
		}

		p.exprInto(e)
	}

	return e
}

// merge adds what x names to e.
func (e *expr) merge(x *expr) {
	e.refs = append(e.refs, x.refs...)
	e.subs = append(e.subs, x.subs...)
	e.plain = false
}

func (p *parser) expr() *expr {
	e := &expr{plain: true}
	p.exprInto(e)

	if e.operands != 1 || !e.plain || len(e.refs) != 1 {
		e.bare = nil
	}

	return e
}

// exprInto reads one expression into e: operands joined by operators.
func (p *parser) exprInto(e *expr) {
	for {
		p.operand(e)
		p.postfix(e)

		if !p.binary(e) {
			return
		}
	}
}

// postfix reads what may follow an operand: a cast, a subscript, COLLATE, IS,
// and the like.
func (p *parser) postfix(e *expr) {
	for {
		switch {
		case p.op("::"):
			p.next()
			p.typeName()
		case p.punct("["):
			p.next()

			e.plain = false

			if !p.punct(":") {
				p.exprInto(e)
			}

			if p.punct(":") {
				p.next()

				if !p.punct("]") {
					p.exprInto(e)
				}
			}

			p.expect("]")
		case p.accept("collate"):
			e.plain = false

			p.name()

			if p.punct(".") {
				p.next()
				p.name()
			}
		case p.accept("isnull"), p.accept("notnull"):
			e.plain = false
		case p.kw("is"):
			p.next()

			e.plain = false

			p.accept("not")

			// IS NFC NORMALIZED names a form, not a column.
			if p.accept("nfc") || p.accept("nfd") || p.accept("nfkc") || p.accept("nfkd") {
				p.expectKw("normalized")

				continue
			}

			switch {
			case p.accept("null"), p.accept("true"), p.accept("false"), p.accept("unknown"),
				p.accept("normalized"):
			case p.accept("distinct"):
				p.expectKw("from")
				p.exprIntoOperand(e)
			default:
				panic(unsupported{})
			}
		default:
			return
		}
	}
}

// exprIntoOperand reads the operand of a binary operator the caller consumed,
// and what follows it.
func (p *parser) exprIntoOperand(e *expr) {
	p.operand(e)
	p.postfix(e)
}

// binary consumes a binary operator, if one comes next, and reports whether an
// operand must follow.
func (p *parser) binary(e *expr) bool {
	t := p.peek()

	switch {
	case t.kind == tOp && t.text != "::":
		p.next()
	case t.kind == tParam && t.text == "?":
		p.next() // jsonb's ? operator, where an operand cannot be
	case p.kw("not"):
		p.next()

		if !p.accept("in") && !p.accept("like") && !p.accept("ilike") && !p.accept("between") {
			p.expectKw("similar")
			p.expectKw("to")
		}

		p.accept("symmetric")
	case p.accept("and"), p.accept("or"), p.accept("in"), p.accept("like"), p.accept("ilike"),
		p.accept("escape"), p.accept("overlaps"):
	case p.accept("between"):
		if !p.accept("symmetric") {
			p.accept("asymmetric")
		}
	case p.accept("similar"):
		p.expectKw("to")
	case p.accept("at"):
		if !p.accept("local") {
			p.expectKw("time")
			p.expectKw("zone")
		} else {
			e.plain = false

			return false
		}
	default:
		return false
	}

	e.plain = false

	return true
}

// operandWords are reserved words that stand for a value on their own.
var operandWords = map[string]bool{
	"null":              true,
	"true":              true,
	"false":             true,
	"current_date":      true,
	"current_time":      true,
	"current_timestamp": true,
	"localtime":         true,
	"localtimestamp":    true,
	"current_user":      true,
	"session_user":      true,
	"user":              true,
	"current_role":      true,
	"current_catalog":   true,
	"current_schema":    true,
	"system_user":       true,
}

// callable are reserved words a ( can follow, as a function's would.
var callable = map[string]bool{
	"any":            true,
	"some":           true,
	"all":            true,
	"current_schema": true,
	"left":           true,
	"right":          true,
}

func (p *parser) operand(e *expr) {
	e.operands++

	for {
		t := p.peek()

		switch {
		case t.kind == tOp && t.text != "*" && t.text != "::":
			p.next() // a prefix operator, such as - or ~

			e.plain = false

			continue
		case p.kw("not"):
			p.next()

			e.plain = false

			continue
		}

		break
	}

	t := p.peek()

	switch {
	case t.kind == tNumber, t.kind == tString, t.kind == tParam:
		p.next()

		e.plain = false
	case t.kind == tPunct && t.text == "(":
		p.next()

		e.plain = false

		if p.kw("select") || p.kw("with") || p.kw("values") {
			e.subs = append(e.subs, p.query())
		} else {
			p.exprInto(e)

			for p.punct(",") {
				p.next()
				p.exprInto(e)
			}
		}

		p.expect(")")

		// A field of a composite value, (x).field, or all of them, (x).*.
		if p.punct(".") {
			p.next()

			if p.op("*") {
				p.next()
			} else {
				p.name()
			}
		}
	case t.kind != tIdent:
		panic(unsupported{})
	case t.quoted:
		p.reference(e)
	case operandWords[t.text]:
		p.next()

		e.plain = false

		if p.punct("(") {
			p.next()
			p.optionalExpr(e)
			p.expect(")")
		}
	case t.text == "case":
		p.next()

		e.plain = false

		if !p.kw("when") {
			p.exprInto(e)
		}

		for p.accept("when") {
			p.exprInto(e)
			p.expectKw("then")
			p.exprInto(e)
		}

		if p.accept("else") {
			p.exprInto(e)
		}

		p.expectKw("end")
	case t.text == "cast":
		p.next()

		e.plain = false

		p.expect("(")
		p.exprInto(e)
		p.expectKw("as")
		p.typeName()
		p.expect(")")
	case t.text == "exists":
		p.next()

		e.plain = false

		p.expect("(")
		e.subs = append(e.subs, p.query())
		p.expect(")")
	case t.text == "array":
		p.next()

		e.plain = false

		if p.punct("(") {
			p.next()
			e.subs = append(e.subs, p.query())
			p.expect(")")
		} else {
			p.array(e)
		}
	case t.text == "interval" && p.at(1).kind == tString:
		p.i += 2
		e.plain = false

		p.intervalFields()
	case (t.text == "timestamp" || t.text == "time") && (isKw(p.at(1), "with") || isKw(p.at(1), "without")):
		p.next()
		p.typeTail("timestamp")

		if p.next().kind != tString {
			panic(unsupported{})
		}

		e.plain = false
	case reserved[t.text] && !(callable[t.text] && p.at(1).kind == tPunct && p.at(1).text == "("):
		panic(unsupported{})
	default:
		p.reference(e)
	}
}

// optionalExpr reads an expression unless a ) comes next.
func (p *parser) optionalExpr(e *expr) {
	if !p.punct(")") {
		p.exprInto(e)
	}
}

// array reads an array constructor's [...], whose elements may be arrays too.
func (p *parser) array(e *expr) {
	p.expect("[")

	for !p.punct("]") {
		if p.punct("[") {
			p.array(e)
		} else {
			p.exprInto(e)
		}

		if !p.punct(",") {
			break
		}

		p.next()
	}

	p.expect("]")
}

// reference reads a name that starts an operand: a column, a function call, or
// a constant of a named type, such as date '2024-01-01'.
func (p *parser) reference(e *expr) {
	parts := []ident{p.name()}

	for p.punct(".") && p.at(1).kind == tIdent {
		p.next()
		parts = append(parts, p.name())
	}

	switch {
	case p.punct("("):
		e.plain = false
		p.call(e, parts)
	case p.peek().kind == tString:
		p.next()

		e.plain = false
	case p.punct(".") && p.at(1).kind == tOp && p.at(1).text == "*":
		p.i += 2 // name.*, as in count(u.*)
		e.plain = false
	default:
		ref := colRef(parts)
		e.refs = append(e.refs, ref)
		e.bare = ref
	}
}

// call reads a function call's arguments and what may follow them: WITHIN
// GROUP, FILTER, and OVER.
func (p *parser) call(e *expr, name []ident) {
	p.expect("(")

	fn := ""

	if len(name) == 1 && !name[0].quoted {
		fn = name[0].name
	}

	// extract(field FROM value) names a field, not a column.
	if fn == "extract" && p.peek().kind == tIdent && isKw(p.at(1), "from") {
		p.i += 2
	}

	if !p.accept("distinct") {
		p.accept("all")
	}

	p.accept("variadic")

	if p.op("*") {
		p.next()
	} else if !p.punct(")") {
		for {
			if fn == "trim" && (p.accept("both") || p.accept("leading") || p.accept("trailing")) &&
				p.accept("from") {
				continue
			}

			// A named argument, name => value.
			if p.peek().kind == tIdent && p.at(1).kind == tOp && p.at(1).text == "=>" {
				p.i += 2
			}

			p.exprInto(e)

			switch {
			case p.punct(","):
				p.next()

				// normalize(text, NFC) names a form, not a column.
				if fn == "normalize" && isForm(p.peek()) && p.at(1).kind == tPunct &&
					p.at(1).text == ")" {
					p.next()

					break
				}

				continue
			case p.accept("from"), p.accept("for"), p.accept("placing"):
				continue
			case p.accept("order"):
				p.expectKw("by")

				for _, x := range p.sortList() {
					e.merge(x)
				}
			}

			break
		}
	}

	p.expect(")")

	if p.accept("within") {
		p.expectKw("group")
		p.expect("(")
		p.expectKw("order")
		p.expectKw("by")

		for _, x := range p.sortList() {
			e.merge(x)
		}

		p.expect(")")
	}

	if p.accept("filter") {
		p.expect("(")
		p.expectKw("where")
		p.exprInto(e)
		p.expect(")")
	}

	if p.accept("over") {
		if p.punct("(") {
			p.next()
			e.merge(p.windowSpec())
			p.expect(")")
		} else {
			p.name()
		}
	}
}

// isForm reports whether t is a Unicode normalization form, as normalize and
// IS NORMALIZED take one.
func isForm(t token) bool {
	return isKw(t, "nfc") || isKw(t, "nfd") || isKw(t, "nfkc") || isKw(t, "nfkd")
}

// intervalFields reads the fields that may follow an interval, as in
// interval '1' day or interval '1:30' hour to minute.
func (p *parser) intervalFields() {
	for {
		switch {
		case p.accept("year"), p.accept("month"), p.accept("day"), p.accept("hour"),
			p.accept("minute"), p.accept("to"):
		case p.accept("second"):
			if p.punct("(") {
				p.skipParens()
			}
		default:
			return
		}
	}
}

// typeName reads a type, as after :: or in CAST: a name, perhaps of several
// words or qualified, then its modifiers and array bounds.
func (p *parser) typeName() {
	t := p.name()
	name := t.name

	if p.punct(".") {
		p.next()
		name = p.name().name
	}

	if !t.quoted {
		p.typeTail(name)
	}

	if p.punct("(") {
		p.skipParens()
	}

	for {
		switch {
		case p.punct("["):
			p.next()

			if p.peek().kind == tNumber {
				p.next()
			}

			p.expect("]")
		case p.accept("array"):
		default:
			return
		}
	}
}

// typeTail reads the words that complete the type that starts with name.
func (p *parser) typeTail(name string) {
	switch name {
	case "double":
		p.accept("precision")
	case "character", "char", "bit", "national", "nchar":
		if name == "national" {
			if !p.accept("character") {
				p.expectKw("char")
			}
		}

		p.accept("varying")
	case "timestamp", "time":
		if p.punct("(") {
			p.skipParens()
		}

		if p.accept("with") || p.accept("without") {
			p.expectKw("time")
			p.expectKw("zone")
		}
	case "interval":
		p.intervalFields()
	}
}

// skipParens skips a parenthesized list of constants, such as a type's (10, 2).
func (p *parser) skipParens() {
	p.expect("(")

	for !p.punct(")") {
		switch t := p.next(); t.kind {
		case tNumber, tIdent, tString:
		case tPunct:
			if t.text != "," {
				panic(unsupported{})
			}
		default:
			panic(unsupported{})
		}
	}

	p.next()
}

// reserved are PostgreSQL's reserved keywords, which cannot name a column or
// take an alias without AS, and the words of joins and of IS and LIKE, which
// can name a function or a type but not a column (PostgreSQL 17, appendix C).
var reserved = map[string]bool{
	"all":               true,
	"analyse":           true,
	"analyze":           true,
	"and":               true,
	"any":               true,
	"array":             true,
	"as":                true,
	"asc":               true,
	"asymmetric":        true,
	"both":              true,
	"case":              true,
	"cast":              true,
	"check":             true,
	"collate":           true,
	"column":            true,
	"constraint":        true,
	"create":            true,
	"current_catalog":   true,
	"current_date":      true,
	"current_role":      true,
	"current_time":      true,
	"current_timestamp": true,
	"current_user":      true,
	"default":           true,
	"deferrable":        true,
	"desc":              true,
	"distinct":          true,
	"do":                true,
	"else":              true,
	"end":               true,
	"except":            true,
	"false":             true,
	"fetch":             true,
	"for":               true,
	"foreign":           true,
	"from":              true,
	"grant":             true,
	"group":             true,
	"having":            true,
	"in":                true,
	"initially":         true,
	"intersect":         true,
	"into":              true,
	"lateral":           true,
	"leading":           true,
	"limit":             true,
	"localtime":         true,
	"localtimestamp":    true,
	"not":               true,
	"null":              true,
	"offset":            true,
	"on":                true,
	"only":              true,
	"or":                true,
	"order":             true,
	"placing":           true,
	"primary":           true,
	"references":        true,
	"returning":         true,
	"select":            true,
	"session_user":      true,
	"some":              true,
	"symmetric":         true,
	"system_user":       true,
	"table":             true,
	"then":              true,
	"to":                true,
	"trailing":          true,
	"true":              true,
	"union":             true,
	"unique":            true,
	"user":              true,
	"using":             true,
	"variadic":          true,
	"when":              true,
	"where":             true,
	"window":            true,
	"with":              true,

	"authorization":  true,
	"binary":         true,
	"collation":      true,
	"concurrently":   true,
	"cross":          true,
	"current_schema": true,
	"freeze":         true,
	"full":           true,
	"ilike":          true,
	"inner":          true,
	"is":             true,
	"isnull":         true,
	"join":           true,
	"left":           true,
	"like":           true,
	"natural":        true,
	"notnull":        true,
	"outer":          true,
	"overlaps":       true,
	"right":          true,
	"similar":        true,
	"tablesample":    true,
	"verbose":        true,
}

// clause are words that are not reserved but end an expression where they
// come after one, so they never stand for a bare alias here.
var clause = map[string]bool{
	"between":      true,
	"escape":       true,
	"over":         true,
	"filter":       true,
	"within":       true,
	"at":           true,
	"nulls":        true,
	"preceding":    true,
	"following":    true,
	"rows":         true,
	"row":          true,
	"range":        true,
	"groups":       true,
	"exclude":      true,
	"unknown":      true,
	"ordinality":   true,
	"materialized": true,
	"nowait":       true,
	"skip":         true,
}
