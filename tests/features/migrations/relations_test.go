package migrations

import (
	"crypto/rand"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/schema"
)

// Author, Book, Shelf, Genre, and Series show how relations become foreign keys.
type Author struct {
	ant.Base
	Email string `ant:"unique"`
	Books []Book
	Fans  []Reader
}

func (Author) Configure(b *ant.ModelBuilder[Author]) {
	b.HasMany(&Authors.Books).OnDelete(ant.Cascade)
	b.ManyToMany(&Authors.Fans).Through("author_fans")
}

// Book has one required parent and two optional ones.
type Book struct {
	ant.Base
	AuthorID    int64
	Author      *Author
	EditorEmail *string
	Editor      *Author
	ShelfID     *int64
	Shelf       *Shelf
	GenreID     *int64
	ParentID    *int64
	Parent      *Book
}

func (Book) Configure(b *ant.ModelBuilder[Book]) {
	b.BelongsTo(&Books.Editor).
		ForeignKey(&Books.EditorEmail).
		References(&Authors.Email).
		ConstraintName("books_editor_fk")

	b.BelongsTo(&Books.Shelf).OnDelete(ant.SetNull).OnUpdate(ant.Cascade).NoIndex()
	b.BelongsTo(&Books.Parent).OnDelete(ant.Restrict)
	b.Index(&Books.AuthorID).And(&Books.CreatedAt)
}

// Shelf is only reachable through a relation, and still gets its table.
type Shelf struct {
	ID   int64
	Room string
}

// Reader is the other side of a many-to-many relation, and declares it too.
type Reader struct {
	ID      int64
	Authors []Author
}

func (Reader) Configure(b *ant.ModelBuilder[Reader]) {
	b.ManyToMany(&Readers.Authors).Through("author_fans")
}

// External belongs to another system, so migrations leave it alone.
type External struct{ ID int64 }

func (External) Configure(b *ant.ModelBuilder[External]) { b.ExcludeFromMigrations() }

// Report is a view, which belongs in the code folder.
type Report struct{ ID int64 }

func (Report) Configure(b *ant.ModelBuilder[Report]) { b.View("reports") }

// ReportPages reads the same view, and a value no column holds.
type ReportPages struct {
	ID    int64
	Pages int64
	Rank  int64 `ant:"computed"`
}

func (ReportPages) Configure(b *ant.ModelBuilder[ReportPages]) { b.View("reports") }

// Linked refers to External, with and without a foreign key.
type Linked struct {
	ID         int64
	ExternalID int64
	External   *External
	OtherID    int64
	Other      *Book
}

func (Linked) Configure(b *ant.ModelBuilder[Linked]) {
	b.BelongsTo(&Linkeds.Other).ForeignKey(&Linkeds.OtherID).NoForeignKey()
}

// LibraryDB declares its tables. Shelf and Reader come through relations.
type LibraryDB struct {
	ant.Context
	Authors   ant.Table[Author]
	Books     ant.Table[Book]
	Externals ant.Table[External]
	Reports   ant.Table[Report]
	Pages     ant.Table[ReportPages]
	Linked    ant.Table[Linked]
}

// Probes for the models.
var (
	Authors = ant.Fields[Author]()
	Books   = ant.Fields[Book]()
	Readers = ant.Fields[Reader]()
	Linkeds = ant.Fields[Linked]()
)

func keys(t *schema.Table) map[string]*schema.ForeignKey {
	out := map[string]*schema.ForeignKey{}

	for _, key := range t.ForeignKeys {
		out[key.Name] = key
	}

	return out
}

func indexed(t *schema.Table, name string) bool {
	for _, index := range t.Indexes {
		if index.Name == name {
			return true
		}
	}

	return false
}

