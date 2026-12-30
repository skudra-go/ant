// Package compare measures ant against GORM, Bun, ent and plain database/sql on one
// PostgreSQL, doing the same work. It is a module of its own, so that ant does not
// depend on what it is compared with. Plain database/sql stands in for sqlc, whose
// generated code is exactly that: a query string and a Scan. "pgx" is the same on
// pgx without database/sql, which is what sqlc generates with sql_package pgx/v5,
// for the reads.
//
// Every library shares one connection pool, except "pgx", which has pgx's own. ant runs with change tracking on, as it
// does by default, and "ant-notrack" is the same query with NoTracking. Commits
// don't wait for the disk, so writes measure the library and not the disk.
// README.md has the latest results and how to read them.
//
//	make db-up DATABASES=postgres
//	cd tools/compare && go test -run '^$' -bench . -benchmem -count 6
package compare

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/skudra-go/ant"
	antpg "github.com/skudra-go/ant/dialect/postgres"
	_ "github.com/skudra-go/ant/dialect/postgres/pgxext" // ant's reads on pgx itself
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/tools/compare/ent"
	entuser "github.com/skudra-go/ant/tools/compare/ent/user"
)

// antFirst says whether ant is measured before the others, to check that the order
// does not matter.
func antFirst() bool { return os.Getenv("COMPARE_ANT_FIRST") != "" }

func maxProcs() int { return runtime.GOMAXPROCS(0) }

// User is the row every library but ent reads. ent reads the type it generates
// from ent/schema, which has the same columns.
type User struct {
	ID        int64     `gorm:"primaryKey" bun:",pk,autoincrement"`
	CreatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp"`
	UpdatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp"`
	Name      string
	Email     string
	Age       int
	Bio       *string
	Posts     []Post `bun:"rel:has-many,join:id=user_id"`

	bun.BaseModel `bun:"table:users" gorm:"-" ant:"-"`
}

// Post belongs to a User.
type Post struct {
	ID        int64     `gorm:"primaryKey" bun:",pk,autoincrement"`
	CreatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp"`
	UpdatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp"`
	UserID    int64
	Title     string

	bun.BaseModel `bun:"table:posts" gorm:"-" ant:"-"`
}

// AppDB is ant's context.
type AppDB struct {
	ant.Context
	Users ant.Table[User]
	Posts ant.Table[Post]
}

var Users = ant.Fields[User]()

// The table holds 1000 users with 5 posts each.
const ddl = `
	DROP SCHEMA IF EXISTS ant_compare CASCADE;
	CREATE SCHEMA ant_compare;
	CREATE TABLE ant_compare.users (id BIGSERIAL PRIMARY KEY, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		name TEXT NOT NULL, email TEXT NOT NULL, age INT NOT NULL, bio TEXT);
	CREATE TABLE ant_compare.posts (id BIGSERIAL PRIMARY KEY, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		user_id BIGINT NOT NULL REFERENCES ant_compare.users (id), title TEXT NOT NULL);
	CREATE INDEX ON ant_compare.posts (user_id);
	INSERT INTO ant_compare.users (created_at, updated_at, name, email, age)
	SELECT now(), now(), 'user ' || n, 'u' || n || '@example.com', n % 80 FROM generate_series(1, 1000) n;
	INSERT INTO ant_compare.posts (created_at, updated_at, user_id, title)
	SELECT now(), now(), u, 'post ' || p FROM generate_series(1, 1000) u, generate_series(1, 5) p`

const columns = "id, created_at, updated_at, name, email, age, bio"

type libraries struct {
	plain *sql.DB
	pgx   *pgxpool.Pool
	ant   *AppDB
	shop  *ShopDB
	gorm  *gorm.DB
	bun   *bun.DB
	ent   *ent.Client
}

