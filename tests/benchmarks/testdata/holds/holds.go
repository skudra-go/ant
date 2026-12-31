// Package holds is a package of an application that holds its context and calls
// nothing on it. TestCodeOfAPackageThatHoldsTheContext counts what that compiles.
package holds

import "github.com/skudra-go/ant/tests/benchmarks/testdata/holds/store"

// Service holds the context.
type Service struct{ DB *store.DB }
