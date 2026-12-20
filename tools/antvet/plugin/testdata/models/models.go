// want package:"models Country=countries"

// Package models declares the probes and keys the shop package uses, which reach
// antvet there as facts.
package models

import "github.com/skudra-go/ant"

type User struct {
	ID  int64
	Age int
}

// Country's key is its code, not its ID.
type Country struct { // want Country:"key Code"
	ID   int64
	Code string
}

func (Country) Configure(b *ant.ModelBuilder[Country]) {
	b.Key(&Countries.Code)
}

var (
	Users     = ant.Fields[User]()    // want Users:"probe of example.com/shop/models.User"
	Countries = ant.Fields[Country]() // want Countries:"probe of example.com/shop/models.Country"
)
