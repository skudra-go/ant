package relations

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// A RIGHT or FULL join keeps the joined model's rows, so a soft delete or a
// global filter of the joined model cannot go in the ON clause: a row it
// rejects would come back anyway, with the other side NULL. The filter joins
// inside a derived table instead, and the root model's filters move out of
// WHERE the same way (#446).
type wideJoinItem struct {
	ID        int64
	UserID    int64
	Name      string
	DeletedAt ant.DeletedAt
}

func (wideJoinItem) Configure(b *ant.ModelBuilder[wideJoinItem]) {
	b.Table("wide_join_items")
}

type tenantItem struct {
	ID       int64
	UserID   int64
	TenantID int64
}

func (tenantItem) Configure(b *ant.ModelBuilder[tenantItem]) {
	b.Table("tenant_items")
	b.Filter("tenant", func(context.Context) ant.Cond { return ant.Eq(&tenantItems.TenantID, 1) })
}

var (
	wideJoinItems = ant.Fields[wideJoinItem]()
	tenantItems   = ant.Fields[tenantItem]()
)

type wideJoinDB struct {
	ant.Context
	Users       ant.Table[fixture.User]
	TenantItems ant.Table[tenantItem]
}

func seedWideJoin(
	t *testing.T,
	target testdb.Target,
	app *fixture.AppDB,
) (alice, bob *fixture.User) {
	t.Helper()
	ctx := t.Context()

	timeType := "TIMESTAMP"

	if target.Name == "sqlserver" {
		timeType = "DATETIME2"
	}

	_, err := target.DB.ExecContext(ctx, `CREATE TABLE wide_join_items (
		id INT PRIMARY KEY, user_id INT NOT NULL, name VARCHAR(50) NOT NULL, deleted_at `+timeType+` NULL
	)`)
	require.NoError(t, err)

	_, err = target.DB.ExecContext(ctx, `CREATE TABLE tenant_items (
		id INT PRIMARY KEY, user_id INT NOT NULL, tenant_id INT NOT NULL
	)`)
	require.NoError(t, err)

	users := fixture.SeedUsers(t, app, "alice", 30, "bob", 25)
	alice, bob = users[0], users[1]

	_, err = target.DB.ExecContext(ctx, fmt.Sprintf(
		`INSERT INTO wide_join_items (id, user_id, name, deleted_at) VALUES
			(1, %d, 'kept', NULL),
			(2, %d, 'gone', CURRENT_TIMESTAMP)`,
		alice.ID,
		alice.ID,
	))
	require.NoError(t, err)

	_, err = target.DB.ExecContext(ctx, fmt.Sprintf(
		`INSERT INTO tenant_items (id, user_id, tenant_id) VALUES
			(1, %d, 1),
			(2, %d, 2)`,
		alice.ID,
		alice.ID,
	))
	require.NoError(t, err)

	return alice, bob
}

