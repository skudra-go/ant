package meta

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/skudra-go/ant/internal/errs"
)

type base struct {
	ID        int64
	CreatedAt time.Time
}

// Base is embedded by the fixtures, as ant.Base is by users.
type Base = base

type user struct {
	Base
	Name   string
	Email  string `ant:"unique"`
	Secret string `ant:"-"`
	Nick   string `ant:"column=nickname"`
	Bio    *string
	Tags   []string
	Posts  []post
	//lint:ignore U1000 proves unexported fields are skipped
	private int
}

type post struct {
	Base
	UserID int64
	Title  string
	User   *user
}

func TestModelColumns(t *testing.T) {
	m := Of[user]()
	if m.Table.Name != "users" {
		t.Errorf("table = %q", m.Table.Name)
	}

	var got []string

	for _, f := range m.Fields {
		got = append(got, f.Column)
	}

	want := []string{"id", "created_at", "name", "email", "nickname", "bio", "tags"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("columns = %v, want %v", got, want)
	}

	if !m.Column("id").Primary {
		t.Error("id is not primary")
	}

	if !m.Column("email").Unique {
		t.Error("email is not unique")
	}
}

func TestModelRelations(t *testing.T) {
	u, p := Of[user](), Of[post]()
	if len(u.Relations) != 1 || u.Relations[0].Kind != Many ||
		u.Relations[0].Target != reflect.TypeFor[post]() {
		t.Errorf("user relations = %+v", u.Relations)
	}

	if len(p.Relations) != 1 || p.Relations[0].Kind != One ||
		p.Relations[0].Target != reflect.TypeFor[user]() {
		t.Errorf("post relations = %+v", p.Relations)
	}
}

func column(t *testing.T, ref Ref, ok bool) string {
	t.Helper()

	if !ok || ref.Field == nil {
		t.Fatalf("not a column: %+v, %v", ref, ok)
	}

	return ref.Field.Column
}

