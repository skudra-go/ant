package analyzer

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"

	"github.com/skudra-go/ant/tools/antvet/internal/pgselect"
)

// tableFact records the table a model's Configure names with Table or View, and
// the schema it names with Schema. Unknown means Configure may name one the
// analyzer cannot read: set in a branch, twice, from a value that is not a
// constant, or by whatever the builder is handed to.
type tableFact struct {
	Table   string
	Schema  string
	Unknown bool
}

// AFact implements analysis.Fact.
func (*tableFact) AFact() {}

func (f *tableFact) String() string {
	if f.Unknown {
		return "table unknown"
	}

	return "table " + strings.TrimPrefix(f.Schema+"."+f.Table, ".")
}

// modelsFact lists the models a package names, as ant.Table, ant.Fields and
// ant.ModelBuilder take them, with the table and columns each maps to, so a raw
// query in a package that imports it can be checked against them. Naming means
// the package calls ant.WithNaming, after which no name is the convention's.
type modelsFact struct {
	Models []rawModel
	Naming bool
}

// AFact implements analysis.Fact.
func (*modelsFact) AFact() {}

func (f *modelsFact) String() string {
	out := make([]string, 0, len(f.Models)+1)

	for _, m := range f.Models {
		out = append(out, m.Type+"="+strings.TrimPrefix(m.Schema+"."+m.Table, "."))
	}

	if f.Naming {
		out = append(out, "naming")
	}

	return "models " + strings.Join(out, " ")
}

// rawModel is a model as a raw query sees it.
type rawModel struct {
	Key     string // the type with its package, which tells two of one name apart
	Type    string // as reports name it
	Table   string
	Schema  string
	Columns []rawColumn
}

// rawColumn is a column and the field it maps to, by its path, such as
// Base.ID.
type rawColumn struct {
	Column string
	Field  string
}

// modelGenerics are ant's generic types whose type argument is a model: a
// table of a context, and the builder of a Configure method. ant.Fields is not
// one, since a probe is taken of any struct, such as a row a raw query fills.
var modelGenerics = map[string]bool{
	"Table":        true,
	"ModelBuilder": true,
}

// rawSQL is the -rawsql flag, which turns the raw SQL check off.
var rawSQL = true

func init() {
	Analyzer.Flags.BoolVar(
		&rawSQL,
		"rawsql",
		true,
		"check the columns of raw PostgreSQL SELECTs against the models",
	)
}

// namings are ant's options after which no name need be the convention's.
var namings = map[string]bool{
	"WithNaming":     true,
	"WithConvention": true,
}

// checkRawSQL checks the SELECT statements given to ant.Raw and ant.FromRaw as
// constants against the models of this package and of those it imports: each
// column they name on a model's table must be one of its columns (#522). A
// statement it cannot read for sure, a table no model maps, and any package
// that sees a call to ant.WithNaming or ant.WithConvention, or whose module
// holds one, are left alone.
func checkRawSQL(pass *analysis.Pass, in *inspector.Inspector) {
	if !rawSQL {
		return
	}

	findTables(pass)

	own := &modelsFact{Models: findModels(pass)}

	in.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		if namings[calleeName(pass, n.(*ast.CallExpr))] {
			own.Naming = true
		}
	})

	if len(own.Models) > 0 || own.Naming {
		pass.ExportPackageFact(own)
	}

	var catalog *rawCatalog

	in.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)

		fn := calleeName(pass, call)
		if fn != "Raw" && fn != "FromRaw" || len(call.Args) < 2 {
			return
		}

		value := pass.TypesInfo.Types[call.Args[1]].Value
		if value == nil || value.Kind() != constant.String {
			return
		}

		if catalog == nil {
			catalog = newCatalog(pass, own)
			catalog.naming = catalog.naming || moduleNames(pass)
		}

		if catalog.naming {
			return
		}

		result, ok := pgselect.Check(constant.StringVal(value), catalog.lookup)
		if !ok {
			return
		}

		reported := map[string]bool{}

		report := func(message string) {
			if !reported[message] {
				reported[message] = true
				pass.Reportf(call.Args[1].Pos(), "%s", message)
			}
		}

		for _, m := range result.Missing {
			report(catalog.missing(m))
		}
	})
}