func setup(tb testing.TB) *libraries {
	tb.Helper()

	dsn := os.Getenv("ANT_PG_DSN")
	if dsn == "" {
		dsn = "postgres://ant:ant@127.0.0.1:15432/ant_test?sslmode=disable"
	}

	// Without synchronous_commit, a commit doesn't wait for the disk, which would
	// otherwise take most of the time of every write and hide the libraries' cost.
	dsn += "&search_path=ant_compare&synchronous_commit=off"
	ctx := context.Background()

	plain, err := sql.Open("pgx", dsn)
	if err != nil {
		tb.Skip(err)
	}

	if err := plain.PingContext(ctx); err != nil {
		tb.Skip("no database: ", err)
	}

	// VACUUM leaves the tables as a database that has been running keeps them, and
	// can't be sent with other statements.
	for _, statement := range []string{ddl, shopDDL, "VACUUM ANALYZE"} {
		if _, err := plain.ExecContext(ctx, statement); err != nil {
			tb.Fatal(err)
		}
	}

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		tb.Fatal(err)
	}

	tb.Cleanup(pool.Close)

	db, err := ant.Wrap[AppDB](antpg.Dialect, plain)
	if err != nil {
		tb.Fatal(err)
	}

	shop, err := ant.Wrap[ShopDB](antpg.Dialect, plain)
	if err != nil {
		tb.Fatal(err)
	}

	orm, err := gorm.Open(
		postgres.New(postgres.Config{Conn: plain}),
		&gorm.Config{
			Logger:                 logger.Discard,
			SkipDefaultTransaction: true,
		},
	)
	if err != nil {
		tb.Fatal(err)
	}

	client := ent.NewClient(ent.Driver(entsql.OpenDB("postgres", plain)))

	tb.Cleanup(func() { plain.Close() })

	return &libraries{
		plain: plain,
		pgx:   pool,
		ant:   db,
		shop:  shop,
		gorm:  orm,
		bun:   bun.NewDB(plain, pgdialect.New()),
		ent:   client,
	}
}

// scanUsers reads every row the way sqlc's generated code does.
func scanUsers(b *testing.B, rows *sql.Rows, capacity int) []*User {
	b.Helper()

	defer rows.Close()

	out := make([]*User, 0, capacity)

	for rows.Next() {
		u := new(User)
		if err := rows.Scan(
			&u.ID,
			&u.CreatedAt,
			&u.UpdatedAt,
			&u.Name,
			&u.Email,
			&u.Age,
			&u.Bio,
		); err != nil {
			b.Fatal(err)
		}

		out = append(out, u)
	}

	if err := rows.Err(); err != nil {
		b.Fatal(err)
	}

	return out
}

// pgxUsers is scanUsers on pgx's own rows.
func pgxUsers(b *testing.B, rows pgx.Rows, err error, capacity int) []*User {
	b.Helper()

	if err != nil {
		b.Fatal(err)
	}

	defer rows.Close()

	out := make([]*User, 0, capacity)

	for rows.Next() {
		u := new(User)
		if err := rows.Scan(
			&u.ID,
			&u.CreatedAt,
			&u.UpdatedAt,
			&u.Name,
			&u.Email,
			&u.Age,
			&u.Bio,
		); err != nil {
			b.Fatal(err)
		}

		out = append(out, u)
	}

	if err := rows.Err(); err != nil {
		b.Fatal(err)
	}

	return out
}

func check(b *testing.B, got, want int, err error) {
	b.Helper()

	if err != nil {
		b.Fatal(err)
	}

	if got != want {
		b.Fatalf("got %d rows, want %d", got, want)
	}
}

