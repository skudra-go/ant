package writing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Album has rows of its own, Tracks, and Labels it shares through a join table.
// The database fills Place, if it is zero, and Shelf, so a write reads them back.
type Album struct {
	ID      int64
	Name    string
	Plays   int
	Version int64  `ant:"version"`
	Place   int    `ant:"default"`
	Shelf   string `ant:"readonly"`
	Tracks  []Track
	Labels  []Label
}

func (Album) Configure(b *ant.ModelBuilder[Album]) {
	b.Table("conf_albums")
	b.ManyToMany(&Albums.Labels).Through("conf_album_labels").PivotColumns("album_id", "label_id")
}

type Track struct {
	ID      int64
	AlbumID int64
	Title   string
}

func (Track) Configure(b *ant.ModelBuilder[Track]) { b.Table("conf_tracks") }

type Label struct {
	ID   int64
	Name string
}

func (Label) Configure(b *ant.ModelBuilder[Label]) { b.Table("conf_labels") }

type AlbumDB struct {
	ant.Context
	Albums ant.Table[Album]
	Tracks ant.Table[Track]
	Labels ant.Table[Label]
}

var (
	Albums = ant.Fields[Album]()
	Tracks = ant.Fields[Track]()
	Labels = ant.Fields[Label]()
)

var errBroken = errors.New("the connection broke")

// breaker fails the statement that is at places after it was set, BEGIN and
// COMMIT among them, before it is sent.
type breaker struct {
	mu    sync.Mutex
	left  int // 0 fails nothing
	broke string
}

func (b *breaker) set(at int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.left, b.broke = at, ""
}

func (b *breaker) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.left == 0 {
		return ctx, nil
	}

	if b.left--; b.left == 0 {
		b.broke = s.SQL

		return ctx, errBroken
	}

	return ctx, nil
}

func (b *breaker) After(context.Context, *ant.Statement, ant.Outcome) {}

