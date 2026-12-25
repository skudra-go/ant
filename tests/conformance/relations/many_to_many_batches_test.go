package relations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// Rack and Tag are many-to-many through conf_rack_tags.
type Rack struct {
	ID   int64
	Tags []Tag
}

func (Rack) Configure(b *ant.ModelBuilder[Rack]) {
	b.Table("conf_racks")
	b.ManyToMany(&Racks.Tags).Through("conf_rack_tags").PivotColumns("rack_id", "tag_id")
}

type Tag struct {
	ID int64
}

func (Tag) Configure(b *ant.ModelBuilder[Tag]) { b.Table("conf_tags") }

var Racks = ant.Fields[Rack]()

type RackDB struct {
	ant.Context
	Racks ant.Table[Rack]
	Tags  ant.Table[Tag]
}

// Link, Unlink, SyncLinks and Toggle take more targets than one statement can
// bind values for: SQL Server takes about 2,100, and a pair binds two (#731).
func TestConformanceManyToManyPastTheParameterLimit(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		for _, ddl := range []string{
			`CREATE TABLE conf_racks (id BIGINT PRIMARY KEY)`,
			`CREATE TABLE conf_tags (id BIGINT PRIMARY KEY)`,
			`CREATE TABLE conf_rack_tags (rack_id BIGINT NOT NULL, tag_id BIGINT NOT NULL,
				PRIMARY KEY (rack_id, tag_id))`,
		} {
			_, err := target.DB.ExecContext(ctx, ddl)
			require.NoError(t, err)
		}

		t.Cleanup(func() {
			for _, table := range []string{"conf_rack_tags", "conf_tags", "conf_racks"} {
				_, _ = target.DB.ExecContext(context.Background(), "DROP TABLE "+table)
			}
		})

		db, err := ant.Open[RackDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		const n = 2200

		tags := make([]*Tag, n)
		for i := range tags {
			tags[i] = &Tag{ID: int64(i + 1)}
		}

		require.NoError(t, db.Tags.Insert(ctx, tags...))

		rack := &Rack{ID: 1}
		require.NoError(t, db.Racks.Insert(ctx, rack))

		count := func() (links, first, last int64) {
			row := target.DB.QueryRowContext(
				ctx,
				"SELECT COUNT(*), COALESCE(MIN(tag_id), 0), COALESCE(MAX(tag_id), 0) "+
					"FROM conf_rack_tags WHERE rack_id = 1",
			)
			require.NoError(t, row.Scan(&links, &first, &last))

			return links, first, last
		}

		require.NoError(t, ant.Link(ctx, db, rack, &Racks.Tags, tags...))

		links, _, _ := count()
		require.EqualValues(t, n, links)

		require.NoError(t, ant.Unlink(ctx, db, rack, &Racks.Tags, tags[:2100]...))

		links, first, last := count()
		require.Equal(t, [3]int64{100, 2101, n}, [3]int64{links, first, last})

		// The first 2,150 tags: 2,100 are added and the 50 from 2,151 on go.
		require.NoError(t, ant.SyncLinks(ctx, db, rack, &Racks.Tags, tags[:2150]...))

		links, first, last = count()
		require.Equal(t, [3]int64{2150, 1, 2150}, [3]int64{links, first, last})

		// The first 2,150 go and the last 50 come.
		require.NoError(t, ant.Toggle(ctx, db, rack, &Racks.Tags, tags...))

		links, first, last = count()
		require.Equal(t, [3]int64{50, 2151, n}, [3]int64{links, first, last})
	})
}
