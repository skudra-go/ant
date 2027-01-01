package renames

import (
	"context"

	"github.com/skudra-go/ant"
)

type User struct{ ID int64 }

type AppDB struct {
	ant.Context
	Users ant.Table[User]
}

// Repo embeds a query, so the old name is a method of its own type too.
type Repo struct{ *ant.Query[User] }

// Own has a method of the same name that is not ant's.
type Own struct{}

func (Own) Unfiltered() {}

func uses(ctx context.Context, db *AppDB, repo Repo) {
	_, _ = db.Users.Unfiltered().Count(ctx)                    // want `Table.Unfiltered is the old name of AllRows`
	_, _ = db.Users.Where().Unfiltered().Unfiltered().All(ctx) // want `Query.Unfiltered is the old name of AllRows` `Query.Unfiltered is the old name of AllRows`
	_ = repo.Unfiltered()                                      // want `Query.Unfiltered is the old name of AllRows`

	all := db.Users.Unfiltered[struct{}] // want `Table.Unfiltered is the old name of AllRows`
	_ = all()

	//antvet:ignore
	_ = db.Users.Unfiltered()

	Own{}.Unfiltered()
}

// allUsers is an old name as well.
//
// Deprecated: Use db.Users.AllRows.
func allUsers(db *AppDB) *ant.Query[User] { return db.Users.Unfiltered() }
