package example

import "github.com/skudra-go/ant"

type Profile struct {
	City string   `json:"city"`
	Tags []string `json:"tags"`
}

type Customer struct {
	ID   int64
	Meta ant.JSON[Profile]
}

var Customers = ant.Fields[Customer]() // want Customers:"probe of example.Customer"

// The JSON conditions take a field pointer, as Eq does: a probe's, or one into
// a JSON column's value through V, and never an ordinary variable's.
func jsonFields() {
	_ = ant.Eq(&Customers.Meta.V.City, "Riga")
	_ = ant.JSONText(&Customers.Meta, "city")
	_ = ant.JSONContains(&Customers.Meta.V.Tags, []string{"vip"})
	_ = ant.JSONHasKey(&Customers.Meta, "city")
	_ = ant.JSONHas(&Customers.Meta.V.City)
	_ = ant.JSONLength(&Customers.Meta.V.Tags)

	c := &Customer{}
	_ = ant.JSONText(&c.Meta, "city")                     // want `not of an ordinary variable`
	_ = ant.JSONContains(&c.Meta.V.Tags, []string{"vip"}) // want `not of an ordinary variable`
	_ = ant.JSONHasKey(&c.Meta, "city")                   // want `not of an ordinary variable`
	_ = ant.JSONHas(&c.Meta.V.City)                       // want `not of an ordinary variable`
	_ = ant.JSONLength(&c.Meta.V.Tags)                    // want `not of an ordinary variable`
}
