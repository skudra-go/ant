package api

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
)

// A method of Table or ModelBuilder that has no type parameter of its own is compiled
// again for each model, in every package that names the struct of tables, called or not.
// One that reaches Query brings all of Query's methods with it (decision 355). Reflection
// doesn't see a method with type parameters, so it lists the ones that have none.
func TestMethodsOfTableAndModelBuilderAreLazy(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[*ant.Table[int]](),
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
				"if it takes none (decision 355)",
			typ,
		)
	}
}