func TestRelationsBecomeForeignKeys(t *testing.T) {
	s := schemaOf[LibraryDB](t)
	books := s.Table(schema.Ref{Name: "books"})
	got := keys(books)

	t.Run("both sides of a relation are one key, and either can configure it", func(t *testing.T) {
		require.Equal(t, "CASCADE", got["books_author_id_fkey"].OnDelete)
	})

	t.Run("a reference to a unique column", func(t *testing.T) {
		key := got["books_editor_fk"]
		require.Equal(t, []string{"email"}, key.RefColumns)
		require.Equal(t, "authors", key.RefTable)
	})

	t.Run("delete and update actions", func(t *testing.T) {
		require.Equal(t, "SET NULL", got["books_shelf_id_fkey"].OnDelete)
		require.Equal(t, "CASCADE", got["books_shelf_id_fkey"].OnUpdate)
		require.Equal(t, "RESTRICT", got["books_parent_id_fkey"].OnDelete)
	})

	t.Run("a field that only looks like a foreign key is not one", func(t *testing.T) {
		require.Len(t, got, 4, "GenreID has no relation behind it")
	})

	t.Run("foreign keys get an index, unless one already covers them", func(t *testing.T) {
		require.True(t, indexed(books, "books_editor_email_idx"))
		require.True(t, indexed(books, "books_parent_id_idx"))
		require.True(t, indexed(books, "books_author_id_created_at_idx"))

		require.False(
			t,
			indexed(books, "books_author_id_idx"),
			"the composite index starts with it",
		)

		require.False(t, indexed(books, "books_shelf_id_idx"), "NoIndex")
	})

	t.Run("models reached through relations get tables", func(t *testing.T) {
		require.NotNil(t, s.Table(schema.Ref{Name: "shelfs"}))
		require.NotNil(t, s.Table(schema.Ref{Name: "readers"}))
	})

	t.Run("a join table is declared once, whichever sides mention it", func(t *testing.T) {
		pivot := s.Table(schema.Ref{Name: "author_fans"})
		require.NotNil(t, pivot)
		require.ElementsMatch(t, []string{"author_id", "reader_id"}, pivot.PrimaryKey.Columns)
		require.Len(t, pivot.ForeignKeys, 2)
		require.Equal(t, "CASCADE", pivot.ForeignKeys[0].OnDelete)
		require.True(t, indexed(pivot, "author_fans_reader_id_idx"))
	})

	t.Run("views and excluded models have no table", func(t *testing.T) {
		require.Nil(t, s.Table(schema.Ref{Name: "reports"}))
		require.Nil(t, s.Table(schema.Ref{Name: "externals"}))
		require.Equal(t, []schema.Ref{{Name: "externals"}}, s.Unmanaged)
	})

	t.Run("a view keeps the columns its models read, for drift", func(t *testing.T) {
		require.Equal(
			t,
			[]*schema.View{{Name: "reports", Columns: []string{"id", "pages"}}},
			s.Views,
		)
	})

	t.Run("a key to an excluded table stays, and NoForeignKey removes one", func(t *testing.T) {
		linked := keys(s.Table(schema.Ref{Name: "linkeds"}))
		require.Contains(t, linked, "linkeds_external_id_fkey")
		require.NotContains(t, linked, "linkeds_other_id_fkey")
	})
}

// The whole model applies to a real database, and comes back identical.
func TestRelationsApply(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		p.sql("CREATE TABLE externals (id bigint PRIMARY KEY)")
		// Migrations leave views to the code folder, and drift checks the one
		// Report reads is there.
		p.write(
			"code/reports.sql",
			p.view("reports", "SELECT 1 AS id, 2 AS pages"),
		)

		must[LibraryDB](p, "diff", "start")
		must[LibraryDB](p, "up")
		require.Contains(t, must[LibraryDB](p, "drift"), "No drift")
	})
}

// Invoice lives in a database schema of its own.
type Invoice struct {
	ID         int64
	CustomerID int64
	Customer   *Customer
}

func (Invoice) Configure(b *ant.ModelBuilder[Invoice]) { b.Schema(billingSchema) }

var billingSchema = "billing_test_" + strings.ToLower(rand.Text())

// Customer lives in the default schema.
type Customer struct {
	ID       int64
	Invoices []Invoice
}

// BillingDB uses two schemas.
type BillingDB struct {
	ant.Context
	Invoices  ant.Table[Invoice]
	Customers ant.Table[Customer]
}

// A model in another schema creates that schema, and everything stays qualified.
func TestMultipleSchemas(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		dropSchemaAfter(p, billingSchema)
		must[BillingDB](p, "diff", "start")
		text := p.read("versions/0001_start.up.sql")
		schemaName := postgres.Dialect.Quote(billingSchema)
		require.Contains(t, text, "CREATE SCHEMA IF NOT EXISTS "+schemaName)
		require.Contains(t, text, "CREATE TABLE "+schemaName+`."invoices"`)
		must[BillingDB](p, "up")
		require.Contains(t, must[BillingDB](p, "drift"), "No drift")

		require.Equal(
			t,
			1,
			scalar[int](
				p,
				"SELECT count(*) FROM information_schema.tables WHERE table_schema = $1",
				billingSchema,
			),
		)
	})
}