// A write of many statements stores all of it or nothing, whichever statement
// fails, and says that it failed. What the failure undid is not forgotten: the
// same write, tried again, stores what it would have the first time.
func TestAFailedStatementUndoesTheWrite(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		key := fixture.Serials[target.Name]

		for _, ddl := range []string{
			`CREATE TABLE conf_albums (id ` + key + `, name VARCHAR(40) NOT NULL UNIQUE, plays INT NOT NULL, version BIGINT NOT NULL,
				place INT DEFAULT 3 NOT NULL, shelf VARCHAR(10) DEFAULT 'new' NOT NULL)`,
			`CREATE TABLE conf_tracks (id ` + key + `, album_id BIGINT NOT NULL, title VARCHAR(40) NOT NULL)`,
			`CREATE TABLE conf_labels (id ` + key + `, name VARCHAR(40) NOT NULL)`,
			`CREATE TABLE conf_album_labels (album_id BIGINT NOT NULL, label_id BIGINT NOT NULL, PRIMARY KEY (album_id, label_id))`,
		} {
			_, err := target.DB.ExecContext(ctx, ddl)
			require.NoError(t, err)
		}

		b := &breaker{}

		db, err := ant.Open[AlbumDB](ctx, target.Dialect, target.DSN, ant.WithInterceptor(b))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		// stored is every row, named by what it is called rather than by its key.
		stored := func() []string {
			var out []string

			for _, query := range []string{
				"SELECT name, plays, version FROM conf_albums",
				"SELECT a.name, t.title, 0 FROM conf_tracks t LEFT JOIN conf_albums a ON a.id = t.album_id",
				"SELECT name, 'label', 0 FROM conf_labels",
				`SELECT a.name, l.name, 0 FROM conf_album_labels p
					LEFT JOIN conf_albums a ON a.id = p.album_id LEFT JOIN conf_labels l ON l.id = p.label_id`,
			} {
				rows, err := target.DB.QueryContext(ctx, query+" ORDER BY 1, 2")
				require.NoError(t, err)

				for rows.Next() {
					var (
						name, what string
						n          int
					)

					require.NoError(t, rows.Scan(&name, &what, &n))

					out = append(out, fmt.Sprint(name, " ", what, " ", n))
				}

				require.NoError(t, rows.Err())
				require.NoError(t, rows.Close())
			}

			return out
		}

		onName := ant.OnConflict(&Albums.Name)

		for _, w := range []struct {
			name string
			// prepare reads what the write needs, and returns the write.
			prepare func(t *testing.T, s *AlbumDB, album *Album, labels []*Label) func() error
			needs   dialect.Feature
		}{
			{
				name: "SaveChanges of a graph",
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, labels []*Label) func() error {
					album, err := s.Albums.Include(&Albums.Tracks).
						Include(&Albums.Labels).
						Where(ant.Eq(&Albums.Name, "first")).
						First(ctx)
					require.NoError(t, err)
					other, err := s.Albums.Where(ant.Eq(&Albums.Name, "second")).First(ctx)
					require.NoError(t, err)

					album.Plays = 7
					album.Tracks[0].Title = "renamed"
					album.Tracks = append(album.Tracks, Track{Title: "new"}, Track{Title: "newer"})
					album.Labels = []Label{*labels[2], {Name: "made"}}

					require.NoError(t, ant.Remove(ctx, s, other))

					return func() error { return s.SaveChanges(ctx) }
				},
			},
			{
				name: "Insert of a graph",
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, labels []*Label) func() error {
					album := &Album{
						Name:   "third",
						Tracks: []Track{{Title: "a"}, {Title: "b"}},
						Labels: []Label{*labels[0], {Name: "made"}},
					}

					return func() error { return s.Albums.Insert(ctx, album) }
				},
			},
			{
				name: "Insert of one row",
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, _ []*Label) func() error {
					album := &Album{Name: "third"}

					return func() error {
						if err := s.Albums.Insert(ctx, album); err != nil {
							return err
						}

						require.Equal(t, 3, album.Place)
						require.Equal(t, "new", album.Shelf)

						return nil
					}
				},
			},
			{
				name: "SaveChanges of one row",
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, _ []*Label) func() error {
					album, err := s.Albums.Where(ant.Eq(&Albums.Name, "first")).First(ctx)
					require.NoError(t, err)

					album.Plays = 6

					return func() error { return s.SaveChanges(ctx) }
				},
			},
			{
				name: "InsertMany",
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, _ []*Label) func() error {
					albums := []*Album{{Name: "a"}, {Name: "b"}, {Name: "c"}}

					return func() error {
						_, err := s.Albums.InsertMany(ctx, albums, ant.BatchSize(2))

						return err
					}
				},
			},
			{
				name: "UpdateMany",
				prepare: func(t *testing.T, s *AlbumDB, album *Album, _ []*Label) func() error {
					other, err := s.Albums.NoTracking().Where(ant.Eq(&Albums.Name, "second")).First(ctx)
					require.NoError(t, err)

					albums := []*Album{
						{ID: album.ID, Name: "first", Plays: 8},
						{ID: other.ID, Name: "second", Plays: 9},
					}

					return func() error {
						_, err := s.Albums.UpdateMany(ctx, albums, ant.F(&Albums.Plays))

						return err
					}
				},
			},
			{
				name:  "Upsert of a row there is",
				needs: dialect.OnConflict,
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, _ []*Label) func() error {
					album := &Album{Name: "first", Plays: 5}

					return func() error {
						_, err := s.Albums.Upsert(ctx, album, onName.DoUpdate(ant.F(&Albums.Plays)))

						return err
					}
				},
			},
			{
				name:  "Upsert of a new row",
				needs: dialect.OnConflict,
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, _ []*Label) func() error {
					album := &Album{Name: "third", Plays: 5}

					return func() error {
						_, err := s.Albums.Upsert(ctx, album, onName)

						return err
					}
				},
			},
			{
				name: "FirstOrCreate",
				prepare: func(t *testing.T, s *AlbumDB, _ *Album, _ []*Label) func() error {
					return func() error {
						_, _, err := s.Albums.FirstOrCreate(ctx, &Album{Name: "third"}, ant.Eq(&Albums.Name, "third"))

						return err
					}
				},
			},
			{
				name: "Link",
				prepare: func(t *testing.T, s *AlbumDB, album *Album, labels []*Label) func() error {
					return func() error {
						return ant.Link(ctx, s, album, &Albums.Labels, labels...)
					}
				},
			},
			{
				name: "Unlink",
				prepare: func(t *testing.T, s *AlbumDB, album *Album, labels []*Label) func() error {
					return func() error {
						return ant.Unlink(ctx, s, album, &Albums.Labels, labels[0])
					}
				},
			},
			{
				name: "SyncLinks",
				prepare: func(t *testing.T, s *AlbumDB, album *Album, labels []*Label) func() error {
					return func() error {
						return ant.SyncLinks(ctx, s, album, &Albums.Labels, labels[1], labels[2])
					}
				},
			},
			{
				name: "Toggle",
				prepare: func(t *testing.T, s *AlbumDB, album *Album, labels []*Label) func() error {
					return func() error {
						return ant.Toggle(ctx, s, album, &Albums.Labels, labels...)
					}
				},
			},
		} {
			t.Run(w.name, func(t *testing.T) {
				if w.needs != "" && !fixture.Has(target, w.needs) {
					t.Skip("needs " + w.needs)
				}

				// seed leaves two albums: one with two tracks and two of three
				// labels, and one with neither.
				seed := func() (*Album, []*Label) {
					b.set(0)

					for _, table := range []string{"conf_album_labels", "conf_tracks", "conf_labels", "conf_albums"} {
						_, err := target.DB.ExecContext(ctx, "DELETE FROM "+table)
						require.NoError(t, err)
					}

					labels := []*Label{{Name: "x"}, {Name: "y"}, {Name: "z"}}
					require.NoError(t, db.Labels.Insert(ctx, labels...))

					album := &Album{
						Name:   "first",
						Plays:  1,
						Tracks: []Track{{Title: "one"}, {Title: "two"}},
						Labels: []Label{*labels[0], *labels[1]},
					}
					require.NoError(t, db.Albums.Insert(ctx, album, &Album{Name: "second"}))

					return &Album{ID: album.ID, Name: album.Name, Version: album.Version}, labels
				}

				album, labels := seed()
				before := stored()

				write := w.prepare(t, ant.Session(db), album, labels)
				require.NoError(t, write())

				after := stored()
				require.NotEqual(t, before, after)

				for at := 1; ; at++ {
					require.Less(t, at, 100)

					album, labels := seed()
					write := w.prepare(t, ant.Session(db), album, labels)

					b.set(at)

					err := write()
					broke := b.broke

					b.set(0)

					if broke == "" {
						require.NoError(t, err)
						require.Greater(t, at, 1, "no statement ran")

						break
					}

					where := fmt.Sprintf("statement %d: %s", at, strings.TrimSpace(broke))
					require.ErrorIs(t, err, errBroken, where)
					require.Equal(t, before, stored(), where)
					require.NoError(t, write(), "again, after "+where)
					require.Equal(t, after, stored(), "again, after "+where)
				}
			})
		}
	})
}