// findTables records the table each model's Configure method names.
func findTables(pass *analysis.Pass) {
	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "Configure" || fn.Recv == nil || fn.Body == nil {
				continue
			}

			model := receiverType(pass, fn)
			if model == nil || !configures(pass.TypesInfo.Defs[fn.Name]) {
				continue
			}

			if fact, ok := configuredTable(pass, fn); ok {
				pass.ExportObjectFact(model.Obj(), fact)
			}
		}
	}
}

// configuredTable reads the table and schema a Configure method sets, and
// reports false if it sets neither and cannot. A name is known only when one
// call that always runs sets it to a constant. A view, and a table ant's
// migrations leave alone, may have columns the model does not map, so their
// table is unknown.
func configuredTable(pass *analysis.Pass, fn *ast.FuncDecl) (*tableFact, bool) {
	run := builderRuns(pass, fn)
	fact := &tableFact{}

	var (
		tables, schemas int
		unmanaged       bool
	)

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		_, recv, args, ok := methodCall(pass, call)
		if builder := antType(
			recv,
		); !ok || builder == nil ||
			builder.Obj().Name() != "ModelBuilder" {
			return true
		}

		var into *string

		switch ast.Unparen(indexed(call.Fun)).(*ast.SelectorExpr).Sel.Name {
		case "View", "ExcludeFromMigrations":
			unmanaged = true

			return true
		case "Table":
			tables++
			into = &fact.Table
		case "Schema":
			schemas++
			into = &fact.Schema
		default:
			return true
		}

		var value constant.Value

		if len(args) == 1 {
			value = pass.TypesInfo.Types[args[0]].Value
		}

		if !run.direct[call] || value == nil || value.Kind() != constant.String {
			fact.Unknown = true
		} else {
			*into = constant.StringVal(value)
		}

		return true
	})

	if tables == 0 && schemas == 0 && !run.escaped && !unmanaged {
		return nil, false
	}

	if tables > 1 || schemas > 1 || run.escaped || run.returns || unmanaged {
		fact.Unknown = true
	}

	if fact.Unknown {
		return &tableFact{Unknown: true}, true
	}

	return fact, true
}

// findModels returns the models this package names as type arguments of
// ant.Table, and of ant.ModelBuilder for a type with a Configure method, in
// the order they first appear,
// by file name and offset: token.Pos alone orders files as they were parsed,
// which may change from run to run, and the fact with it.
func findModels(pass *analysis.Pass) []rawModel {
	type use struct {
		at    token.Position
		model types.Type
	}

	var uses []use

	for id, instance := range pass.TypesInfo.Instances {
		object := pass.TypesInfo.Uses[id]
		if object == nil || object.Pkg() == nil || object.Pkg().Path() != antPath ||
			!modelGenerics[object.Name()] || instance.TypeArgs.Len() == 0 {
			continue
		}

		model := instance.TypeArgs.At(0)
		if object.Name() == "ModelBuilder" && !hasConfigure(model) {
			continue
		}

		uses = append(uses, use{pass.Fset.Position(id.Pos()), model})
	}

	slices.SortFunc(uses, func(a, b use) int {
		return cmp.Or(
			cmp.Compare(a.at.Filename, b.at.Filename),
			cmp.Compare(a.at.Offset, b.at.Offset),
		)
	})

	var out []rawModel

	seen := map[string]bool{}

	for _, u := range uses {
		model, ok := rawModelOf(pass, u.model)
		if ok && !seen[model.Key] {
			seen[model.Key] = true
			out = append(out, model)
		}
	}

	return out
}

// hasConfigure reports whether t, or a pointer to it, has a Configure method.
func hasConfigure(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}

	object, _, _ := types.LookupFieldOrMethod(
		types.NewPointer(named),
		true,
		named.Obj().Pkg(),
		"Configure",
	)
	_, ok = object.(*types.Func)

	return ok
}