// BadSetNull asks for NULL in a column that cannot hold it.
type BadSetNull struct {
	ID       int64
	ParentID int64
	Parent   *BadSetNull
}

func (BadSetNull) Configure(b *ant.ModelBuilder[BadSetNull]) {
	b.BelongsTo(&BadSetNulls.Parent).OnDelete(ant.SetNull)
}

// BadSetNullDB holds BadSetNull.
type BadSetNullDB struct {
	ant.Context
	Rows ant.Table[BadSetNull]
}

// BadSetNulls is BadSetNull's probe.
var BadSetNulls = ant.Fields[BadSetNull]()

// A model that cannot work is an error at generation, not at the first delete.
func TestInvalidRelations(t *testing.T) {
	_, err := ant.SchemaOf[BadSetNullDB](postgres.Dialect)
	require.ErrorIs(t, err, ant.ErrBadSchema)
	require.ErrorContains(t, err, "cannot hold NULL")
}

// SetNullNode, CascadeNode and MovedNode refer to their own table with each
// action SQL Server refuses, and KeyedNode with a key declared on its own.
type SetNullNode struct {
	ID       int64
	ParentID *int64
	Parent   *SetNullNode
}

func (SetNullNode) Configure(b *ant.ModelBuilder[SetNullNode]) {
	b.BelongsTo(&SetNullNodes.Parent).ForeignKey(&SetNullNodes.ParentID).OnDelete(ant.SetNull)
}

type CascadeNode struct {
	ID       int64
	ParentID *int64
	Parent   *CascadeNode
}

func (CascadeNode) Configure(b *ant.ModelBuilder[CascadeNode]) {
	b.BelongsTo(&CascadeNodes.Parent).ForeignKey(&CascadeNodes.ParentID).OnDelete(ant.Cascade)
}

type MovedNode struct {
	ID       int64
	ParentID *int64
	Parent   *MovedNode
}

func (MovedNode) Configure(b *ant.ModelBuilder[MovedNode]) {
	b.BelongsTo(&MovedNodes.Parent).ForeignKey(&MovedNodes.ParentID).OnUpdate(ant.Cascade)
}

type KeyedNode struct {
	ID       int64
	ParentID *int64
}

func (KeyedNode) Configure(b *ant.ModelBuilder[KeyedNode]) {
	b.ForeignKey(ant.F(&KeyedNodes.ParentID)).
		References(ant.F(&KeyedNodes.ID)).
		OnDelete(ant.Cascade)
}

// Follower follows others of its kind through a join table ant makes, whose two
// keys both cascade.
type Follower struct {
	ID      int64
	Follows []Follower
}

func (Follower) Configure(b *ant.ModelBuilder[Follower]) {
	b.ManyToMany(&Followers.Follows).Through("follows").PivotColumns("follower_id", "followed_id")
}

// Colleague does the same through Mentorship, a model whose second key does not
// cascade, which SQL Server takes.
type Colleague struct {
	ID      int64
	Mentors []Colleague
}

func (Colleague) Configure(b *ant.ModelBuilder[Colleague]) {
	b.ManyToMany(&Colleagues.Mentors).
		Through("mentorships").
		PivotColumns("colleague_id", "mentor_id")
}

type Mentorship struct {
	ID          int64
	ColleagueID int64
	Colleague   *Colleague
	MentorID    int64
	Mentor      *Colleague
}

func (Mentorship) Configure(b *ant.ModelBuilder[Mentorship]) {
	b.BelongsTo(&Mentorships.Colleague).ForeignKey(&Mentorships.ColleagueID).OnDelete(ant.Cascade)
	b.BelongsTo(&Mentorships.Mentor).ForeignKey(&Mentorships.MentorID).OnDelete(ant.NoAction)
}

