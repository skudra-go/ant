package fixture

import (
	"context"
	"fmt"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
)

// MaxParameters is how many bound values a statement of FewParameters takes.
const MaxParameters = 20

// FewParameters is a dialect that takes MaxParameters bound values in a
// statement, so that ant splits a statement of few rows, where databases take
// thousands of values.
type FewParameters struct {
	dialect.Dialect
}

// Syntax implements dialect.Dialect.
func (d FewParameters) Syntax() *dialect.Syntax {
	syntax := *dialect.SyntaxOf(d.Dialect)
	syntax.MaxParameters = MaxParameters

	return &syntax
}

// RefuseMoreParameters is an interceptor that fails a statement with more than
// MaxParameters bound values, which the database behind FewParameters would take.
type RefuseMoreParameters struct{}

// Before implements ant.Interceptor.
func (RefuseMoreParameters) Before(
	ctx context.Context,
	s *ant.Statement,
) (context.Context, error) {
	if len(s.Args) > MaxParameters {
		return ctx, fmt.Errorf("%d bound values, over %d: %s", len(s.Args), MaxParameters, s.SQL)
	}

	return ctx, nil
}

// After implements ant.Interceptor.
func (RefuseMoreParameters) After(context.Context, *ant.Statement, ant.Outcome) {}