// rawModelOf maps a model to its table and columns, or reports false for one
// the analyzer cannot map for sure: a generic one, one whose Configure names a
// table it cannot read, or one that gets Configure from a struct it embeds.
func rawModelOf(pass *analysis.Pass, t types.Type) (rawModel, bool) {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.TypeArgs().Len() > 0 || named.TypeParams().Len() > 0 || isValueType(named) {
		return rawModel{}, false
	}

	object, _, _ := types.LookupFieldOrMethod(
		types.NewPointer(named),
		true,
		named.Obj().Pkg(),
		"Configure",
	)

	if method, ok := object.(*types.Func); ok {
		recv := method.Type().(*types.Signature).Recv()
		if recv == nil {
			return rawModel{}, false
		}

		owner := types.Unalias(recv.Type())
		if pointer, ok := owner.(*types.Pointer); ok {
			owner = types.Unalias(pointer.Elem())
		}

		if owner, ok := owner.(*types.Named); !ok || owner.Origin() != named.Origin() {
			return rawModel{}, false
		}
	}

	model := rawModel{
		Key:   types.TypeString(named, nil),
		Type:  name(named),
		Table: tableName(named.Obj().Name()),
	}

	fact := new(tableFact)
	if pass.ImportObjectFact(named.Obj(), fact) {
		if fact.Unknown {
			return rawModel{}, false
		}

		model.Table = cmp.Or(fact.Table, model.Table)
		model.Schema = fact.Schema
	}

	model.Columns, ok = columnsOf(named)

	return model, ok
}

// columnsOf returns the columns ant maps a struct to, as internal/meta's walk
// does, or false for one ant refuses, such as one that embeds a pointer to a
// struct.
func columnsOf(t types.Type) ([]rawColumn, bool) {
	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return nil, false
	}

	var out []rawColumn

	if !walkColumns(st, "", "", &out) {
		return nil, false
	}

	return out, true
}

func walkColumns(st *types.Struct, path, prefix string, out *[]rawColumn) bool {
	for i := range st.NumFields() {
		f := st.Field(i)

		tag, ok := parseAntTag(reflect.StructTag(st.Tag(i)).Get("ant"))
		if !ok {
			return false
		}

		embeddedStruct := f.Embedded() && isStruct(f.Type()) && !isValueType(f.Type())
		embeddedPointer := false

		if pointer, ok := types.Unalias(f.Type()).(*types.Pointer); ok && f.Embedded() {
			embeddedPointer = isModelStruct(pointer.Elem())
		}

		if !f.Exported() && !embeddedStruct && !embeddedPointer || tag.skip {
			continue
		}

		name := path + f.Name()

		switch {
		case embeddedPointer:
			return false
		case embeddedStruct, tag.embedded:
			inner, ok := f.Type().Underlying().(*types.Struct)
			if !ok || !walkColumns(inner, name+".", prefix+tag.prefix, out) {
				return false
			}

			continue
		case isRelation(f.Type()):
			continue
		}

		column := tag.column
		if column == "" {
			column = columnName(f.Name())
		}

		*out = append(*out, rawColumn{Column: prefix + column, Field: name})
	}

	return true
}

// antTag is what of an ant struct tag names columns.
type antTag struct {
	column   string
	prefix   string
	skip     bool
	embedded bool
}

// parseAntTag reads an ant tag, or reports false for one with a column or
// prefix key but no value, which ant refuses.
func parseAntTag(s string) (antTag, bool) {
	var out antTag

	for _, part := range tagParts(s) {
		key, value, _ := strings.Cut(strings.TrimSpace(part), "=")

		switch strings.TrimSpace(key) {
		case "-":
			out.skip = true
		case "embedded":
			out.embedded = true
		case "column", "prefix":
			if strings.TrimSpace(value) == "" {
				return out, false
			}

			if strings.TrimSpace(key) == "column" {
				out.column = value
			} else {
				out.prefix = value
			}
		}
	}

	return out, true
}

// tagParts splits a tag on commas, except inside parentheses or quotes, as
// internal/meta's does, so a default can be an expression such as
// coalesce(a, 0).
func tagParts(s string) []string {
	var parts []string

	depth, start := 0, 0
	quoted := false

	for i, r := range s {
		switch {
		case r == '\'':
			quoted = !quoted
		case quoted:
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ',' && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}

	return append(parts, s[start:])
}

func isStruct(t types.Type) bool {
	_, ok := t.Underlying().(*types.Struct)

	return ok
}

// isValueType reports whether t is one column's value, as internal/meta's
// IsValue does: anything but a struct, time.Time, a netip.Addr or
// netip.Prefix, which ant reads itself, and types that convert themselves.
func isValueType(t types.Type) bool {
	if !isStruct(t) || converts(t) {
		return true
	}

	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}

	switch named.Obj().Pkg().Path() {
	case "time":
		return named.Obj().Name() == "Time"
	case "net/netip":
		name := named.Obj().Name()

		return name == "Addr" || name == "Prefix"
	}

	return false
}

// converts reports whether t is a driver.Valuer or *t an sql.Scanner, judged by
// the methods' names.
func converts(t types.Type) bool {
	return hasMethod(t, "Value") || hasMethod(types.NewPointer(t), "Scan")
}