// TestSameQuery runs the query README.md shows in every library, the way it is
// written there, and checks that they all return the same users and posts.
func TestSameQuery(t *testing.T) {
	l := setup(t)
	ctx := context.Background()

	var got [4][]string

	{
		var users []User

		err := l.gorm.WithContext(ctx).
			Preload("Posts").
			Where("age > ?", 18).
			Order("name").
			Limit(10).
			Find(&users).
			Error
		if err != nil {
			t.Fatal(err)
		}

		for _, u := range users {
			got[0] = append(got[0], fmt.Sprint(u.Name, len(u.Posts)))
		}
	}

	{
		var users []User

		err := l.bun.NewSelect().
			Model(&users).
			Relation("Posts").
			Where("age > ?", 18).
			Order("name").
			Limit(10).
			Scan(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for _, u := range users {
			got[1] = append(got[1], fmt.Sprint(u.Name, len(u.Posts)))
		}
	}

	{
		users, err := l.ent.User.Query().
			WithPosts().
			Where(entuser.AgeGT(18)).
			Order(entuser.ByName()).
			Limit(10).
			All(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for _, u := range users {
			got[2] = append(got[2], fmt.Sprint(u.Name, len(u.Edges.Posts)))
		}
	}

	{
		users, err := l.ant.Users.
			Include(&Users.Posts).
			Where(ant.Gt(&Users.Age, 18)).
			OrderBy(&Users.Name).
			Limit(10).
			All(ctx)
		if err != nil {
			t.Fatal(err)
		}

		for _, u := range users {
			got[3] = append(got[3], fmt.Sprint(u.Name, len(u.Posts)))
		}
	}

	if len(got[3]) != 10 {
		t.Fatalf("ant returned %d users, want 10", len(got[3]))
	}

	for i, name := range []string{"gorm", "bun", "ent"} {
		if fmt.Sprint(got[i]) != fmt.Sprint(got[3]) {
			t.Errorf("%s returned %v, ant %v", name, got[i], got[3])
		}
	}
}

// TestIncludeLoadsEveryRow checks that what BenchmarkInclude100 loads is whole in
// every library: each of the 100 users with its own 5 posts, and every column of
// them as plain SQL reads it. The benchmark checks only the counts, to spend its
// time on the libraries. ant runs once on pgx and once through database/sql.
func TestIncludeLoadsEveryRow(t *testing.T) {
	l := setup(t)
	ctx := context.Background()

	// Posts that differ in every column, so that no two can be taken for each other.
	if _, err := l.plain.ExecContext(ctx, `
		UPDATE posts SET title = 'post ' || id, created_at = created_at + id * interval '1 ms',
			updated_at = updated_at + id * interval '1 s';
		UPDATE users SET bio = 'bio ' || id, created_at = created_at + id * interval '1 ms',
			updated_at = updated_at + id * interval '1 s' WHERE id % 2 = 0`); err != nil {
		t.Fatal(err)
	}

	userLine := func(
		id int64,
		created, updated time.Time,
		name, email string,
		age int,
		bio *string,
	) string {
		text := "NULL"

		if bio != nil {
			text = "'" + *bio + "'"
		}

		return fmt.Sprintln(
			"user",
			id,
			created.UnixMicro(),
			updated.UnixMicro(),
			name,
			email,
			age,
			text,
		)
	}

	postLine := func(id int64, created, updated time.Time, userID int64, title string) string {
		return fmt.Sprintln("post", id, created.UnixMicro(), updated.UnixMicro(), userID, title)
	}

	// lines is one entry per user, with the user's posts in the order of their keys,
	// which no library is asked for.
	lines := func(users []*User) []string {
		out := make([]string, len(users))

		for i, u := range users {
			out[i] = userLine(u.ID, u.CreatedAt, u.UpdatedAt, u.Name, u.Email, u.Age, u.Bio)

			posts := slices.SortedFunc(
				slices.Values(u.Posts),
				func(a, b Post) int { return cmp.Compare(a.ID, b.ID) },
			)

			for _, p := range posts {
				out[i] += postLine(p.ID, p.CreatedAt, p.UpdatedAt, p.UserID, p.Title)
			}
		}

		return out
	}

	rows, err := l.plain.QueryContext(ctx, `
		SELECT u.id, u.created_at, u.updated_at, u.name, u.email, u.age, u.bio,
			p.id, p.created_at, p.updated_at, p.user_id, p.title
		FROM users u JOIN posts p ON p.user_id = u.id WHERE u.id <= 100 ORDER BY u.id, p.id`)
	if err != nil {
		t.Fatal(err)
	}

	defer rows.Close()

	var want []*User

	for rows.Next() {
		var (
			u User
			p Post
		)

		if err := rows.Scan(
			&u.ID,
			&u.CreatedAt,
			&u.UpdatedAt,
			&u.Name,
			&u.Email,
			&u.Age,
			&u.Bio,
			&p.ID,
			&p.CreatedAt,
			&p.UpdatedAt,
			&p.UserID,
			&p.Title,
		); err != nil {
			t.Fatal(err)
		}

		if len(want) == 0 || want[len(want)-1].ID != u.ID {
			want = append(want, &u)
		}

		last := want[len(want)-1]
		last.Posts = append(last.Posts, p)
	}

	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	if len(want) != 100 {
		t.Fatalf("plain SQL returned %d users, want 100", len(want))
	}

	for _, u := range want {
		if len(u.Posts) != 5 {
			t.Fatalf("plain SQL returned %d posts of user %d, want 5", len(u.Posts), u.ID)
		}
	}

	wanted := lines(want)

	same := func(library string, got []string, err error) {
		t.Helper()

		if err != nil {
			t.Errorf("%s: %v", library, err)

			return
		}

		if len(got) != len(wanted) {
			t.Errorf("%s returned %d users, want %d", library, len(got), len(wanted))

			return
		}

		for i := range got {
			if got[i] != wanted[i] {
				t.Errorf("%s returned\n%swant\n%s", library, got[i], wanted[i])

				return
			}
		}
	}

	off := exec.ReadersOff

	defer func() { exec.ReadersOff = off }()

	for _, readersOff := range []bool{false, true} {
		exec.ReadersOff = readersOff
		path := " on pgx"

		if readersOff {
			path = " on database/sql"
		}

		// Wrapped again, since a context may settle which path it reads on.
		db, err := ant.Wrap[AppDB](antpg.Dialect, l.plain)
		if err != nil {
			t.Fatal(err)
		}

		users, err := ant.Session(db).
			Users.
			Include(&Users.Posts).
			OrderBy(&Users.ID).
			Limit(100).
			All(ctx)
		same("ant"+path, lines(users), err)

		users, err = db.Users.
			NoTracking().
			Include(&Users.Posts).
			OrderBy(&Users.ID).
			Limit(100).
			All(ctx)
		same("ant with NoTracking"+path, lines(users), err)
	}

	var users []*User

	err = l.gorm.WithContext(ctx).Preload("Posts").Order("id").Limit(100).Find(&users).Error
	same("gorm", lines(users), err)

	users = nil
	err = l.bun.NewSelect().Model(&users).Relation("Posts").Order("id").Limit(100).Scan(ctx)
	same("bun", lines(users), err)

	generated, err := l.ent.User.Query().WithPosts().Order(entuser.ByID()).Limit(100).All(ctx)
	got := make([]string, len(generated))

	for i, u := range generated {
		got[i] = userLine(u.ID, u.CreatedAt, u.UpdatedAt, u.Name, u.Email, u.Age, u.Bio)

		posts := slices.SortedFunc(
			slices.Values(u.Edges.Posts),
			func(a, b *ent.Post) int { return cmp.Compare(a.ID, b.ID) },
		)

		for _, p := range posts {
			got[i] += postLine(p.ID, p.CreatedAt, p.UpdatedAt, p.UserID, p.Title)
		}
	}

	same("ent", got, err)
}

func BenchmarkRead1000(b *testing.B) {
	ctx := context.Background()

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			rows, err := l.plain.QueryContext(ctx, "SELECT "+columns+" FROM users")
			if err != nil {
				b.Fatal(err)
			}

			check(b, len(scanUsers(b, rows, 1000)), 1000, nil)
		},
		"pgx": func(b *testing.B, l *libraries) {
			rows, err := l.pgx.Query(ctx, "SELECT "+columns+" FROM users")
			check(b, len(pgxUsers(b, rows, err, 1000)), 1000, nil)
		},
		"ant": func(b *testing.B, l *libraries) {
			out, err := ant.Session(l.ant).Users.All(ctx)
			check(b, len(out), 1000, err)
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			out, err := l.ant.Users.NoTracking().All(ctx)
			check(b, len(out), 1000, err)
		},
		"gorm": func(b *testing.B, l *libraries) {
			var out []*User

			err := l.gorm.WithContext(ctx).Find(&out).Error
			check(b, len(out), 1000, err)
		},
		"bun": func(b *testing.B, l *libraries) {
			var out []*User

			err := l.bun.NewSelect().Model(&out).Scan(ctx)
			check(b, len(out), 1000, err)
		},
		"ent": func(b *testing.B, l *libraries) {
			out, err := l.ent.User.Query().All(ctx)
			check(b, len(out), 1000, err)
		},
	})
}

