package analyzer

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
)

// modelTypes lists the ant types and functions whose first type argument is a
// model, so a struct named there is one ant reads.
var modelTypes = map[string]bool{
	"Fields":       true,
	"Table":        true,
	"Query":        true,
	"ModelBuilder": true,
	"Merger":       true,
}

// checkDeletedAt reports a model field named DeletedAt whose type is not
// ant.DeletedAt: ant stores it as a plain column, so a delete removes the row
// for good where the name promises a soft delete (#845). Only a struct the
// package itself names as a model, in a Table, a probe, a query or a
// Configure method, is judged, so a plain struct that happens to carry such a
// field is left alone, and a field in a struct the model embeds counts as the
// model's. A field declared in another package is that package's to report.
func checkDeletedAt(pass *analysis.Pass) {
	here := map[string]bool{}

	for _, file := range pass.Files {
		here[pass.Fset.File(file.Pos()).Name()] = true
	}

	reported := map[token.Pos]bool{}

	for _, model := range models(pass) {
		checkDeletedAtIn(pass, model, here, reported, map[types.Type]bool{})
	}
}

// models returns the structs this package names as ant models.
func models(pass *analysis.Pass) []types.Type {
	var out []types.Type

	add := func(t types.Type) {
		if t == nil {
			return
		}

		for _, seen := range out {
			if types.Identical(seen, t) {
				return
			}
		}

		out = append(out, t)
	}

	for id, instance := range pass.TypesInfo.Instances {
		object := pass.TypesInfo.Uses[id]
		if object == nil || object.Pkg() == nil || object.Pkg().Path() != antPath {
			continue
		}

		if modelTypes[object.Name()] && instance.TypeArgs.Len() > 0 {
			add(instance.TypeArgs.At(0))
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
				add(model)
			}
		}
	}

	return out
}

func checkDeletedAtIn(
	pass *analysis.Pass,
	t types.Type,
	here map[string]bool,
	reported map[token.Pos]bool,
	seen map[types.Type]bool,
) {
	t = types.Unalias(t)
	if pointer, ok := t.(*types.Pointer); ok {
		t = types.Unalias(pointer.Elem())
	}

	if seen[t] {
		return
	}

	seen[t] = true

	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return
	}

	for i := range st.NumFields() {
		field := st.Field(i)

		if field.Name() == "DeletedAt" && plainDeletedAt(field.Type()) &&
			here[pass.Fset.Position(field.Pos()).Filename] &&
			!reported[field.Pos()] {
			reported[field.Pos()] = true

			pass.Reportf(
				field.Pos(),
				"DeletedAt is %s, a plain column ant does not soft-delete: "+
					"use ant.DeletedAt for a soft delete",
				types.TypeString(field.Type(), func(p *types.Package) string {
					return p.Name()
				}),
			)
		}

		if field.Embedded() {
			checkDeletedAtIn(pass, field.Type(), here, reported, seen)
		}
	}
}

// plainDeletedAt reports whether t is a time a DeletedAt field is written as
// in other ORMs and in plain Go, none of which turns soft deletes on.
func plainDeletedAt(t types.Type) bool {
	t = types.Unalias(t)

	if pointer, ok := t.(*types.Pointer); ok {
		return named(pointer.Elem(), "time", "Time")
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