func TestResolveColumns(t *testing.T) {
	u := Probe[user]()

	cases := []struct {
		name, want string
		ref        func() (Ref, bool)
	}{
		{"promoted first field", "id", func() (Ref, bool) { return Resolve(&u.ID) }},
		{
			"promoted second field",
			"created_at",
			func() (Ref, bool) { return Resolve(&u.CreatedAt) },
		},
		{"direct", "name", func() (Ref, bool) { return Resolve(&u.Name) }},
		{"tag override", "nickname", func() (Ref, bool) { return Resolve(&u.Nick) }},
		{"pointer column", "bio", func() (Ref, bool) { return Resolve(&u.Bio) }},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ref, ok := c.ref()
			if got := column(t, ref, ok); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestResolveRelations(t *testing.T) {
	u, p := Probe[user](), Probe[post]()
	if ref, ok := Resolve(&u.Posts); !ok || ref.Relation == nil || ref.Relation.Name != "Posts" {
		t.Errorf("Posts: %+v, %v", ref, ok)
	}

	if ref, ok := Resolve(&p.User); !ok || ref.Relation == nil || ref.Relation.Name != "User" {
		t.Errorf("User: %+v, %v", ref, ok)
	}
}

func TestResolveDistinguishesSharedAddress(t *testing.T) {
	u := Probe[user]()
	if _, ok := Resolve(&u.Base); ok {
		t.Error("embedded struct resolved as a field")
	}

	ref, ok := Resolve(&u.ID)
	if got := column(t, ref, ok); got != "id" {
		t.Errorf("got %q", got)
	}
}

func TestResolveSeparatesModels(t *testing.T) {
	u, p := Probe[user](), Probe[post]()
	a, _ := Resolve(&u.ID)

	b, _ := Resolve(&p.ID)
	if a.Model == b.Model {
		t.Error("probes of different models resolved to one model")
	}
}

func TestResolveRejectsNonProbe(t *testing.T) {
	x := 5
	if _, ok := Resolve(&x); ok {
		t.Error("local variable resolved")
	}

	var u user
	if _, ok := Resolve(&u.Name); ok {
		t.Error("field of a non-probe struct resolved")
	}
}

func TestProbeSurvivesGC(t *testing.T) {
	u := Probe[user]()
	before := reflect.ValueOf(&u.Name).Pointer()

	runtime.GC()
	runtime.GC()

	if after := reflect.ValueOf(&u.Name).Pointer(); after != before {
		t.Fatalf("probe moved: %x to %x", before, after)
	}

	ref, ok := Resolve(&u.Name)
	if got := column(t, ref, ok); got != "name" {
		t.Errorf("got %q", got)
	}
}

// raced is a model first registered by several goroutines at once. Each type
// argument makes a distinct model.
type raced[N any] struct {
	ID   int64
	Name string
	N    N
}

// Goroutines that register models at once, while others resolve fields, agree
// on one model and one probe per type and lose no registration. Run it with
// -race, which checks that readers never see a snapshot being written.
func TestRegistryUnderConcurrency(t *testing.T) {
	type got struct {
		model *Model
		probe unsafe.Pointer
	}

	register := []func() got{
		func() got { return got{Of[raced[int8]](), unsafe.Pointer(Probe[raced[int8]]())} },
		func() got { return got{Of[raced[int16]](), unsafe.Pointer(Probe[raced[int16]]())} },
		func() got { return got{Of[raced[int32]](), unsafe.Pointer(Probe[raced[int32]]())} },
		func() got { return got{Of[raced[int64]](), unsafe.Pointer(Probe[raced[int64]]())} },
		func() got { return got{Of[raced[uint8]](), unsafe.Pointer(Probe[raced[uint8]]())} },
		func() got { return got{Of[raced[uint16]](), unsafe.Pointer(Probe[raced[uint16]]())} },
		func() got { return got{Of[raced[uint32]](), unsafe.Pointer(Probe[raced[uint32]]())} },
		func() got { return got{Of[raced[uint64]](), unsafe.Pointer(Probe[raced[uint64]]())} },
	}

	const each = 4

	u := Probe[user]()
	results := make([][]got, len(register))
	start := make(chan struct{})
	done := make(chan struct{})

	var wg sync.WaitGroup

	for i, f := range register {
		results[i] = make([]got, each)

		for j := range each {
			wg.Go(func() {
				<-start

				results[i][j] = f()
			})
		}
	}

	resolved := make(chan bool, 1)

	go func() {
		ok := true

		<-start

		for {
			select {
			case <-done:
				resolved <- ok

				return
			default:
			}

			if ref, found := Resolve(&u.Name); !found || ref.Field.Column != "name" {
				ok = false
			}
		}
	}()

	close(start)
	wg.Wait()
	close(done)

	if !<-resolved {
		t.Error("a field of a registered probe failed to resolve while others registered")
	}

	for i, row := range results {
		for _, r := range row[1:] {
			if r != row[0] {
				t.Errorf("type %d: goroutines got different models or probes", i)
			}
		}

		if OfType(row[0].model.Type) != row[0].model {
			t.Errorf("type %d: the registry lost its model", i)
		}

		// Fields at the probe's address resolve to the probe's own model.
		ref, ok := Resolve((*string)(unsafe.Add(row[0].probe, row[0].model.Fields[1].Offset)))
		if !ok || ref.Model != row[0].model {
			t.Errorf("type %d: the registry lost its probe", i)
		}
	}
}

func TestLinks(t *testing.T) {
	type node struct {
		ID       int64
		ParentID *int64
		Parent   *node
		Children []node
	}

	type owner struct {
		ID int64
		A  []post2
	}

	u, p := Of[user](), Of[post]()

	many, err := u.Relations[0].Link()
	if err != nil || many.Local.Column != "id" || many.Foreign.Column != "user_id" ||
		many.BelongsTo {
		t.Errorf("user.Posts = %+v, %v", many, err)
	}

	one, err := p.Relations[0].Link()
	if err != nil || one.Local.Column != "user_id" || one.Foreign.Column != "id" || !one.BelongsTo {
		t.Errorf("post.User = %+v, %v", one, err)
	}

	n := Of[node]()

	parent, err := n.Relations[0].Link()
	if err != nil || parent.Local.Column != "parent_id" || !parent.BelongsTo {
		t.Errorf("node.Parent = %+v, %v", parent, err)
	}

	children, err := n.Relations[1].Link()
	if err != nil || children.Foreign.Column != "parent_id" || children.BelongsTo {
		t.Errorf("node.Children = %+v, %v", children, err)
	}

	if _, err := Of[owner]().Relations[0].Link(); !errors.Is(err, errs.ErrNoForeignKey) {
		t.Errorf("no key: %v", err)
	}
}

func TestSelfHasOneLink(t *testing.T) {
	type folder struct {
		ID       int64
		ParentID *int64
		Parent   *folder
		Child    *folder
	}

	model := Of[folder]()
	parent, child := model.Relations[0], model.Relations[1]
	child.ExplicitHasOne = true
	child.ForeignKey = model.field("ParentID")

	link, err := child.Link()
	if err != nil {
		t.Fatal(err)
	}

	if link.Target != model || link.BelongsTo || link.Local.Column != "id" ||
		link.Foreign.Column != "parent_id" {
		t.Errorf("folder.Child link = %+v", link)
	}

	parent.ExplicitHasOne = true

	if _, err := parent.Link(); !errors.Is(err, errs.ErrNoForeignKey) {
		t.Errorf("HasOne without a related-row foreign key = %v, want ErrNoForeignKey", err)
	}
}

type post2 struct{ ID int64 }

func TestKeyNormalizesAcrossTypes(t *testing.T) {
	type row struct {
		A int32
		B int64
		C *int64
		D *int64
		E sql.Null[int64]
		F sql.Null[int64]
		G string
	}

	m := Of[row]()
	v := int64(7)
	r := row{
		A: 7,
		B: 7,
		C: &v,
		E: sql.Null[int64]{V: 7, Valid: true},
		G: "x",
	}

	for _, f := range m.Fields {
		got, ok := f.Key(unsafe.Pointer(&r))

		switch f.Short {
		case "D", "F":
			if ok {
				t.Errorf("%s: want NULL, got %v", f.Short, got)
			}
		case "G":
			if got != "x" {
				t.Errorf("G = %v", got)
			}
		default:
			if got != int64(7) {
				t.Errorf("%s = %#v", f.Short, got)
			}
		}
	}
}

func TestNames(t *testing.T) {
	for in, want := range map[string]string{
		"UserID":    "user_id",
		"ID":        "id",
		"CreatedAt": "created_at",
		"HTTPCode":  "http_code",
		"Name":      "name",
		// A plural initialism is one word, as Go writes it (#207).
		"IDs":        "ids",
		"MediaIDs":   "media_ids",
		"URLs":       "urls",
		"IDsByName":  "ids_by_name",
		"UserIDs":    "user_ids",
		"HTTPServer": "http_server",
		"URLSet":     "url_set",
		"HTTPSPort":  "https_port",
		"APIKey":     "api_key",
		// A version digit stays with its initialism.
		"IPv4Address": "ipv4_address",
		"IPv6":        "ipv6",
		"OAuth2Token": "oauth2_token",
		"OAuthToken":  "oauth_token",
		"Int64Value":  "int64_value",
		"Base64":      "base64",
		"S3Bucket":    "s3_bucket",
		"XCoordinate": "x_coordinate",
		"Ünïcode":     "ünïcode",
	} {
		if got := ColumnName(in); got != want {
			t.Errorf("ColumnName(%q) = %q, want %q", in, got, want)
		}
	}

	for in, want := range map[string]string{
		"User":      "users",
		"Post":      "posts",
		"Category":  "categories",
		"Box":       "boxes",
		"OrderItem": "order_items",
		"Key":       "keys",
		// A name that is already plural stays as it is (#207).
		"JSONTags":    "json_tags",
		"JSONTag":     "json_tags",
		"Settings":    "settings",
		"UserStats":   "user_stats",
		"News":        "news",
		"Status":      "statuses",
		"Address":     "addresses",
		"Bus":         "buses",
		"Alias":       "aliases",
		"IPv4Address": "ipv4_addresses",
	} {
		if got := TableName(in); got != want {
			t.Errorf("TableName(%q) = %q, want %q", in, got, want)
		}
	}
}

// Wrap is a generic model.
type Wrap[T any] struct {
	ID int64
	V  T
}

// Pair is a generic model of two types.
type Pair[A, B any] struct {
	ID    int64
	Left  A
	Right B
}

// A generic model's table is named by its type and its type arguments, without
// their import paths: Wrap[models.User] was wrap[example.com/app/models.user]s,
// past PostgreSQL's 63 bytes (#207).
func TestGenericModelNames(t *testing.T) {
	for typ, want := range map[reflect.Type]string{
		reflect.TypeFor[Wrap[string]]():             "wrap_strings",
		reflect.TypeFor[Wrap[Wrap[int]]]():          "wrap_wrap_ints",
		reflect.TypeFor[Wrap[*TestRow]]():           "wrap_test_rows",
		reflect.TypeFor[Wrap[[]byte]]():             "wrap_uint8s",
		reflect.TypeFor[Pair[string, TestRow]]():    "pair_string_test_rows",
		reflect.TypeFor[Wrap[map[string]TestRow]](): "wrap_string_test_rows",
	} {
		if got := TableName(ModelName(typ)); got != want {
			t.Errorf("table of %s = %q, want %q", typ, got, want)
		}
	}

	if got := ModelName(reflect.TypeFor[TestRow]()); got != "TestRow" {
		t.Errorf("ModelName(TestRow) = %q", got)
	}
}

// TestRow is a plain type to instantiate generics with.
type TestRow struct{ ID int64 }

func TestTagKeepsExpressionsWhole(t *testing.T) {
	type Row struct {
		Status string `ant:"default='a,b',immutable"`
		Score  int    `ant:"default=coalesce(1, 2),column=points"`
	}

	m := Of[Row]()

	status, score := m.Fields[0], m.Fields[1]
	if !status.Default || !status.Immutable || status.Storage.Default != "'a,b'" {
		t.Errorf("status = %+v", status)
	}

	if score.Storage.Default != "coalesce(1, 2)" || score.Column != "points" {
		t.Errorf("score = %+v", score)
	}
}

func TestEmbeddedFieldMustBeStructValue(t *testing.T) {
	type address struct{ City string }

	cases := []struct{ name string }{
		{"Pointer"}, {"Scalar"}, {"Nested.Address"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var model *Model

			switch tc.name {
			case "Pointer":
				model = Of[struct {
					Pointer *address `ant:"embedded,prefix=addr_"`
				}]()
			case "Scalar":
				model = Of[struct {
					Scalar string `ant:"embedded"`
				}]()
			default:
				model = Of[struct {
					Nested struct {
						Address *address `ant:"embedded"`
					} `ant:"embedded"`
				}]()
			}

			err := model.Err()
			if err == nil || !strings.Contains(err.Error(), tc.name) {
				t.Fatalf("got %v, want field %s in error", err, tc.name)
			}

			called := false

			model.Configure(func() error {
				called = true

				return nil
			})

			if called || model.Err() != err {
				t.Fatal("configuration replaced invalid embedded-field error")
			}
		})
	}
}

// A time key is one instant, to the microsecond, whatever its zone or monotonic
// reading, alone or in a composite key.
func TestTimeKeyIsAnInstant(t *testing.T) {
	type reading struct {
		Device int64
		At     time.Time
	}

	m := Of[reading]()
	m.SetKey(m.Fields[0], m.Fields[1])

	now := time.Now()
	a := reading{Device: 1, At: now}

	b := reading{
		Device: 1,
		At:     now.Round(0).In(time.FixedZone("x", 3600)).Truncate(time.Microsecond),
	}

	ka, _ := m.KeyOf(unsafe.Pointer(&a))
	kb, _ := m.KeyOf(unsafe.Pointer(&b))

	if ka != kb {
		t.Errorf("composite keys differ: %v and %v", ka, kb)
	}

	single, _ := m.Fields[1].Key(unsafe.Pointer(&a))
	if single != now.UTC().Truncate(time.Microsecond) {
		t.Errorf("time key = %#v", single)
	}
}

type lines []line

type line struct{ Qty int }

func (lines) Value() (driver.Value, error) { return "[]", nil }

func (*lines) Scan(any) error { return nil }

// A slice of structs that converts itself is one column, not a relation.
func TestValuerSliceIsAColumn(t *testing.T) {
	type order struct {
		ID    int64
		Lines lines
	}

	m := Of[order]()
	if len(m.Relations) != 0 || m.Column("lines") == nil {
		t.Errorf("relations %v, columns %v", m.Relations, m.Fields)
	}
}

type listed struct {
	ID       int64
	Name     string
	Total    int    `ant:"computed"`
	Password string `ant:"writeonly"`
	Serial   int    `ant:"readonly"`
	Code     string `ant:"immutable"`
	Stamp    int    `ant:"token"`
	Bio      *string
	Tags     []string
}

func shorts(fields []*Field) []string {
	out := make([]string, len(fields))

	for i, f := range fields {
		out[i] = f.Short
	}

	return out
}

// The lists follow the fields while a model is still being configured, and are
// built once, and shared, from then on.
func TestFieldListsAreBuiltOnceConfigured(t *testing.T) {
	m := Of[listed]()

	if got := shorts(m.Stored()); !slices.Contains(got, "Name") {
		t.Fatalf("stored = %v", got)
	}

	// A change made by configuration shows at once.
	name := m.field("Name")
	name.Computed = true

	if got := shorts(m.Stored()); slices.Contains(got, "Name") {
		t.Errorf("stored = %v after Name became computed", got)
	}

	name.Computed = false

	m.Configure(func() error { return nil })

	want := map[string][]string{
		"stored":    {"ID", "Name", "Serial", "Code", "Stamp", "Bio", "Tags"},
		"writable":  {"ID", "Name", "Password", "Code", "Stamp", "Bio", "Tags"},
		"updatable": {"Name", "Password", "Stamp", "Bio", "Tags"},
		"tokens":    {"Stamp"},
		"shared":    {"Bio", "Tags"},
	}

	lists := map[string]func() []*Field{
		"stored":    m.Stored,
		"writable":  m.Writable,
		"updatable": m.Updatable,
		"tokens":    m.Tokens,
		"shared":    m.Shared,
	}

	for name, list := range lists {
		got := list()
		if !slices.Equal(shorts(got), want[name]) {
			t.Errorf("%s = %v, want %v", name, shorts(got), want[name])
		}

		// The same list every time, with no room for an append to write into it.
		if again := list(); &again[0] != &got[0] {
			t.Errorf("%s was built again", name)
		}

		if cap(got) != len(got) {
			t.Errorf("%s has room for %d more fields", name, cap(got)-len(got))
		}

		_ = append(got, nil)

		if !slices.Equal(shorts(list()), want[name]) {
			t.Errorf("%s changed when it was appended to", name)
		}
	}

	selection := m.Selection()
	if len(selection) != len(want["stored"]) {
		t.Fatalf("selection has %d columns", len(selection))
	}

	for i, f := range m.Stored() {
		if selection[i].Value != m.Col(f) || selection[i].Alias != "" {
			t.Errorf("selection[%d] = %+v", i, selection[i])
		}
	}

	if self := m.Self(); len(self) != 1 || self[0] != m || cap(self) != 1 {
		t.Errorf("self = %v", self)
	}
}

type keyed struct {
	I64   int64
	I     int
	I32   int32
	U     uint
	U32   uint32
	U64   uint64
	S     string
	PI64  *int64
	PI    *int
	PS    *string
	NI64  *int64
	NS    *string
	Named namedInt
	At    time.Time
	Null  sql.NullInt64
}

type namedInt int64

// A key read with no reflection is the key reflection reads.
func TestKeyReadersMatchReflection(t *testing.T) {
	m := Of[keyed]()

	v := &keyed{
		I64:   -7,
		I:     70_000,
		I32:   12,
		U:     9,
		U32:   10,
		U64:   11,
		S:     "k",
		PI64:  new(int64(300)),
		PI:    new(5),
		PS:    new("p"),
		Named: 44,
		At:    time.Date(2026, 1, 2, 3, 4, 5, 6789, time.FixedZone("x", 3600)),
		Null:  sql.NullInt64{Int64: 3, Valid: true},
	}

	fast := 0

	for _, f := range m.Fields {
		got, ok := f.Key(unsafe.Pointer(v))
		want, wantOK := keyOf(f.Value(unsafe.Pointer(v)), false)

		if ok != wantOK || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: key = %#v, %v, want %#v, %v", f.Short, got, ok, want, wantOK)
		}

		if f.key != nil {
			fast++
		}
	}

	if fast != 12 {
		t.Errorf("%d fields are read with no reflection, want 12", fast)
	}

	// Types with methods of their own, or a meaning of their own, are left to
	// reflection.
	for _, short := range []string{"Named", "At", "Null"} {
		if m.field(short).key != nil {
			t.Errorf("%s is read with no reflection", short)
		}
	}
}