func BenchmarkFindOne(b *testing.B) {
	ctx := context.Background()

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			u := new(User)

			err := l.plain.QueryRowContext(ctx, "SELECT "+columns+" FROM users WHERE id = $1", 500).
				Scan(&u.ID, &u.CreatedAt, &u.UpdatedAt, &u.Name, &u.Email, &u.Age, &u.Bio)
			if err != nil {
				b.Fatal(err)
			}
		},
		"pgx": func(b *testing.B, l *libraries) {
			rows, err := l.pgx.Query(ctx, "SELECT "+columns+" FROM users WHERE id = $1", int64(500))
			check(b, len(pgxUsers(b, rows, err, 1)), 1, nil)
		},
		"ant": func(b *testing.B, l *libraries) {
			if _, err := ant.Session(l.ant).Users.Find(ctx, int64(500)); err != nil {
				b.Fatal(err)
			}
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			if _, err := l.ant.Users.NoTracking().Find(ctx, int64(500)); err != nil {
				b.Fatal(err)
			}
		},
		"gorm": func(b *testing.B, l *libraries) {
			var u User
			if err := l.gorm.WithContext(ctx).First(&u, 500).Error; err != nil {
				b.Fatal(err)
			}
		},
		"bun": func(b *testing.B, l *libraries) {
			var u User
			if err := l.bun.NewSelect().Model(&u).Where("id = ?", 500).Scan(ctx); err != nil {
				b.Fatal(err)
			}
		},
		"ent": func(b *testing.B, l *libraries) {
			if _, err := l.ent.User.Get(ctx, 500); err != nil {
				b.Fatal(err)
			}
		},
	})
}

