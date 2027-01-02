// Command linked uses a little of ant and links the packages an application
// does. TestUnusedMethodsAreNotLinked builds it, to see that what it doesn't use is
// left out.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/metrics"
	"github.com/skudra-go/ant/migrate"
	"github.com/skudra-go/ant/validate"
)

type user struct {
	ID    int64
	Name  string
	Posts []post
}

type post struct {
	ID     int64
	UserID int64
	Title  string
	User   *user
}

func (user) Configure(b *ant.ModelBuilder[user]) {
	b.Validate(&users.Name, validate.Required[string]())
}

func (*user) BeforeInsert(context.Context) error { return nil }

var (
	users = ant.Fields[user]()
	posts = ant.Fields[post]()
)

type appDB struct {
	ant.Context
	Users ant.Table[user]
	Posts ant.Table[post]
}

func run(ctx context.Context, d dialect.Dialect) error {
	db, err := ant.Open[appDB](
		ctx,
		d,
		os.Getenv("DATABASE_URL"),
		ant.WithLogger(slog.Default(), ant.LogValues()),
		ant.WithInterceptor(metrics.New()),
	)
	if err != nil {
		return err
	}

	if err := migrate.Up(ctx, db, migrate.Config{}); err != nil {
		return err
	}

	if err := db.Users.Insert(ctx, &user{Name: "Ann"}); err != nil {
		return err
	}

	found, err := db.Users.Where(ant.Eq(&users.Name, "Ann")).Include(&users.Posts).All(ctx)
	if err != nil {
		return err
	}

	if _, err := db.Posts.IncludeJoined(&posts.User).Page(ctx, 1, 20); err != nil {
		return err
	}

	if _, err := db.Users.Find(ctx, found[0].ID); err != nil {
		return err
	}

	found[0].Name = "Bea"

	return db.SaveChanges(ctx)
}

func main() {
	for _, d := range []dialect.Dialect{
		postgres.Dialect,
		mysql.Dialect,
		sqlite.Dialect,
		sqlserver.Dialect,
	} {
		fmt.Println(run(context.Background(), d))
	}
}
