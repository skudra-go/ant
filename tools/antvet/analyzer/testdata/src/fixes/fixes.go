package fixes

import (
	"github.com/skudra-go/ant"
	"models"
)

type User struct {
	ID  int64
	Age int
}

type Address struct {
	City string
}

type Account struct {
	ID      int64
	Address Address
}

// Order has two probes, so no fix can be sure which one is meant.
type Order struct {
	ID    int64
	Total int
}

var (
	Users    = ant.Fields[User]()    // want Users:"probe of fixes.User"
	Accounts = ant.Fields[Account]() // want Accounts:"probe of fixes.Account"
	Orders   = ant.Fields[Order]()   // want Orders:"probe of fixes.Order"
	Latest   = ant.Fields[Order]()   // want Latest:"probe of fixes.Order"
)

// A model with one probe in the package gets a fix.
func local() {
	var u User

	ant.Gt(&u.Age, 18) // want `not of an ordinary variable`
}

// So does a pointer to it.
func pointer(u *User) {
	ant.Gt(&u.Age, 18) // want `not of an ordinary variable`
}

// A field of a field is a path from the same root.
func nested() {
	var a Account

	ant.Eq(&a.Address.City, "Riga") // want `not of an ordinary variable`
}

// A model with two probes is reported without a fix.
func ambiguous() {
	var o Order

	ant.Gt(&o.Total, 1) // want `not of an ordinary variable`
}

// A model of an imported package, with one exported probe there, is written
// through the import the file already has.
func imported() {
	var c models.Country

	ant.Eq(&c.Code, "LV") // want `not of an ordinary variable`
}

// A probe that a local name hides cannot be named, so there is no fix.
func shadowed() {
	var u User

	Users := 1
	_ = Users

	ant.Gt(&u.Age, 18) // want `not of an ordinary variable`
}

// A field of an element is not a variable's, so there is no fix.
func element(list []User) {
	ant.Gt(&list[0].Age, 18) // want `not of an ordinary variable`
}