// BenchmarkFindVaried is FindOne with another key each time, as a program asks for
// them. A library that writes the key into the SQL text sends a new statement for
// each, which pgx prepares first.
func BenchmarkFindVaried(b *testing.B) {
	ctx := context.Background()

	last := int64(0)
	next := func() int64 {
		last++

		return last%1000 + 1
	}

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			rows, err := l.plain.QueryContext(
				ctx,
				"SELECT "+columns+" FROM users WHERE id = $1",
				next(),
			)
			if err != nil {
				b.Fatal(err)
			}

			check(b, len(scanUsers(b, rows, 1)), 1, nil)
		},
		"pgx": func(b *testing.B, l *libraries) {
			rows, err := l.pgx.Query(ctx, "SELECT "+columns+" FROM users WHERE id = $1", next())
			check(b, len(pgxUsers(b, rows, err, 1)), 1, nil)
		},
		"ant": func(b *testing.B, l *libraries) {
			if _, err := ant.Session(l.ant).Users.Find(ctx, next()); err != nil {
				b.Fatal(err)
			}
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			if _, err := l.ant.Users.NoTracking().Find(ctx, next()); err != nil {
				b.Fatal(err)
			}
		},
		"gorm": func(b *testing.B, l *libraries) {
			var u User
			if err := l.gorm.WithContext(ctx).First(&u, next()).Error; err != nil {
				b.Fatal(err)
			}
		},
		"bun": func(b *testing.B, l *libraries) {
			var u User
			if err := l.bun.NewSelect().Model(&u).Where("id = ?", next()).Scan(ctx); err != nil {
				b.Fatal(err)
			}
		},
		"ent": func(b *testing.B, l *libraries) {
			if _, err := l.ent.User.Query().Where(entuser.ID(next())).Only(ctx); err != nil {
				b.Fatal(err)
			}
		},
	})
}

func BenchmarkFilteredQuery(b *testing.B) {
	ctx := context.Background()

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			rows, err := l.plain.QueryContext(
				ctx,
				"SELECT "+columns+" FROM users WHERE age > $1 AND name LIKE $2 ORDER BY name LIMIT 10",
				30,
				"user 1%",
			)
			if err != nil {
				b.Fatal(err)
			}

			check(b, len(scanUsers(b, rows, 10)), 10, nil)
		},
		"ant": func(b *testing.B, l *libraries) {
			out, err := ant.Session(l.ant).
				Users.
				Where(ant.Gt(&Users.Age, 30), ant.Like(&Users.Name, "user 1%")).
				OrderBy(&Users.Name).
				Limit(10).
				All(ctx)
			check(b, len(out), 10, err)
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			out, err := l.ant.Users.
				NoTracking().
				Where(ant.Gt(&Users.Age, 30), ant.Like(&Users.Name, "user 1%")).
				OrderBy(&Users.Name).
				Limit(10).
				All(ctx)
			check(b, len(out), 10, err)
		},
		"gorm": func(b *testing.B, l *libraries) {
			var out []*User

			err := l.gorm.WithContext(ctx).
				Where("age > ? AND name LIKE ?", 30, "user 1%").
				Order("name").
				Limit(10).
				Find(&out).
				Error
			check(b, len(out), 10, err)
		},
		"bun": func(b *testing.B, l *libraries) {
			var out []*User

			err := l.bun.NewSelect().
				Model(&out).
				Where("age > ?", 30).
				Where("name LIKE ?", "user 1%").
				Order("name").
				Limit(10).
				Scan(ctx)
			check(b, len(out), 10, err)
		},
		"ent": func(b *testing.B, l *libraries) {
			out, err := l.ent.User.Query().
				Where(entuser.AgeGT(30), entuser.NameHasPrefix("user 1")).
				Order(entuser.ByName()).
				Limit(10).
				All(ctx)
			check(b, len(out), 10, err)
		},
	})
}

