package analyzer

import (
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// modelRef is a struct this package names as an ant model, and where it
// names it: the type argument of ant.Table, or the receiver of Configure.
// A DeletedAt declared in another package is reported there, since that
// package's own run does not know the struct is a model.
type modelRef struct {
	typ    types.Type
	anchor token.Pos
}

// deletedAtReport is one plain DeletedAt found on a model, held until every
// model has been walked: the same field is reached through each table that
// can reach its model, and is reported once, at its own model's Table where
// there is one, else at the nearest table that reaches it. depth is how many
// relations the walk crossed to reach the model, so the model's own Table,
// at depth zero, wins over a table that reaches it through a relation.
type deletedAtReport struct {
	at    token.Pos
	owner types.Type
	field types.Type
	depth int
}

// checkDeletedAt reports a model field named DeletedAt whose type is not
// ant.DeletedAt: ant stores it as a plain column, so a delete removes the row
// for good where the name promises a soft delete (#845). Only a struct named
// as a model by ant.Table or a Configure method is judged, so a projection
// named by ant.Fields or ant.Query, and a plain struct that happens to carry
// such a field, are left alone. A field in a struct the model embeds, or in
// one an ant:"embedded" field holds, counts as the model's, and so does a
// model reached through a relation, a named slice of models included. A
// field tagged ant:"-", and everything under an embedded struct tagged so,
// is not mapped and is left alone, and neither is a field that is not
// exported and not embedded, which ant does not map either.
func checkDeletedAt(pass *analysis.Pass) {
	here := map[string]bool{}

	for _, file := range pass.Files {
		here[pass.Fset.File(file.Pos()).Name()] = true
	}

	found := map[string]deletedAtReport{}
	order := []string{}

	for _, model := range models(pass) {
		checkDeletedAtIn(
			pass,
			model.typ,
			model.typ,
			here,
			found,
			&order,
			map[string]bool{},
			model.anchor,
			0,
		)
	}

	for _, key := range order {
		report := found[key]

		owner := ownerName(pass, report.owner)
		if owner != "" {
			owner += "."
		}

		pass.Reportf(
			report.at,
			"%sDeletedAt is %s, a plain column ant does not soft-delete: "+
				"use ant.DeletedAt for a soft delete",
			owner,
			types.TypeString(report.field, func(p *types.Package) string {
				return p.Name()
			}),
		)
	}
}

// ownerName writes the model a DeletedAt belongs to as a report names it:
// its package too when it is declared in another package, where the report
// lands on a Table that may name some other model first, as in
// models.Draft.DeletedAt.
func ownerName(pass *analysis.Pass, t types.Type) string {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return ""
	}

	if pkg := named.Obj().Pkg(); pkg != nil && pkg != pass.Pkg {
		return pkg.Name() + "." + named.Obj().Name()
	}

	return named.Obj().Name()
}

// models returns the structs this package names as ant models, in the order they are
// named in, so that a field several of them reach is reported at the same one each time.
func models(pass *analysis.Pass) []modelRef {
	var out []modelRef

	add := func(t types.Type, anchor token.Pos) {
		if t == nil {
			return
		}

		for i, seen := range out {
			if types.Identical(seen.typ, t) {
				if comparePos(pass, anchor, seen.anchor) < 0 {
					out[i].anchor = anchor
				}

				return
			}
		}

		out = append(out, modelRef{t, anchor})
	}

	anchors := tableAnchors(pass)

	for id, instance := range pass.TypesInfo.Instances {
		object := pass.TypesInfo.Uses[id]
		if object == nil || object.Pkg() == nil || object.Pkg().Path() != antPath {
			continue
		}

		if object.Name() == "Table" && instance.TypeArgs.Len() > 0 {
			anchor := anchors[id]
			if anchor == token.NoPos {
				anchor = id.Pos()
			}

			add(instance.TypeArgs.At(0), anchor)
		}
	}

	for _, file := range pass.Files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name.Name != "Configure" || fn.Recv == nil {
				continue
			}

			if model := receiverType(pass, fn); model != nil &&
				configures(pass.TypesInfo.Defs[fn.Name]) {
				add(model, fn.Recv.List[0].Type.Pos())
			}
		}
	}

	slices.SortFunc(out, func(a, b modelRef) int {
		return comparePos(pass, a.anchor, b.anchor)
	})

	return out
}

// comparePos orders two positions by file name and place in the file. A token.Pos alone
// orders files as they were parsed, which differs between runs.
func comparePos(pass *analysis.Pass, a, b token.Pos) int {
	x, y := pass.Fset.Position(a), pass.Fset.Position(b)

	return cmp.Or(cmp.Compare(x.Filename, y.Filename), cmp.Compare(x.Offset, y.Offset))
}

// tableAnchors returns, for each written ant.Table, the position of its type
// argument, so a report on a model declared elsewhere lands on the model as
// written here.
func tableAnchors(pass *analysis.Pass) map[*ast.Ident]token.Pos {
	out := map[*ast.Ident]token.Pos{}

	for _, file := range pass.Files {
		ast.Inspect(file, func(n ast.Node) bool {
			index, ok := n.(*ast.IndexExpr)
			if !ok {
				return true
			}

			var id *ast.Ident

			switch x := ast.Unparen(index.X).(type) {
			case *ast.SelectorExpr:
				id = x.Sel
			case *ast.Ident:
				id = x
			}

			if id != nil {
				out[id] = index.Index.Pos()
			}

			return true
		})
	}

	return out
}