func TestIndirect(t *testing.T) {
	cases := []struct {
		v    any
		want bool
	}{
		{1, false},
		{"s", false},
		{time.Time{}, false},
		{new(1), true},
		{[]byte{}, true},
		{map[string]int{}, true},
		{[2]int{}, false},
		{[2]*int{}, true},
		{struct{ A int }{}, false},
		{struct{ A []int }{}, true},
		{struct{ a []int }{}, false},
	}

	for _, c := range cases {
		if got := Indirect(reflect.TypeOf(c.v)); got != c.want {
			t.Errorf("Indirect(%T) = %v", c.v, got)
		}
	}
}

// TestProbesDoNotOverlap guards the invariant a binary-search lookup relies on:
// the address ranges probes occupy are disjoint, so the range covering an
// address is the only candidate and Resolve can stop at the first one whose
// base is at or below it.
func TestProbesDoNotOverlap(t *testing.T) {
	// Register a few models so more than one probe is present.
	Probe[user]()
	Probe[post]()

	probes := loadProbes()
	for i, a := range probes {
		// The cached end a lookup checks against must match the range the model
		// occupies, or a probe could hold an address it does not own.
		if want := a.base + a.model.Type.Size(); a.end != want {
			t.Errorf("probe %d (%s) end %#x, want %#x", i, a.model.Type, a.end, want)
		}

		for j, b := range probes {
			if i == j {
				continue
			}

			if a.base < b.end && b.base < a.end {
				t.Errorf(
					"probes %d (%s, %#x+%#x) and %d (%s, %#x+%#x) overlap",
					i,
					a.model.Type,
					a.base,
					a.end-a.base,
					j,
					b.model.Type,
					b.base,
					b.end-b.base,
				)
			}
		}
	}
}

// BenchmarkResolve measures a field lookup as more models register, the cost
// the binary search replaces a linear scan of.
func BenchmarkResolve(b *testing.B) {
	u := Probe[user]()

	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		Resolve(&u.Name)
	}
}