// BenchmarkInclude100 loads 100 users and their 500 posts. Every library sends two
// queries: the users, then the posts of all of them.
func BenchmarkInclude100(b *testing.B) {
	ctx := context.Background()

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			rows, err := l.plain.QueryContext(
				ctx,
				"SELECT "+columns+" FROM users ORDER BY id LIMIT 100",
			)
			if err != nil {
				b.Fatal(err)
			}

			users := scanUsers(b, rows, 100)
			ids := make([]int64, len(users))
			byID := make(map[int64]*User, len(users))

			for i, u := range users {
				ids[i] = u.ID
				byID[u.ID] = u
			}

			rows, err = l.plain.QueryContext(
				ctx,
				"SELECT id, created_at, updated_at, user_id, title FROM posts WHERE user_id = ANY($1)",
				ids,
			)
			if err != nil {
				b.Fatal(err)
			}

			n := 0

			for rows.Next() {
				var p Post
				if err := rows.Scan(
					&p.ID,
					&p.CreatedAt,
					&p.UpdatedAt,
					&p.UserID,
					&p.Title,
				); err != nil {
					b.Fatal(err)
				}

				u := byID[p.UserID]
				u.Posts = append(u.Posts, p)
				n++
			}

			rows.Close()
			check(b, n, 500, rows.Err())
		},
		"pgx": func(b *testing.B, l *libraries) {
			rows, err := l.pgx.Query(ctx, "SELECT "+columns+" FROM users ORDER BY id LIMIT 100")
			users := pgxUsers(b, rows, err, 100)
			ids := make([]int64, len(users))
			byID := make(map[int64]*User, len(users))

			for i, u := range users {
				ids[i] = u.ID
				byID[u.ID] = u
			}

			rows, err = l.pgx.Query(
				ctx,
				"SELECT id, created_at, updated_at, user_id, title FROM posts WHERE user_id = ANY($1)",
				ids,
			)
			if err != nil {
				b.Fatal(err)
			}

			n := 0

			for rows.Next() {
				var p Post
				if err := rows.Scan(
					&p.ID,
					&p.CreatedAt,
					&p.UpdatedAt,
					&p.UserID,
					&p.Title,
				); err != nil {
					b.Fatal(err)
				}

				u := byID[p.UserID]
				u.Posts = append(u.Posts, p)
				n++
			}

			rows.Close()
			check(b, n, 500, rows.Err())
		},
		"ant": func(b *testing.B, l *libraries) {
			out, err := ant.Session(l.ant).
				Users.
				Include(&Users.Posts).
				OrderBy(&Users.ID).
				Limit(100).
				All(ctx)
			check(b, len(out)*len(out[0].Posts), 500, err)
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			out, err := l.ant.Users.
				NoTracking().
				Include(&Users.Posts).
				OrderBy(&Users.ID).
				Limit(100).
				All(ctx)
			check(b, len(out)*len(out[0].Posts), 500, err)
		},
		"gorm": func(b *testing.B, l *libraries) {
			var out []*User

			err := l.gorm.WithContext(ctx).
				Preload("Posts").
				Order("id").
				Limit(100).
				Find(&out).
				Error
			check(b, len(out)*len(out[0].Posts), 500, err)
		},
		"bun": func(b *testing.B, l *libraries) {
			var out []*User

			err := l.bun.NewSelect().
				Model(&out).
				Relation("Posts").
				Order("id").
				Limit(100).
				Scan(ctx)
			check(b, len(out)*len(out[0].Posts), 500, err)
		},
		"ent": func(b *testing.B, l *libraries) {
			out, err := l.ent.User.Query().
				WithPosts().
				Order(entuser.ByID()).
				Limit(100).
				All(ctx)
			check(b, len(out)*len(out[0].Edges.Posts), 500, err)
		},
	})
}