func hasMethod(t types.Type, method string) bool {
	set := types.NewMethodSet(t)

	for i := range set.Len() {
		if set.At(i).Obj().Name() == method {
			return true
		}
	}

	return false
}

// isModelStruct reports whether t can be a relation's target: a struct that is
// no value, with an exported field.
func isModelStruct(t types.Type) bool {
	if isValueType(t) {
		return false
	}

	st := t.Underlying().(*types.Struct)

	for i := range st.NumFields() {
		if st.Field(i).Exported() {
			return true
		}
	}

	return false
}

// isRelation reports whether a field of type t is a relation rather than a
// column: a slice of models or a pointer to one, that does not convert itself.
func isRelation(t types.Type) bool {
	if converts(t) {
		return false
	}

	switch t := types.Unalias(t).Underlying().(type) {
	case *types.Slice:
		return isModelStruct(t.Elem())
	case *types.Pointer:
		return isModelStruct(t.Elem())
	}

	return false
}

// columnName converts a Go field name to snake_case, as internal/meta's
// ColumnName does: UserID becomes user_id.
func columnName(name string) string {
	var b strings.Builder

	runes := []rune(name)
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) {
			prevLower := unicode.IsLower(runes[i-1])

			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if prevLower || nextLower {
				b.WriteByte('_')
			}
		}

		b.WriteRune(unicode.ToLower(r))
	}

	return b.String()
}

// tableName converts a type name to its table name, as internal/meta's
// TableName does.
func tableName(name string) string {
	s := columnName(name)

	switch {
	case strings.HasSuffix(s, "s"),
		strings.HasSuffix(s, "x"),
		strings.HasSuffix(s, "ch"),
		strings.HasSuffix(s, "sh"):
		return s + "es"
	case strings.HasSuffix(s, "y") && len(s) > 1 && !strings.ContainsAny(s[len(s)-2:len(s)-1], "aeiou"):
		return s[:len(s)-1] + "ies"
	}

	return s + "s"
}

// rawCatalog is the tables of the models a package can see.
type rawCatalog struct {
	tables map[string]*rawTable // by schema.table, with no schema as .table
	byID   []*rawTable
	naming bool
}

// rawTable is a table and the models mapped to it, whose columns it unites.
type rawTable struct {
	name   string
	table  *pgselect.Table
	models []rawModel
}

// newCatalog gathers the models of this package and of those it imports.
func newCatalog(pass *analysis.Pass, own *modelsFact) *rawCatalog {
	c := &rawCatalog{tables: map[string]*rawTable{}, naming: own.Naming}
	seen := map[string]bool{}

	add := func(f *modelsFact) {
		c.naming = c.naming || f.Naming

		for _, m := range f.Models {
			if seen[m.Key] {
				continue
			}

			seen[m.Key] = true
			key := m.Schema + "." + m.Table

			t := c.tables[key]
			if t == nil {
				t = &rawTable{
					name:  strings.TrimPrefix(key, "."),
					table: &pgselect.Table{ID: len(c.byID), Columns: map[string]bool{}},
				}
				c.tables[key] = t
				c.byID = append(c.byID, t)
			}

			t.models = append(t.models, m)

			// MySQL, MariaDB, SQLite and SQL Server match names in any case,
			// so a column tagged UserName is found as username too.
			for _, column := range m.Columns {
				t.table.Columns[column.Column] = true
				t.table.Columns[strings.ToLower(column.Column)] = true
			}
		}
	}

	add(own)

	facts := pass.AllPackageFacts()
	slices.SortFunc(facts, func(a, b analysis.PackageFact) int {
		return cmp.Compare(a.Package.Path(), b.Package.Path())
	})

	for _, f := range facts {
		if models, ok := f.Fact.(*modelsFact); ok && f.Package != pass.Pkg {
			add(models)
		}
	}

	return c
}

// lookup finds a table as PostgreSQL would on the default search path, where a
// model with no schema is in public.
func (c *rawCatalog) lookup(schema, name string) *pgselect.Table {
	if t := c.tables[schema+"."+name]; t != nil {
		return t.table
	}

	if schema == "public" {
		if t := c.tables["."+name]; t != nil {
			return t.table
		}
	}

	return nil
}