var (
	SetNullNodes = ant.Fields[SetNullNode]()
	CascadeNodes = ant.Fields[CascadeNode]()
	MovedNodes   = ant.Fields[MovedNode]()
	KeyedNodes   = ant.Fields[KeyedNode]()
	Followers    = ant.Fields[Follower]()
	Colleagues   = ant.Fields[Colleague]()
	Mentorships  = ant.Fields[Mentorship]()
)

type rowsDB[M any] struct {
	ant.Context
	Rows ant.Table[M]
}

type mentorDB struct {
	ant.Context
	Mentorships ant.Table[Mentorship]
	Colleagues  ant.Table[Colleague]
}

// SQL Server refuses a key that cascades or sets NULL back into its own table
// with error 1785, when the migration runs. So it is an error when the schema is
// built, for that database only (#465).
func TestSelfReferenceSQLServer(t *testing.T) {
	for want, of := range map[string]func(dialect.Dialect, ...ant.Option) (*schema.Schema, error){
		"set_null_nodes.parent_id": ant.SchemaOf[rowsDB[SetNullNode]],
		"cascade_nodes.parent_id":  ant.SchemaOf[rowsDB[CascadeNode]],
		"moved_nodes.parent_id":    ant.SchemaOf[rowsDB[MovedNode]],
		"keyed_nodes.parent_id":    ant.SchemaOf[rowsDB[KeyedNode]],
		"follows joins followers":  ant.SchemaOf[rowsDB[Follower]],
	} {
		_, err := of(sqlserver.Dialect)
		require.ErrorIs(t, err, ant.ErrBadSchema, want)
		require.ErrorContains(t, err, want)
		require.ErrorContains(t, err, "NoAction")

		_, err = of(postgres.Dialect)
		require.NoError(t, err, want)
	}
}

// What the error says to do instead works on the server.
func TestSelfReferenceThroughAModel(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		db, err := ant.Open[mentorDB](t.Context(), p.target.Dialect, p.target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		require.NoError(t, db.EnsureCreated(t.Context()))
	})
}

// EnsureCreated builds tables straight from the structs, for tests and prototypes.
// EnsureDeleted removes them.
func TestEnsureCreated(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		db := open[V3DB](p)
		ctx := t.Context()

		require.NoError(t, db.EnsureCreated(ctx))

		require.NoError(
			t,
			db.Accounts.Insert(ctx, &V3Account{DisplayName: "Ada", Email: "ada@example.com"}),
		)

		t.Run("existing tables are left alone", func(t *testing.T) {
			require.NoError(t, db.EnsureCreated(ctx))
			require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM accounts"))
		})

		t.Run("only missing tables are created", func(t *testing.T) {
			p.sql("DROP TABLE notes")
			require.NoError(t, db.EnsureCreated(ctx))
			require.NotEmpty(t, p.columns("notes"))
			require.Equal(t, 1, scalar[int](p, "SELECT count(*) FROM accounts"))
		})

		t.Run("EnsureDeleted drops them", func(t *testing.T) {
			require.NoError(t, db.EnsureDeleted(ctx))
			require.Empty(t, p.columns("accounts"))
			require.NoError(t, db.EnsureDeleted(ctx), "and is safe to repeat")
		})
	})
}

// Org's key is a string typed uuid. A foreign key to it with no type of its own
// was text, which PostgreSQL cannot join to uuid, so the first up failed though
// Open, check and diff had passed (#187). It takes the key's type now.
type Org struct {
	ID   string
	Name string
}

func (Org) Configure(b *ant.ModelBuilder[Org]) {
	b.Key(&Orgs.ID).NotGenerated()
	b.Column(&Orgs.ID).Type("uuid").Default("gen_random_uuid()")
}

type Seat struct {
	ID    int64
	OrgID string
	Org   *Org
}

var Orgs = ant.Fields[Org]()

type OrgDB struct {
	ant.Context
	Orgs  ant.Table[Org]
	Seats ant.Table[Seat]
}

func TestForeignKeyTakesItsTargetsType(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[OrgDB](p, "diff", "start")
		require.Contains(t, p.read("versions/0001_start.up.sql"), `"org_id" uuid NOT NULL`)
		must[OrgDB](p, "up")

		db := open[OrgDB](p)
		org := &Org{Name: "a"}
		require.NoError(t, db.Orgs.Insert(t.Context(), org))
		require.NoError(t, db.Seats.Insert(t.Context(), &Seat{OrgID: org.ID}))
		require.Contains(t, must[OrgDB](p, "drift"), "No drift")
	})
}

