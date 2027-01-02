package api

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// A method of Table, Query or ModelBuilder that has no type parameter of its own is
// compiled again for each model, called or not: in every package that names the struct of
// tables, and for Query, in every package that builds a query (decisions 355 and 373).
// Reflection doesn't see a method with type parameters, so it lists the ones that have none.
func TestMethodsOfTableQueryAndModelBuilderAreLazy(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[*ant.Table[int]](),
		reflect.TypeFor[*ant.Query[int]](),
		reflect.TypeFor[*ant.ModelBuilder[int]](),
	} {
		var plain []string

		for method := range typ.Methods() {
			plain = append(plain, method.Name)
		}

		require.Empty(
			t,
			plain,
			"these methods of %s slow down the build of every application. Give each a type "+
				"parameter that its arguments use, as Where[C Cond](c ...C) has, or [L Lazy](_ ...L) "+
				"if it takes none (decisions 355 and 373)",
			typ,
		)
	}
}