func BenchmarkInsert(b *testing.B) {
	ctx := context.Background()
	n := 0
	fresh := func() *User {
		n++

		return &User{
			Name:  "new",
			Email: fmt.Sprint("new", n, "@example.com"),
			Age:   30,
		}
	}

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			u := fresh()
			now := time.Now()

			err := l.plain.QueryRowContext(
				ctx,
				"INSERT INTO users (created_at, updated_at, name, email, age, bio) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id",
				now,
				now,
				u.Name,
				u.Email,
				u.Age,
				u.Bio,
			).Scan(&u.ID)
			if err != nil {
				b.Fatal(err)
			}
		},
		"ant": func(b *testing.B, l *libraries) {
			session := ant.Session(l.ant)

			if err := ant.Add(ctx, session, fresh()); err != nil {
				b.Fatal(err)
			}

			if err := session.SaveChanges(ctx); err != nil {
				b.Fatal(err)
			}
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			if err := l.ant.Users.Insert(ctx, fresh()); err != nil {
				b.Fatal(err)
			}
		},
		"gorm": func(b *testing.B, l *libraries) {
			if err := l.gorm.WithContext(ctx).Create(fresh()).Error; err != nil {
				b.Fatal(err)
			}
		},
		"bun": func(b *testing.B, l *libraries) {
			if _, err := l.bun.NewInsert().Model(fresh()).Exec(ctx); err != nil {
				b.Fatal(err)
			}
		},
		"ent": func(b *testing.B, l *libraries) {
			u := fresh()
			if _, err := l.ent.User.Create().
				SetName(u.Name).
				SetEmail(u.Email).
				SetAge(u.Age).
				SetNillableBio(u.Bio).
				Save(ctx); err != nil {
				b.Fatal(err)
			}
		},
	})
}

// BenchmarkUpdateOneColumn updates one row by key without loading it first.
func BenchmarkUpdateOneColumn(b *testing.B) {
	ctx := context.Background()
	age := 0

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			age++
			if _, err := l.plain.ExecContext(
				ctx,
				"UPDATE users SET age = $1, updated_at = $2 WHERE id = $3",
				age%90,
				time.Now(),
				500,
			); err != nil {
				b.Fatal(err)
			}
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			age++
			if _, err := l.ant.Users.Where(ant.Eq(&Users.ID, 500)).
				Update(ctx, ant.Set(&Users.Age, age%90)); err != nil {
				b.Fatal(err)
			}
		},
		"gorm": func(b *testing.B, l *libraries) {
			age++
			if err := l.gorm.WithContext(ctx).
				Model(&User{}).
				Where("id = ?", 500).
				Update("age", age%90).
				Error; err != nil {
				b.Fatal(err)
			}
		},
		"bun": func(b *testing.B, l *libraries) {
			age++
			if _, err := l.bun.NewUpdate().
				Model((*User)(nil)).
				Set("age = ?", age%90).
				Set("updated_at = ?", time.Now()).
				Where("id = ?", 500).
				Exec(ctx); err != nil {
				b.Fatal(err)
			}
		},
		"ent": func(b *testing.B, l *libraries) {
			age++
			if _, err := l.ent.User.Update().
				Where(entuser.ID(500)).
				SetAge(age % 90).
				Save(ctx); err != nil {
				b.Fatal(err)
			}
		},
	})
}