// A required foreign key added to a table with rows can't be filled with the
// zero value, as other new NOT NULL columns are: no row has key 0, so the file
// could never apply (#186). The column is added NULL and made NOT NULL after,
// and the file says to fill it in between.
type Gadget struct {
	ID   int64
	Name string
}

type GadgetDB struct {
	ant.Context
	Gadgets ant.Table[Gadget]
}

type Maker struct {
	ID   int64
	Name string
}

type MadeGadget struct {
	ID      int64
	Name    string
	MakerID int64
	Maker   *Maker
}

func (MadeGadget) Configure(b *ant.ModelBuilder[MadeGadget]) { b.Table("gadgets") }

type MadeGadgetDB struct {
	ant.Context
	Gadgets ant.Table[MadeGadget]
	Makers  ant.Table[Maker]
}

func TestNewRequiredForeignKeyColumn(t *testing.T) {
	eachPostgres(t, func(t *testing.T, p *project) {
		must[GadgetDB](p, "diff", "start")
		must[GadgetDB](p, "up")
		p.sql("INSERT INTO gadgets (name) VALUES ('g')")

		must[MadeGadgetDB](p, "diff", "add_maker")

		file := "versions/0002_add_maker.up.sql"
		text := p.read(file)
		require.Contains(t, text, `ALTER TABLE "gadgets" ADD COLUMN "maker_id" bigint;`)
		require.Contains(t, text, `ALTER TABLE "gadgets" ALTER COLUMN "maker_id" SET NOT NULL;`)
		require.Contains(t, text, "need a maker_id that refers to a row of makers")
		require.NotContains(t, text, "DEFAULT 0")

		_, err := run[MadeGadgetDB](p, "up")
		require.ErrorContains(t, err, "contains null values", "left as it is, it says why")

		p.write(file, strings.Replace(
			text,
			`ALTER TABLE "gadgets" ALTER COLUMN "maker_id" SET NOT NULL;`,
			"INSERT INTO makers (name) VALUES ('m');\n"+
				"UPDATE gadgets SET maker_id = (SELECT id FROM makers);\n"+
				`ALTER TABLE "gadgets" ALTER COLUMN "maker_id" SET NOT NULL;`,
			1,
		))

		must[MadeGadgetDB](p, "up")
		require.Contains(t, must[MadeGadgetDB](p, "drift"), "No drift")
	})
}

// Division and Worker point at each other: a division has a manager, and a worker
// a division.
type (
	Division struct {
		ID        int64
		Name      string
		ManagerID *int64
		Staff     []Worker
	}

	Worker struct {
		ID         int64
		Name       string
		DivisionID int64
		Manages    []Division
	}

	// CompanyDB holds the two.
	CompanyDB struct {
		ant.Context
		Divisions ant.Table[Division]
		Workers   ant.Table[Worker]
	}
)

func (Division) Configure(b *ant.ModelBuilder[Division]) {
	b.HasMany(&Divisions.Staff).ForeignKey(&Workers.DivisionID)
}

func (Worker) Configure(b *ant.ModelBuilder[Worker]) {
	b.HasMany(&Workers.Manages).ForeignKey(&Divisions.ManagerID)
}

// The probes of the two.
var (
	Divisions = ant.Fields[Division]()
	Workers   = ant.Fields[Worker]()
)

// Tables whose foreign keys form a circle have no order to drop them in, so
// their keys go first (#475).
func TestEnsureDeletedDropsACircle(t *testing.T) {
	each(t, func(t *testing.T, p *project) {
		db := open[CompanyDB](p)
		ctx := t.Context()

		require.NoError(t, db.EnsureCreated(ctx))

		division := &Division{Name: "Research"}
		require.NoError(t, db.Divisions.Insert(ctx, division))

		worker := &Worker{Name: "Ada", DivisionID: division.ID}
		require.NoError(t, db.Workers.Insert(ctx, worker))

		p.sql(fmt.Sprintf("UPDATE divisions SET manager_id = %d", worker.ID))

		require.NoError(t, db.EnsureDeleted(ctx))
		require.Empty(t, p.columns("divisions"))
		require.Empty(t, p.columns("workers"))
		require.NoError(t, db.EnsureDeleted(ctx), "and is safe to repeat")
	})
}
