package valuer

import "github.com/skudra-go/ant/qb"

// OnlyParams reports whether every result of c is a bound value, so that none
// gives the CASE a type.
func OnlyParams(c qb.Case) bool {
	for _, w := range c.Whens {
		if _, ok := qb.ParamOf(w.Then); !ok {
			return false
		}
	}

	if c.Else == nil {
		return true
	}

	_, ok := qb.ParamOf(c.Else)

	return ok
}