// BenchmarkLoadEditSave is a request that loads a user, changes one field and saves
// it: two statements in every library. ant finds the change by comparing with the
// copy it kept when loading; the others are told which column to write.
func BenchmarkLoadEditSave(b *testing.B) {
	ctx := context.Background()
	age := 0

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			u := new(User)

			err := l.plain.QueryRowContext(ctx, "SELECT "+columns+" FROM users WHERE id = $1", 500).
				Scan(&u.ID, &u.CreatedAt, &u.UpdatedAt, &u.Name, &u.Email, &u.Age, &u.Bio)
			if err != nil {
				b.Fatal(err)
			}

			age++
			u.Age = age % 90

			if _, err := l.plain.ExecContext(
				ctx,
				"UPDATE users SET age = $1, updated_at = $2 WHERE id = $3",
				u.Age,
				time.Now(),
				u.ID,
			); err != nil {
				b.Fatal(err)
			}
		},
		"ant": func(b *testing.B, l *libraries) {
			session := ant.Session(l.ant)

			u, err := session.Users.Find(ctx, int64(500))
			if err != nil {
				b.Fatal(err)
			}

			age++
			u.Age = age % 90

			if err := session.SaveChanges(ctx); err != nil {
				b.Fatal(err)
			}
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			u, err := l.ant.Users.NoTracking().Find(ctx, int64(500))
			if err != nil {
				b.Fatal(err)
			}

			age++

			if _, err := l.ant.Users.Where(ant.Eq(&Users.ID, u.ID)).
				Update(ctx, ant.Set(&Users.Age, age%90)); err != nil {
				b.Fatal(err)
			}
		},
		"gorm": func(b *testing.B, l *libraries) {
			var u User
			if err := l.gorm.WithContext(ctx).First(&u, 500).Error; err != nil {
				b.Fatal(err)
			}

			age++
			if err := l.gorm.WithContext(ctx).
				Model(&u).
				Update("age", age%90).
				Error; err != nil {
				b.Fatal(err)
			}
		},
		"bun": func(b *testing.B, l *libraries) {
			var u User
			if err := l.bun.NewSelect().Model(&u).Where("id = ?", 500).Scan(ctx); err != nil {
				b.Fatal(err)
			}

			age++
			u.Age = age % 90
			u.UpdatedAt = time.Now()

			if _, err := l.bun.NewUpdate().
				Model(&u).
				Column("age", "updated_at").
				WherePK().
				Exec(ctx); err != nil {
				b.Fatal(err)
			}
		},
		"ent": func(b *testing.B, l *libraries) {
			u, err := l.ent.User.Get(ctx, 500)
			if err != nil {
				b.Fatal(err)
			}

			age++
			if _, err := u.Update().SetAge(age % 90).Save(ctx); err != nil {
				b.Fatal(err)
			}
		},
	})
}

// batch is how many rows the benchmarks of many rows write.
const batch = 100

// BenchmarkInsertMany inserts 100 users, as an import does.
func BenchmarkInsertMany(b *testing.B) {
	ctx := context.Background()

	compare(b, work{
		"sql": func(b *testing.B, l *libraries) {
			var (
				names  = make([]string, batch)
				emails = make([]string, batch)
				ages   = make([]int64, batch)
			)

			for i, u := range newUsers() {
				names[i], emails[i], ages[i] = u.Name, u.Email, int64(u.Age)
			}

			rows, err := l.plain.QueryContext(
				ctx,
				`INSERT INTO users (created_at, updated_at, name, email, age)
				SELECT $1, $1, * FROM unnest($2::text[], $3::text[], $4::bigint[]) RETURNING id`,
				time.Now(),
				names,
				emails,
				ages,
			)
			if err != nil {
				b.Fatal(err)
			}

			defer rows.Close()

			ids := make([]int64, 0, batch)

			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					b.Fatal(err)
				}

				ids = append(ids, id)
			}

			check(b, len(ids), batch, rows.Err())
		},
		"gorm": func(b *testing.B, l *libraries) {
			users := newUsers()
			err := l.gorm.WithContext(ctx).Create(&users).Error
			check(b, len(users), batch, err)
		},
		"bun": func(b *testing.B, l *libraries) {
			users := newUsers()
			_, err := l.bun.NewInsert().Model(&users).Exec(ctx)
			check(b, len(users), batch, err)
		},
		"ent": func(b *testing.B, l *libraries) {
			users := make([]*ent.UserCreate, batch)

			for i, u := range newUsers() {
				users[i] = l.ent.User.Create().
					SetName(u.Name).
					SetEmail(u.Email).
					SetAge(u.Age).
					SetNillableBio(u.Bio)
			}

			saved, err := l.ent.User.CreateBulk(users...).Save(ctx)
			check(b, len(saved), batch, err)
		},
		"ant-notrack": func(b *testing.B, l *libraries) {
			n, err := l.ant.Users.InsertMany(ctx, newUsers())
			check(b, int(n), batch, err)
		},
		"ant": func(b *testing.B, l *libraries) {
			session := ant.Session(l.ant)

			for _, u := range newUsers() {
				if err := ant.Add(ctx, session, u); err != nil {
					b.Fatal(err)
				}
			}

			if err := session.SaveChanges(ctx); err != nil {
				b.Fatal(err)
			}
		},
	})
}

func newUsers() []*User {
	users := make([]*User, batch)
	for i := range users {
		users[i] = &User{Name: "new", Email: "new@example.com", Age: i}
	}

	return users
}