// checkDeletedAtIn judges the fields of t, a model or a struct it embeds.
// owner is the model those fields belong to: t itself at a Table, the model
// a relation reaches, or the model embedding t, so a DeletedAt in a base two
// models embed is each model's own, while one in a model three tables reach
// is that model's, reported once. fallback is where a DeletedAt declared in
// another package is reported: the embedding field when that is written
// here, else where the model was named. seen holds the structs already
// judged on this walk, so a relation back to a model already seen does not
// go round again.
func checkDeletedAtIn(
	pass *analysis.Pass,
	t types.Type,
	owner types.Type,
	here map[string]bool,
	found map[string]deletedAtReport,
	order *[]string,
	seen map[string]bool,
	fallback token.Pos,
	depth int,
) {
	t = types.Unalias(t)
	if pointer, ok := t.(*types.Pointer); ok {
		t = types.Unalias(pointer.Elem())
	}

	// The same struct reached at another place, as gorm.Model embedded in
	// a model and in its relation, is judged there too; the places are the
	// fields and anchors written in this package, so this still ends.
	key := types.TypeString(t, nil) + "@" + pass.Fset.Position(fallback).String()
	if seen[key] {
		return
	}

	seen[key] = true

	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return
	}

	for i := range st.NumFields() {
		field := st.Field(i)
		tag := antTag(st.Tag(i))

		if tag["-"] {
			continue
		}

		if field.Name() == "DeletedAt" && plainDeletedAt(field.Type()) {
			at := field.Pos()
			if !here[pass.Fset.Position(at).Filename] {
				at = fallback
			}

			key := types.TypeString(owner, func(p *types.Package) string {
				return p.Path()
			}) + "@" +
				pass.Fset.Position(field.Pos()).String()

			if prior, ok := found[key]; !ok {
				found[key] = deletedAtReport{at, owner, field.Type(), depth}
				*order = append(*order, key)
			} else if depth < prior.depth {
				found[key] = deletedAtReport{at, owner, field.Type(), depth}
			}
		}

		if !field.Exported() && !field.Embedded() {
			continue
		}

		under := fallback

		if here[pass.Fset.Position(field.Pos()).Filename] {
			under = field.Pos()
		}

		switch {
		case field.Embedded() && isStruct(field.Type()),
			tag["embedded"] && isStruct(field.Type()):
			checkDeletedAtIn(
				pass, field.Type(), owner, here, found, order, seen, under, depth,
			)
		default:
			if target, ok := relationTarget(field.Type()); ok {
				checkDeletedAtIn(
					pass, target, target, here, found, order, seen, under, depth+1,
				)
			}
		}
	}
}

// antTag returns the keys of a field's ant tag, as ant reads them: split on
// commas outside parentheses and quotes, each key before any =.
func antTag(tag string) map[string]bool {
	out := map[string]bool{}

	s := reflect.StructTag(tag).Get("ant")

	depth, start, quoted := 0, 0, false

	parts := []string{}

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

	for _, part := range append(parts, s[start:]) {
		key, _, _ := strings.Cut(strings.TrimSpace(part), "=")
		if key = strings.TrimSpace(key); key != "" {
			out[key] = true
		}
	}

	return out
}

// relationTarget returns the model a relation field points to, as ant reads
// one: a slice of structs, or a pointer to one, that is no single column's
// value. A type that converts itself, with a Scan or a Value method, is a
// value, as are time.Time and the types ant reads itself.
func relationTarget(t types.Type) (types.Type, bool) {
	// A named slice of models, as type Kids []Kid, is a relation as the
	// slice it is made from is, and so is a named pointer to one.
	t = types.Unalias(t)
	if _, named := t.(*types.Named); named {
		switch t.Underlying().(type) {
		case *types.Slice, *types.Pointer:
			t = t.Underlying()
		}
	}

	switch u := t.(type) {
	case *types.Slice:
		t = types.Unalias(u.Elem())
	case *types.Pointer:
		t = types.Unalias(u.Elem())
	default:
		return nil, false
	}

	if _, named := t.(*types.Named); named {
		if pointer, ok := t.Underlying().(*types.Pointer); ok {
			t = types.Unalias(pointer.Elem())
		}
	}

	st, ok := t.Underlying().(*types.Struct)
	if !ok || named(t, "time", "Time") || named(t, antPath, "DeletedAt") {
		return nil, false
	}

	exported := false

	for i := range st.NumFields() {
		exported = exported || st.Field(i).Exported()
	}

	if !exported || converts(t) {
		return nil, false
	}

	return t, true
}

// converts reports whether t, or a pointer to it, has a Scan or a Value
// method, so ant stores it as one column.
func converts(t types.Type) bool {
	for _, typ := range []types.Type{t, types.NewPointer(t)} {
		methods := types.NewMethodSet(typ)

		for i := range methods.Len() {
			switch methods.At(i).Obj().Name() {
			case "Scan", "Value":
				return true
			}
		}
	}

	return false
}

// plainDeletedAt reports whether t is a time a DeletedAt field is written as
// in other ORMs and in plain Go, none of which turns soft deletes on.
func plainDeletedAt(t types.Type) bool {
	t = types.Unalias(t)

	if pointer, ok := t.(*types.Pointer); ok {
		return named(pointer.Elem(), "time", "Time") ||
			named(pointer.Elem(), antPath, "DeletedAt")
	}

	switch {
	case named(t, "time", "Time"),
		named(t, "database/sql", "NullTime"),
		named(t, "gorm.io/gorm", "DeletedAt"):
		return true
	}

	if named(t, "database/sql", "Null") {
		args := t.(*types.Named).TypeArgs()

		return args.Len() == 1 && named(args.At(0), "time", "Time")
	}

	return false
}

// named reports whether t, aliases resolved, is the named type name of the
// package at path.
func named(t types.Type, path, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)

	return ok && n.Obj().Name() == name && n.Obj().Pkg() != nil &&
		n.Obj().Pkg().Path() == path
}
