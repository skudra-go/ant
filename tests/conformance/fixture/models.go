package fixture

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// User is the main model, with posts.
type User struct {
	ant.Base
	Name  string
	Email string `ant:"unique"`
	Age   int
	Bio   *string
	Posts []Post
}

// Post belongs to a User.
type Post struct {
	ant.Base
	UserID    int64
	Title     string
	Published bool
	User      *User
}

// AppDB is the context of User and Post.
type AppDB struct {
	ant.Context
	Users ant.Table[User]
	Posts ant.Table[Post]
}

func (User) Configure(b *ant.ModelBuilder[User]) {
	b.Table("users")
	b.Index(&Users.Email).Unique()
	b.HasMany(&Users.Posts).ForeignKey(&Posts.UserID).OnDelete(ant.Cascade)
}

var (
	Users = ant.Fields[User]()
	Posts = ant.Fields[Post]()
)

var _ ant.Entity[User] = User{}

// OpenApp opens a context that tracks, as a session does, since most of these
// tests save what they load. The context Open returns by default does not.
func OpenApp(t *testing.T, target testdb.Target) *AppDB {
	t.Helper()
	app, err := ant.Open[AppDB](t.Context(), target.Dialect, target.DSN, ant.WithTracking(true))
	require.NoError(t, err)
	t.Cleanup(func() { app.Close() })

	return app
}

// SeedUsers inserts users from alternating name and age arguments.
func SeedUsers(t *testing.T, app *AppDB, pairs ...any) []*User {
	t.Helper()

	var users []*User

	for i := 0; i < len(pairs); i += 2 {
		name := pairs[i].(string)
		u := &User{Name: name, Email: fmt.Sprintf("%s@example.com", name), Age: pairs[i+1].(int)}
		require.NoError(t, app.Users.Insert(t.Context(), u))
		users = append(users, u)
	}

	return users
}

// OpenAndSeed opens AppDB and adds alice (30), bob (25) and carol (35).
func OpenAndSeed(t *testing.T, target testdb.Target) *AppDB {
	t.Helper()
	app := OpenApp(t, target)
	SeedUsers(t, app, "alice", 30, "bob", 25, "carol", 35)

	return app
}

// Wanted is a row that exists only in memory, to join against.
type Wanted struct {
	Name string
	Rank int
}

// Wanteds are the field probes of Wanted.
var Wanteds = ant.Fields[Wanted]()