func openWideJoinDB(t *testing.T, target testdb.Target) *wideJoinDB {
	t.Helper()

	db, err := ant.Open[wideJoinDB](t.Context(), target.Dialect, target.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func TestConformanceWideJoinFilters(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		app := fixture.OpenApp(t, target)
		seedWideJoin(t, target, app)

		t.Run("right join drops a soft-deleted joined row", func(t *testing.T) {
			n, err := app.Users.RightJoinOn[wideJoinItem](
				ant.EqCol(&wideJoinItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("right join honors a joined model's filter", func(t *testing.T) {
			n, err := app.Users.RightJoinOn[tenantItem](
				ant.EqCol(&tenantItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 1, n)
		})

		t.Run("WithDeleted keeps the joined rows", func(t *testing.T) {
			n, err := app.Users.WithDeleted().RightJoinOn[wideJoinItem](
				ant.EqCol(&wideJoinItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
		})

		t.Run("right join filters a root that has a filter", func(t *testing.T) {
			db := openWideJoinDB(t, target)

			// TenantItems is the root and filters on tenant 1. The join keeps
			// every user, so bob, whose item side is NULL, must survive the
			// root's filter, and alice's tenant 2 item must not. Filtering in
			// WHERE drops bob's row (NULL tenant) and leaves 1.
			n, err := db.TenantItems.RightJoinOn[fixture.User](
				ant.EqCol(&tenantItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
		})

		if target.Name == "mysql" || target.Name == "mariadb" {
			return // no FULL JOIN
		}

		t.Run("full join drops a soft-deleted joined row", func(t *testing.T) {
			n, err := app.Users.FullJoinOn[wideJoinItem](
				ant.EqCol(&wideJoinItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n) // alice with the kept item, bob with none
		})

		t.Run("full join filters a root that has a filter", func(t *testing.T) {
			db := openWideJoinDB(t, target)

			n, err := db.TenantItems.FullJoinOn[fixture.User](
				ant.EqCol(&tenantItems.UserID, &fixture.Users.ID),
			).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 2, n) // alice with tenant 1's item, bob with none
		})
	})
}

type labelTenantKey struct{}

type taggedDoc struct {
	ant.Base
	Title        string
	Labels       []docLabel
	ActiveLabels []docLabel
}

func (taggedDoc) Configure(b *ant.ModelBuilder[taggedDoc]) {
	b.Table("tagged_docs")

	b.ManyToMany(&TaggedDocs.Labels).
		Through("tagged_doc_labels").
		PivotColumns("doc_id", "label_id")

	b.ManyToMany(&TaggedDocs.ActiveLabels).
		Through("tagged_doc_labels").
		PivotColumns("doc_id", "label_id").
		Where(ant.Eq(&DocLabels.Active, true))
}

type docLabel struct {
	ant.Base
	Name      string
	TenantID  int64
	Active    bool
	DeletedAt ant.DeletedAt
	Related   []docLabel
}

func (docLabel) Configure(b *ant.ModelBuilder[docLabel]) {
	b.Table("doc_labels")

	b.ManyToMany(&DocLabels.Related).
		Through("doc_label_links").
		PivotColumns("label_id", "related_id")

	b.Filter("tenant", func(ctx context.Context) ant.Cond {
		tenantID, ok := ctx.Value(labelTenantKey{}).(int64)
		if !ok {
			tenantID = 1
		}

		return ant.Eq(&DocLabels.TenantID, tenantID)
	})
}

type docLabelLink struct {
	ID        int64
	LabelID   int64
	Label     *docLabel
	RelatedID int64
	Related   *docLabel
}

func (docLabelLink) Configure(b *ant.ModelBuilder[docLabelLink]) {
	b.Table("doc_label_links")

	b.BelongsTo(&DocLabelLinks.Label).
		ForeignKey(&DocLabelLinks.LabelID).
		OnDelete(ant.Cascade)

	b.BelongsTo(&DocLabelLinks.Related).
		ForeignKey(&DocLabelLinks.RelatedID).
		OnDelete(ant.NoAction)
}

var (
	TaggedDocs    = ant.Fields[taggedDoc]()
	DocLabels     = ant.Fields[docLabel]()
	DocLabelLinks = ant.Fields[docLabelLink]()
)

type taggedDocDB struct {
	ant.Context
	Docs       ant.Table[taggedDoc]
	Labels     ant.Table[docLabel]
	LabelLinks ant.Table[docLabelLink]
}

// LeftJoinMany over a many-to-many relation must not turn a filtered-out or
// soft-deleted target row into an extra empty row for the parent (#726).
func TestConformanceLeftJoinManyTargetFilters(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[taggedDocDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		alpha := &taggedDoc{Title: "alpha"}
		beta := &taggedDoc{Title: "beta"}
		gamma := &taggedDoc{Title: "gamma"}
		require.NoError(t, db.Docs.Insert(ctx, alpha, beta, gamma))

		kept := &docLabel{Name: "keep", TenantID: 1, Active: true}
		dormant := &docLabel{Name: "dormant", TenantID: 1, Active: false}
		goneOne := &docLabel{Name: "gone-1", TenantID: 1, Active: true}
		goneTwo := &docLabel{Name: "gone-2", TenantID: 1, Active: true}
		foreign := &docLabel{Name: "foreign", TenantID: 2, Active: true}
		require.NoError(t, db.Labels.Insert(ctx, kept, dormant, goneOne, goneTwo, foreign))

		require.NoError(
			t,
			ant.Link(ctx, db, alpha, &TaggedDocs.Labels, kept, dormant, goneOne, foreign),
		)

		require.NoError(t, ant.Link(ctx, db, beta, &TaggedDocs.Labels, goneOne, goneTwo, foreign))
		require.NoError(t, ant.Link(ctx, db, kept, &DocLabels.Related, dormant, goneOne, foreign))

		require.NoError(t, db.Labels.DeleteByID(ctx, goneOne.ID))
		require.NoError(t, db.Labels.DeleteByID(ctx, goneTwo.ID))

		labelPair := func(d *taggedDoc, l *docLabel) string {
			if l == nil {
				return d.Title + ":none"
			}

			return d.Title + ":" + l.Name
		}

		t.Run("soft delete and tenant filter drop hidden targets", func(t *testing.T) {
			got, err := db.Docs.LeftJoinMany(&TaggedDocs.Labels).
				Order(ant.Col(&TaggedDocs.Title).Asc(), ant.Col(&DocLabels.Name).Asc()).
				Select(labelPair).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]string{
					"alpha:dormant",
					"alpha:keep",
					"beta:none",
					"gamma:none",
				},
				got,
			)

			n, err := db.Docs.LeftJoinMany(&TaggedDocs.Labels).Count(ctx)
			require.NoError(t, err)
			require.EqualValues(t, 4, n)
		})

		t.Run("relation scope drops non-matching targets without empty rows", func(t *testing.T) {
			got, err := db.Docs.LeftJoinMany(&TaggedDocs.ActiveLabels).
				Order(ant.Col(&TaggedDocs.Title).Asc(), ant.Col(&DocLabels.Name).Asc()).
				Select(labelPair).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]string{
					"alpha:keep",
					"beta:none",
					"gamma:none",
				},
				got,
			)
		})

		t.Run("WithDeleted reveals soft-deleted targets", func(t *testing.T) {
			got, err := db.Docs.WithDeleted().LeftJoinMany(&TaggedDocs.ActiveLabels).
				Order(ant.Col(&TaggedDocs.Title).Asc(), ant.Col(&DocLabels.Name).Asc()).
				Select(labelPair).
				All(ctx)
			require.NoError(t, err)

			require.Equal(
				t,
				[]string{
					"alpha:gone-1",
					"alpha:keep",
					"beta:gone-1",
					"beta:gone-2",
					"gamma:none",
				},
				got,
			)
		})

		t.Run("context tenant switch applies inside derived join", func(t *testing.T) {
			otherTenant := context.WithValue(ctx, labelTenantKey{}, int64(2))

			got, err := db.Docs.LeftJoinMany(&TaggedDocs.Labels).
				Order(ant.Col(&TaggedDocs.Title).Asc(), ant.Col(&DocLabels.Name).Asc()).
				Select(labelPair).
				All(otherTenant)
			require.NoError(t, err)

			require.Equal(
				t,
				[]string{
					"alpha:foreign",
					"beta:foreign",
					"gamma:none",
				},
				got,
			)
		})

		t.Run("self-referential many-to-many left join keeps target filters", func(t *testing.T) {
			got, err := db.Labels.LeftJoinMany(&DocLabels.Related).
				Where(ant.Eq(&DocLabels.Name, "keep")).
				Select(func(owner *docLabel, related *docLabel) string {
					if related == nil {
						return owner.Name + ":none"
					}

					return owner.Name + ":" + related.Name
				}).
				All(ctx)
			require.NoError(t, err)
			require.Equal(t, []string{"keep:dormant"}, got)
		})
	})
}
