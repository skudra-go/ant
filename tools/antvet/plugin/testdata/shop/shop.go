// want package:"models User=users Country=countries"

// Package shop has one mistake of each kind that antvet reports, beside the
// right way to write it.
package shop

import (
	"context"

	"github.com/skudra-go/ant"

	"example.com/shop/models"
)

func Queries(
	ctx context.Context,
	users *ant.Table[models.User],
	countries *ant.Table[models.Country],
) {
	_, _ = users.Where(ant.Gt(&models.Users.Age, 18)).All(ctx)

	var age int

	_, _ = users.Where(ant.Gt(&age, 18)).All(ctx) // want `ant.Gt needs a field of a probe from ant.Fields, not of an ordinary variable`

	_, _ = users.Where(ant.Gt(&models.Countries.ID, 1)).All(ctx) // want `condition on Country in a query of User`

	_, _ = countries.Find(ctx, "lv")

	_, _ = countries.Find(ctx, 1) // want `Find key is int, and Country has a key of type string`
}