// missing writes the report of a column no table has.
func (c *rawCatalog) missing(m pgselect.Missing) string {
	var (
		where   []string
		columns []rawColumn
	)

	for _, table := range m.Tables {
		if table == nil {
			continue
		}

		t := c.byID[table.ID]

		var models []string

		for _, model := range t.models {
			models = append(models, model.Type)

			for _, column := range model.Columns {
				columns = append(columns, rawColumn{column.Column, model.Type + "." + column.Field})
			}
		}

		where = append(where, fmt.Sprintf("%s (%s)", t.name, strings.Join(models, ", ")))
	}

	message := fmt.Sprintf(
		"column %s is not in %s",
		quoteName(m.Column),
		strings.Join(where, " or "),
	)

	if near, ok := closest(m.Column, columns); ok {
		message += fmt.Sprintf("; did you mean %s (%s)?", near.Field, near.Column)
	}

	return message
}

// moduleNaming holds, by module directory, whether the module's code calls
// WithNaming or WithConvention.
var moduleNaming sync.Map

// moduleNames reports whether the module of pass's package may set a naming
// or a convention, in a package this one does not import, such as main. It
// reads the module's Go files as text, once a run, and errs toward yes: a name
// in a comment counts too. Those files are no input of the pass, so go vet's
// cache may keep a result after one of them changes (decision 221).
func moduleNames(pass *analysis.Pass) bool {
	if len(pass.Files) == 0 {
		return false
	}

	dir, err := filepath.Abs(filepath.Dir(pass.Fset.File(pass.Files[0].FileStart).Name()))
	if err != nil {
		return true
	}

	root := moduleDir(dir)
	if root == "" {
		return false
	}

	if found, ok := moduleNaming.Load(root); ok {
		return found.(bool)
	}

	found := namesIn(root)
	moduleNaming.Store(root, found)

	return found
}

// moduleDir returns the directory of the go.mod that holds dir, or "" if
// there is none, or if the way up passes a testdata or vendor directory, whose
// packages are no part of the module above them.
func moduleDir(dir string) string {
	for {
		if base := filepath.Base(dir); base == "testdata" || base == "vendor" {
			return ""
		}

		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}

		dir = parent
	}
}

// namesIn reports whether a Go file of the module at root, not a test, calls
// WithNaming or WithConvention, as far as its text says. Nested modules,
// testdata, vendor, and hidden directories are left out, as the go command
// leaves them out of the module. A file it cannot read counts as a call.
func namesIn(root string) bool {
	found := false

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			found = true

			return fs.SkipAll
		case d.IsDir() && path != root:
			name := d.Name()
			if name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") ||
				strings.HasPrefix(name, "_") {
				return fs.SkipDir
			}

			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return fs.SkipDir
			}

			return nil
		case d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
			return nil
		}

		text, err := os.ReadFile(path)
		if err != nil || bytes.Contains(text, []byte("WithNaming(")) ||
			bytes.Contains(text, []byte("WithConvention(")) {
			found = true

			return fs.SkipAll
		}

		return nil
	})

	return found
}

// quoteName writes a name as it would have to be written in SQL to mean it.
func quoteName(s string) string {
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
		}
	}

	return s
}

// closest returns the column meant by name: that of a field whose own name
// gives name by the convention, as mail is for Mail renamed e_mail, or else the
// column nearest to name by edit distance, if one is near enough to be a
// misspelling of it: one edit for a name under five letters, a third of its
// length for a longer one, so that a short name does not match anything.
func closest(name string, columns []rawColumn) (rawColumn, bool) {
	var (
		best rawColumn
		dist = -1
	)

	for _, column := range columns {
		field := column.Field[strings.LastIndex(column.Field, ".")+1:]
		if columnName(field) == name {
			return column, true
		}
	}

	for _, column := range columns {
		if d := distance(strings.ToLower(name), column.Column); dist < 0 || d < dist {
			best, dist = column, d
		}
	}

	limit := len([]rune(name)) / 3

	if len([]rune(name)) < 5 {
		limit = 1
	}

	if dist < 0 || dist > limit {
		return rawColumn{}, false
	}

	return best, true
}

// distance is the edit distance between a and b, where swapping two letters
// side by side, the commonest slip, is one edit, as in emial for email.
func distance(a, b string) int {
	x, y := []rune(a), []rune(b)

	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}

	for j := range d[0] {
		d[0][j] = j
	}

	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1

			if x[i-1] == y[j-1] {
				cost = 0
			}

			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)

			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}

	return d[len(x)][len(y)]
}
