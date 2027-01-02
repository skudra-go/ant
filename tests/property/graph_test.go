package property

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// The models of a graph with every way to refer to another row: a tree in one table,
// whose nodes are moved through a slice, a pointer or a key, a row referred to by a
// pointer, a row of a parent's own, one whose key is its parent's, and rows whose key
// holds that of their parent.
type (
	Folder struct {
		ID       int64
		Code     string `ant:"unique"`
		Name     string
		ParentID *int64
		KeeperID *int64
		Parent   *Folder
		Children []Folder
		Keeper   *Keeper
		Cover    *Cover
		Seal     *Seal
		Pages    []Page
	}

	Keeper struct {
		ID   int64
		Code string `ant:"unique"`
		Name string
	}

	Cover struct {
		ID       int64
		FolderID int64
		Code     string `ant:"unique"`
		Art      string
	}

	Seal struct {
		FolderID int64
		Text     string
		Folder   *Folder
	}

	Page struct {
		FolderID int64
		Number   int
		Body     string
	}

	GraphDB struct {
		ant.Context
		Folders ant.Table[Folder]
		Keepers ant.Table[Keeper]
		Covers  ant.Table[Cover]
		Seals   ant.Table[Seal]
		Pages   ant.Table[Page]
	}
)

func (Folder) Configure(b *ant.ModelBuilder[Folder]) {
	b.HasMany(&Folders.Children).ForeignKey(&Folders.ParentID)
	b.BelongsTo(&Folders.Parent).ForeignKey(&Folders.ParentID)
	b.HasOne(&Folders.Cover).ForeignKey(&Covers.FolderID).OnDelete(ant.Cascade)
	b.HasOne(&Folders.Seal).ForeignKey(&Seals.FolderID).OnDelete(ant.Cascade)
	b.HasMany(&Folders.Pages).ForeignKey(&Pages.FolderID).OnDelete(ant.Cascade)
}

func (Seal) Configure(b *ant.ModelBuilder[Seal]) {
	b.Key(&Seals.FolderID)
}

func (Page) Configure(b *ant.ModelBuilder[Page]) {
	b.CompositeKey(ant.F(&Pages.FolderID), ant.F(&Pages.Number))
}

var (
	Folders = ant.Fields[Folder]()
	Keepers = ant.Fields[Keeper]()
	Covers  = ant.Fields[Cover]()
	Seals   = ant.Fields[Seal]()
	Pages   = ant.Fields[Page]()
)

// graph is what the tables hold, by code.
type graph struct {
	folders map[string]folderRow
	keepers map[string]string
	covers  map[string]coverRow
	seals   map[string]string // by their folder
	pages   map[pageKey]string
}

type (
	folderRow struct{ name, parent, keeper string }
	coverRow  struct{ folder, art string }
	pageKey   struct {
		folder string
		number int
	}
)

func emptyGraph() graph {
	return graph{
		map[string]folderRow{},
		map[string]string{},
		map[string]coverRow{},
		map[string]string{},
		map[pageKey]string{},
	}
}

func (g graph) clone() graph {
	return graph{
		maps.Clone(g.folders),
		maps.Clone(g.keepers),
		maps.Clone(g.covers),
		maps.Clone(g.seals),
		maps.Clone(g.pages),
	}
}

func (g graph) String() string {
	var out []string

	for code, f := range g.folders {
		out = append(
			out,
			fmt.Sprintf("%s in %q kept by %q name=%s", code, f.parent, f.keeper, f.name),
		)
	}

	for code, name := range g.keepers {
		out = append(out, fmt.Sprintf("%s name=%s", code, name))
	}

	for code, c := range g.covers {
		out = append(out, fmt.Sprintf("%s of %s art=%s", code, c.folder, c.art))
	}

	for folder, text := range g.seals {
		out = append(out, fmt.Sprintf("seal of %s text=%s", folder, text))
	}

	for key, body := range g.pages {
		out = append(out, fmt.Sprintf("page %d of %s body=%s", key.number, key.folder, body))
	}

	slices.Sort(out)

	return strings.Join(out, "\n")
}

// within reports whether folder is top or somewhere below it.
func (g graph) within(folder, top string) bool {
	for ; folder != ""; folder = g.folders[folder].parent {
		if folder == top {
			return true
		}
	}

	return false
}

// below returns the codes of top and of all folders below it, sorted.
func (g graph) below(top string) []string {
	var out []string

	for code := range g.folders {
		if g.within(code, top) {
			out = append(out, code)
		}
	}

	slices.Sort(out)

	return out
}

// drop takes folders out, with their covers, seals and pages.
func (g graph) drop(folders []string) {
	for _, code := range folders {
		delete(g.folders, code)
		delete(g.seals, code)
	}

	maps.DeleteFunc(g.covers, func(_ string, c coverRow) bool {
		return slices.Contains(folders, c.folder)
	})

	maps.DeleteFunc(g.pages, func(k pageKey, _ string) bool {
		return slices.Contains(folders, k.folder)
	})
}

// same reports whether both hold the same of a folder.
func (g graph) same(other graph, folder string) bool {
	one, two := emptyGraph(), emptyGraph()

	for _, pair := range []struct{ from, to graph }{{g, one}, {other, two}} {
		if f, ok := pair.from.folders[folder]; ok {
			pair.to.folders[folder] = f
		}

		for code, c := range pair.from.covers {
			if c.folder == folder {
				pair.to.covers[code] = c
			}
		}

		if text, ok := pair.from.seals[folder]; ok {
			pair.to.seals[folder] = text
		}

		for key, body := range pair.from.pages {
			if key.folder == folder {
				pair.to.pages[key] = body
			}
		}
	}

	return one.String() == two.String()
}

// move is what a step of the graph does.
type move string

const (
	addTree      move = "addTree"      // a new root with folders in it
	addInside    move = "addInside"    // a folder into the slice of folder A
	addByPointer move = "addByPointer" // a folder whose Parent is folder A
	addByKey     move = "addByKey"     // a folder whose ParentID is that of folder A
	rename       move = "rename"       // folder A
	moveInside   move = "moveInside"   // folder A into the slice of folder B
	moveByPtr    move = "moveByPtr"    // folder A below folder B, by its Parent
	moveByKey    move = "moveByKey"    // folder A below folder B, by its ParentID
	moveByBoth   move = "moveByBoth"   // the same, and the pointer is cleared
	moveOut      move = "moveOut"      // folder A becomes a root
	removeTree   move = "removeTree"   // folder A and what is below it
	newKeeper    move = "newKeeper"    // of folder A
	setKeeper    move = "setKeeper"    // of folder A to keeper B, by pointer
	keyKeeper    move = "keyKeeper"    // of folder A to keeper B, by key
	noKeeper     move = "noKeeper"     // of folder A
	editKeeper   move = "editKeeper"   // keeper A
	newCover     move = "newCover"     // of folder A, in place of the one it has
	editCover    move = "editCover"    // of folder A
	givenCover   move = "givenCover"   // of folder A, by a new struct with its key
	moveCover    move = "moveCover"    // from folder A to folder B
	noCover      move = "noCover"      // of folder A
	newSeal      move = "newSeal"      // of folder A, in place of the one it has
	sealByPtr    move = "sealByPtr"    // of folder A, by the seal's Folder
	editSeal     move = "editSeal"     // of folder A
	givenSeal    move = "givenSeal"    // of folder A, by a new struct with its key
	moveSeal     move = "moveSeal"     // from folder A to folder B
	noSeal       move = "noSeal"       // of folder A
	addPage      move = "addPage"      // to folder A
	editPage     move = "editPage"     // B of folder A
	removePage   move = "removePage"   // B of folder A
	replacePage  move = "replacePage"  // B of folder A by a new one with its number
	givenPages   move = "givenPages"   // all of folder A by new ones, as decoded from a body
	saveGraph    move = "save"
	breakSave    move = "break"    // a save whose statement A fails, and a save
	loadFlat     move = "loadFlat" // a new session with each folder on its own
	loadTree     move = "loadTree" // a new session with the folders in their parents
	inTx         move = "inTx"     // the next A steps in a transaction
)

type graphStep struct {
	Do   move
	A, B int
}

func (s graphStep) String() string { return fmt.Sprintf("{%s, %d, %d}", s.Do, s.A, s.B) }

var graphMoves = []move{
	addTree,
	addTree,
	addInside,
	addInside,
	addByPointer,
	addByKey,
	rename,
	rename,
	moveInside,
	moveInside,
	moveInside,
	moveByPtr,
	moveByPtr,
	moveByKey,
	moveByBoth,
	moveOut,
	moveOut,
	removeTree,
	newKeeper,
	setKeeper,
	setKeeper,
	keyKeeper,
	noKeeper,
	editKeeper,
	newCover,
	newCover,
	editCover,
	givenCover,
	givenCover,
	moveCover,
	noCover,
	newSeal,
	newSeal,
	sealByPtr,
	editSeal,
	givenSeal,
	moveSeal,
	noSeal,
	addPage,
	addPage,
	editPage,
	removePage,
	replacePage,
	givenPages,
	givenPages,
	saveGraph,
	saveGraph,
	saveGraph,
	saveGraph,
	saveGraph,
	breakSave,
	breakSave,
	loadFlat,
	loadTree,
	inTx,
}

func randomGraph(r *rand.Rand, n int) []graphStep {
	out := make([]graphStep, n)

	for i := range out {
		out[i] = graphStep{graphMoves[r.IntN(len(graphMoves))], r.IntN(12), r.IntN(12)}
	}

	return out
}

// gardener changes a graph, and keeps beside it what the tables should hold: stored now,
// and wanted after the next save.
type gardener struct {
	ctx     context.Context
	root    *GraphDB
	db      *GraphDB
	count   *counter
	roots   []*Folder // the folders held on their own; the others are in their slices
	keepers []*Keeper
	stored  graph
	wanted  graph
	made    int
	cuts    int

	// alone holds the folders whose Children were not loaded, so that one taken out of
	// them is not known to be gone, and copies those that are a second instance of a
	// row, whose relations nothing is known of.
	alone, copies map[string]bool
	// moving holds the copies that are not saved yet. The session doesn't know them, and
	// refuses values that differ from their rows'.
	moving map[string]bool
}

// held is a folder in memory, with the folder whose slice it is in, or nil.
type held struct {
	*Folder
	in *Folder
	at int
}

func (g *gardener) held() []held {
	var out []held

	var walk func(f *Folder)

	walk = func(f *Folder) {
		for i := range f.Children {
			out = append(out, held{&f.Children[i], f, i})
			walk(&f.Children[i])
		}
	}

	for i, f := range g.roots {
		out = append(out, held{f, nil, i})
		walk(f)
	}

	return out
}

func (g *gardener) code(kind string) string {
	g.made++

	return fmt.Sprintf("%s%d", kind, g.made)
}

func (g *gardener) folder(parent string) Folder {
	f := Folder{Code: g.code("folder"), Name: "new"}
	g.wanted.folders[f.Code] = folderRow{name: f.Name, parent: parent}

	return f
}

func (g *gardener) cover(folder string) *Cover {
	c := &Cover{Code: g.code("cover"), Art: "new"}
	g.wanted.covers[c.Code] = coverRow{folder, c.Art}

	return c
}

func (g *gardener) seal(folder string) *Seal {
	s := &Seal{Text: g.code("text")}
	g.wanted.seals[folder] = s.Text

	return s
}

func (g *gardener) keeper() *Keeper {
	k := &Keeper{Code: g.code("keeper"), Name: "new"}
	g.wanted.keepers[k.Code] = k.Name
	g.keepers = append(g.keepers, k)

	return k
}

// page gives a folder a page with the lowest number it doesn't have.
func (g *gardener) page(f *Folder) {
	n := 1

	for slices.ContainsFunc(f.Pages, func(p Page) bool { return p.Number == n }) {
		n++
	}

	p := Page{Number: n, Body: g.code("body")}
	f.Pages = append(f.Pages, p)
	g.wanted.pages[pageKey{f.Code, n}] = p.Body
}

func (g *gardener) isStored(folder string) bool {
	_, ok := g.stored.folders[folder]

	return ok
}

// clean reports whether nothing at or below folder is waiting to be saved.
func (g *gardener) clean(folder string) bool {
	below := g.wanted.below(folder)

	if !slices.Equal(below, g.stored.below(folder)) {
		return false
	}

	for _, code := range below {
		if !g.wanted.same(g.stored, code) {
			return false
		}
	}

	return true
}

// tree makes a folder with folders, pages, a cover, a seal and a keeper in it, by the
// bits of n.
func (g *gardener) tree(parent string, n, depth int) Folder {
	f := g.folder(parent)

	if n&1 != 0 {
		f.Cover = g.cover(f.Code)
	}

	if n&2 != 0 {
		g.page(&f)
		g.page(&f)
	}

	if n&8 != 0 {
		f.Seal = g.seal(f.Code)
	}

	if n&4 != 0 {
		f.Keeper = g.keeper()
		row := g.wanted.folders[f.Code]
		row.keeper = f.Keeper.Code
		g.wanted.folders[f.Code] = row
	}

	if depth > 0 {
		for i := range 1 + n%2 {
			f.Children = append(f.Children, g.tree(f.Code, n>>(i+1), depth-1))
		}
	}

	return f
}

func (g *gardener) setParent(folder, parent string) {
	row := g.wanted.folders[folder]
	row.parent = parent
	g.wanted.folders[folder] = row
}

// forgetKeepers drops the keepers that were never saved and that no folder refers to
// any more: nothing tells a save of them.
func (g *gardener) forgetKeepers() {
	for code := range g.wanted.keepers {
		if g.stored.keepers[code] != "" {
			continue
		}

		held := false

		for _, f := range g.wanted.folders {
			held = held || f.keeper == code
		}

		if !held {
			delete(g.wanted.keepers, code)

			g.keepers = slices.DeleteFunc(g.keepers, func(k *Keeper) bool { return k.Code == code })
		}
	}
}

func (g *gardener) setKeeper(folder, keeper string) {
	row := g.wanted.folders[folder]
	row.keeper = keeper
	g.wanted.folders[folder] = row
}

// without returns s with no element at i: moved together in its memory, which clears the
// last place, or every other time in new memory, which leaves the old as it was.
func without[E any](g *gardener, s []E, i int) []E {
	g.cuts++

	if g.cuts%2 == 0 {
		return slices.Delete(s, i, i+1)
	}

	return slices.Concat(s[:i], s[i+1:])
}

// take takes a folder out of where it is held.
func (g *gardener) take(h held) {
	if h.in != nil {
		h.in.Children = without(g, h.in.Children, h.at)
	} else {
		g.roots = slices.Delete(g.roots, h.at, h.at+1)
	}
}

func (g *gardener) step(s graphStep) error {
	switch s.Do {
	case saveGraph:
		return g.save()
	case breakSave:
		return g.breakSave(s.A)
	case loadFlat, loadTree:
		return g.load(s.Do)
	case addTree:
		f := g.tree("", s.A, s.B%3)
		g.roots = append(g.roots, &f)

		return ant.Add(g.ctx, g.db, &f)
	case editKeeper:
		if len(g.keepers) > 0 {
			k := g.keepers[s.A%len(g.keepers)]
			k.Name = g.code("edit")

			if _, ok := g.wanted.keepers[k.Code]; ok {
				g.wanted.keepers[k.Code] = k.Name
			}
		}

		return nil
	}

	all := g.held()
	if len(all) == 0 {
		return nil
	}

	f, other := all[s.A%len(all)], all[s.B%len(all)]
	if g.moving[f.Code] {
		return nil
	}

	switch s.Do {
	case addInside:
		f.Children = append(f.Children, g.folder(f.Code))
	case addByPointer:
		if f.in != nil && !g.isStored(f.Code) {
			return nil
		}

		child := g.folder(f.Code)
		child.Parent = pointer(f)
		g.roots = append(g.roots, &child)

		return ant.Add(g.ctx, g.db, &child)
	case addByKey:
		if !g.isStored(f.Code) {
			return nil
		}

		child := g.folder(f.Code)
		child.ParentID = new(f.ID)
		g.roots = append(g.roots, &child)

		return ant.Add(g.ctx, g.db, &child)
	case rename:
		f.Name = g.code("edit")
		row := g.wanted.folders[f.Code]
		row.name = f.Name
		g.wanted.folders[f.Code] = row
	case moveInside, moveByPtr, moveByKey, moveByBoth:
		g.moveFolder(s.Do, f, other)
	case moveOut:
		g.moveOut(f)
	case removeTree:
		err := g.remove(f, s.B)
		g.forgetKeepers()

		return err
	case newKeeper, setKeeper, keyKeeper, noKeeper:
		g.changeKeeper(s, f.Folder)
		g.forgetKeepers()
	case newCover, editCover, givenCover, moveCover, noCover:
		g.changeCover(s.Do, f.Folder, other.Folder)
	case newSeal, givenSeal, sealByPtr, editSeal, moveSeal, noSeal:
		return g.changeSeal(s.Do, f, other.Folder)
	case addPage, editPage, removePage, replacePage, givenPages:
		g.changePage(s, f.Folder)
	}

	return nil
}

func (g *gardener) moveFolder(do move, f, to held) {
	if g.wanted.within(to.Code, f.Code) || g.wanted.folders[f.Code].parent == to.Code {
		return
	}

	switch {
	case do == moveInside && f.in != nil:
		// The key and the pointer of the copy are of the old parent.
		moved := *f.Folder
		code, into := f.Code, to.Code
		g.take(f)

		// Taking it out can move the folder it goes to.
		for _, h := range g.held() {
			if h.Code == into {
				h.Children = append(h.Children, moved)

				g.setParent(code, into)

				return
			}
		}

		panic("the folder to move into is gone")
	case do == moveInside:
		// A copy of an entity the session holds on its own, which has nothing to save.
		if !g.clean(f.Code) || len(f.Children) > 0 {
			return
		}

		moved := *f.Folder
		g.take(f)

		to.Children = append(to.Children, moved)
		g.alone[moved.Code], g.copies[moved.Code], g.moving[moved.Code] = true, true, true
		g.setParent(moved.Code, to.Code)
	case f.in != nil, do == moveByPtr && to.in != nil && !g.isStored(to.Code):
		return // in a slice, which says whose it is
	case do == moveByPtr:
		// The pointer it had all along says nothing new.
		if f.Parent == nil || f.Parent.Code != to.Code {
			f.Parent = pointer(to)
			g.setParent(f.Code, to.Code)
		}
	case f.Parent != nil && f.Parent.Code != g.stored.folders[f.Code].parent:
		// A pointer that was set too, to another folder, would have the say.
	case f.Parent == nil && g.stored.folders[f.Code].parent == to.Code:
		// The key it had with the pointer cleared since is a folder taken out.
	case g.isStored(to.Code):
		f.ParentID = new(to.ID)

		if do == moveByBoth {
			f.Parent = nil
		}

		g.setParent(f.Code, to.Code)
	}
}

// pointer returns what to point to a folder with. An element of a slice can move, and
// a pointer to it then points to another folder, or to nothing, so one in a slice is
// referred to by its key.
func pointer(f held) *Folder {
	if f.in == nil {
		return f.Folder
	}

	return &Folder{ID: f.ID, Code: f.Code}
}

func (g *gardener) moveOut(f held) {
	if g.wanted.folders[f.Code].parent == "" {
		return
	}

	switch {
	case f.in != nil:
		// What is taken out of the slice is out of sight, with its edits.
		if !g.clean(f.Code) || g.alone[f.in.Code] {
			return
		}

		g.setParent(f.Code, "")
		g.take(f)
	case f.Parent != nil && f.Parent.Code == g.stored.folders[f.Code].parent &&
		f.Parent.Code == g.wanted.folders[f.Code].parent:
		f.Parent = nil
		g.setParent(f.Code, "")
	case g.wanted.folders[f.Code] == g.stored.folders[f.Code]:
		f.ParentID = nil
		g.setParent(f.Code, "")
	}
}

func (g *gardener) remove(f held, n int) error {
	below := g.wanted.below(f.Code)

	// Each folder below it has to be in memory to be removed, and stored.
	var found []held

	for _, h := range g.held() {
		if slices.Contains(below, h.Code) {
			// The session still has the struct a copy was made of, which outlives the row
			// if the copy is removed, and is looked at by every later save.
			if !g.isStored(h.Code) || g.copies[h.Code] {
				return nil
			}

			// A seal added by its pointer waits to be saved with a folder that would go.
			if h.Seal == nil && g.wanted.seals[h.Code] != g.stored.seals[h.Code] &&
				g.wanted.seals[h.Code] != "" {
				return nil
			}

			found = append(found, h)
		}
	}

	if len(found) != len(below) || !slices.Equal(below, g.stored.below(f.Code)) {
		return nil
	}

	// In any order: the save puts them right.
	for i := range found {
		if err := ant.Remove(g.ctx, g.db, found[(i+n)%len(found)].Folder); err != nil {
			return err
		}
	}

	g.wanted.drop(below)

	// Those held on their own go from the last on, so that the places before stay.
	slices.Reverse(found)

	for _, h := range found {
		if h.in == nil {
			g.take(h)
		}
	}

	if f.in != nil {
		g.take(f)
	}

	return nil
}

func (g *gardener) changeKeeper(s graphStep, f *Folder) {
	if s.Do == newKeeper {
		f.Keeper = g.keeper()
		g.setKeeper(f.Code, f.Keeper.Code)

		return
	}

	if s.Do == noKeeper {
		if stored := g.stored.folders[f.Code].keeper; f.Keeper != nil && f.Keeper.Code == stored {
			f.Keeper = nil

			// A new key set beside the pointer before it was emptied stays.
			if g.wanted.folders[f.Code].keeper == stored {
				g.setKeeper(f.Code, "")
			}
		}

		return
	}

	if len(g.keepers) == 0 {
		return
	}

	k := g.keepers[s.B%len(g.keepers)]

	switch {
	case s.Do == setKeeper:
		if f.Keeper != k {
			f.Keeper = k
			g.setKeeper(f.Code, k.Code)
		}
	case g.stored.keepers[k.Code] != "" && g.wanted.folders[f.Code] == g.stored.folders[f.Code]:
		f.KeeperID = new(k.ID)
		g.setKeeper(f.Code, k.Code)
	}
}

func (g *gardener) changeCover(do move, f, to *Folder) {
	switch {
	case g.copies[f.Code] && do != editCover, do == moveCover && g.copies[to.Code]:
		return
	case do == newCover:
		if f.Cover != nil {
			delete(g.wanted.covers, f.Cover.Code)
		}

		f.Cover = g.cover(f.Code)
	case f.Cover == nil:
		return
	case do == editCover:
		f.Cover.Art = g.code("edit")
		g.wanted.covers[f.Cover.Code] = coverRow{f.Code, f.Cover.Art}
	case do == givenCover:
		// Only a cover the save knows of here can be taken for the same row.
		if g.stored.covers[f.Cover.Code].folder != f.Code {
			return
		}

		f.Cover = &Cover{ID: f.Cover.ID, Code: f.Cover.Code, Art: g.code("body")}
		g.wanted.covers[f.Cover.Code] = coverRow{f.Code, f.Cover.Art}
	case do == noCover:
		delete(g.wanted.covers, f.Cover.Code)
		f.Cover = nil
	case do == moveCover && f != to:
		if to.Cover != nil {
			delete(g.wanted.covers, to.Cover.Code)
		}

		to.Cover, f.Cover = f.Cover, nil
		g.wanted.covers[to.Cover.Code] = coverRow{to.Code, to.Cover.Art}
	}
}

func (g *gardener) changeSeal(do move, f held, to *Folder) error {
	if g.copies[f.Code] && do != editSeal || do == moveSeal && g.copies[to.Code] {
		return nil
	}

	_, sealed := g.wanted.seals[f.Code]

	switch {
	case sealed && f.Seal == nil:
		// It was added by its pointer, and the folder doesn't know of it.
	case do == newSeal:
		f.Seal = g.seal(f.Code)
	case do == givenSeal:
		f.Seal = g.seal(f.Code)
		f.Seal.FolderID = f.ID
	case do == sealByPtr:
		if sealed || g.stored.seals[f.Code] != "" || f.in != nil && !g.isStored(f.Code) {
			return nil
		}

		s := g.seal(f.Code)
		s.Folder = pointer(f)

		return ant.Add(g.ctx, g.db, s)
	case f.Seal == nil:
	case do == editSeal:
		f.Seal.Text = g.code("edit")
		g.wanted.seals[f.Code] = f.Seal.Text
	case do == noSeal:
		delete(g.wanted.seals, f.Code)
		f.Seal = nil
	case do == moveSeal && f.Folder != to:
		if _, sealed := g.wanted.seals[to.Code]; sealed && to.Seal == nil {
			return nil
		}

		// Its key is the folder's, and the key of a stored row can't change.
		to.Seal, f.Seal = &Seal{Text: f.Seal.Text}, nil
		delete(g.wanted.seals, f.Code)
		g.wanted.seals[to.Code] = to.Seal.Text
	}

	return nil
}

func (g *gardener) changePage(s graphStep, f *Folder) {
	if g.copies[f.Code] && s.Do != editPage {
		return
	}

	if s.Do == addPage {
		g.page(f)

		return
	}

	if len(f.Pages) == 0 {
		return
	}

	i := s.B % len(f.Pages)
	key := pageKey{f.Code, f.Pages[i].Number}

	switch s.Do {
	case editPage:
		f.Pages[i].Body = g.code("edit")
		g.wanted.pages[key] = f.Pages[i].Body
	case givenPages:
		pages := make([]Page, len(f.Pages))

		for j, p := range f.Pages {
			pages[j] = Page{Number: p.Number, Body: p.Body}
		}

		pages[i].Body = g.code("body")
		g.wanted.pages[key] = pages[i].Body
		f.Pages = pages
	case removePage:
		f.Pages = without(g, f.Pages, i)
		delete(g.wanted.pages, key)
	case replacePage:
		f.Pages = without(g, f.Pages, i)
		f.Pages = append(f.Pages, Page{Number: key.number, Body: g.code("body")})
		g.wanted.pages[key] = f.Pages[len(f.Pages)-1].Body
	}
}

// save saves, checks the keys in memory, and saves again, which must send nothing.
func (g *gardener) save() error {
	if err := g.db.SaveChanges(g.ctx); err != nil {
		return err
	}

	g.stored = g.wanted.clone()
	clear(g.moving)

	if err := g.keys(); err != nil {
		return err
	}

	g.count.on, g.count.sent = true, nil
	err := g.db.SaveChanges(g.ctx)
	g.count.on = false

	if err == nil && len(g.count.sent) > 0 {
		err = fmt.Errorf("a save with nothing to write sent %q", g.count.sent)
	}

	return err
}

// keys checks that each folder in memory refers to the rows its row refers to.
func (g *gardener) keys() error {
	ids := map[int64]string{}

	for _, h := range g.held() {
		ids[h.ID] = h.Code
	}

	keepers := map[int64]string{}

	for _, k := range g.keepers {
		keepers[k.ID] = k.Code
	}

	for _, h := range g.held() {
		row := g.stored.folders[h.Code]

		var parent, keeper string

		if h.ParentID != nil {
			parent = ids[*h.ParentID]
		}

		if h.KeeperID != nil {
			keeper = keepers[*h.KeeperID]
		}

		switch {
		case (h.ParentID != nil) != (row.parent != "") || parent != "" && parent != row.parent:
			return fmt.Errorf("%s says it is in %q and is in %q", h.Code, parent, row.parent)
		case keeper != row.keeper:
			return fmt.Errorf("%s says it is kept by %q, not by %q", h.Code, keeper, row.keeper)
		case h.Cover != nil && h.Cover.FolderID != h.ID:
			return fmt.Errorf("%s has a cover of folder %d", h.Code, h.Cover.FolderID)
		case h.Seal != nil && h.Seal.FolderID != h.ID:
			return fmt.Errorf("%s has a seal of folder %d", h.Code, h.Seal.FolderID)
		}

		for _, p := range h.Pages {
			if p.FolderID != h.ID {
				return fmt.Errorf("%s has a page of folder %d", h.Code, p.FolderID)
			}
		}
	}

	return nil
}

// breakSave makes a save fail at one of its statements, and saves again.
func (g *gardener) breakSave(at int) error {
	g.count.breaker = breaker{left: at + 1}
	err := g.db.SaveChanges(g.ctx)
	broke := g.count.broke
	g.count.breaker = breaker{}

	switch {
	case broke == "" && err != nil:
		return err
	case broke == "":
		g.stored = g.wanted.clone()
		clear(g.moving)
	case !errors.Is(err, errBroken):
		return fmt.Errorf(
			"a save with a failure of %q gives %w",
			broke,
			errors.Join(err, errMissing),
		)
	}

	if err := g.compare(); err != nil {
		return fmt.Errorf("after a failure of %q: %w", broke, err)
	}

	if err := g.save(); err != nil {
		return fmt.Errorf("after a failure of %q: %w", broke, err)
	}

	return nil
}

func (g *gardener) load(how move) error {
	g.db = ant.Session(g.root, ant.WithTracking(true))
	g.wanted = g.stored.clone()
	g.alone, g.copies, g.moving = map[string]bool{}, map[string]bool{}, map[string]bool{}

	var err error

	if g.keepers, err = g.db.Keepers.OrderBy(&Keepers.ID).All(g.ctx); err != nil {
		return err
	}

	whole := func(q *ant.Query[Folder]) *ant.Query[Folder] {
		return q.IncludeOne(&Folders.Keeper).
			IncludeOne(&Folders.Cover).
			IncludeOne(&Folders.Seal).
			Include(&Folders.Pages).
			OrderBy(&Folders.ID)
	}

	q := whole(g.db.Folders.Query())

	if how == loadFlat {
		g.roots, err = q.IncludeOne(&Folders.Parent).All(g.ctx)

		for _, f := range g.roots {
			g.alone[f.Code] = true
		}

		return err
	}

	// Deeper folders are not in memory, and their parents don't know of them.
	deep := func(q *ant.Query[Folder]) *ant.Query[Folder] {
		return whole(q).Include(&Folders.Children, whole)
	}

	g.roots, err = q.Where(ant.IsNull(&Folders.ParentID)).
		Include(&Folders.Children, deep).
		All(g.ctx)

	for _, root := range g.roots {
		for _, child := range root.Children {
			for _, f := range child.Children {
				g.alone[f.Code] = true
			}
		}
	}

	return err
}

func (g *gardener) compare() error {
	got := emptyGraph()

	folders, err := g.db.Folders.NoTracking().
		Include(&Folders.Pages).
		IncludeOne(&Folders.Keeper).
		IncludeOne(&Folders.Parent).
		All(g.ctx)
	if err != nil {
		return err
	}

	codes := map[int64]string{}

	for _, f := range folders {
		row := folderRow{name: f.Name}

		if f.Parent != nil {
			row.parent = f.Parent.Code
		}

		if f.Keeper != nil {
			row.keeper = f.Keeper.Code
		}

		codes[f.ID], got.folders[f.Code] = f.Code, row

		for _, p := range f.Pages {
			got.pages[pageKey{f.Code, p.Number}] = p.Body
		}
	}

	keepers, err := g.db.Keepers.NoTracking().All(g.ctx)
	if err != nil {
		return err
	}

	for _, k := range keepers {
		got.keepers[k.Code] = k.Name
	}

	covers, err := g.db.Covers.NoTracking().All(g.ctx)
	if err != nil {
		return err
	}

	for _, c := range covers {
		got.covers[c.Code] = coverRow{codes[c.FolderID], c.Art}
	}

	seals, err := g.db.Seals.NoTracking().All(g.ctx)
	if err != nil {
		return err
	}

	for _, s := range seals {
		got.seals[codes[s.FolderID]] = s.Text
	}

	if have, want := got.String(), g.stored.String(); have != want {
		return fmt.Errorf("the database holds\n%s\nand should hold\n%s", have, want)
	}

	return nil
}

func (g *gardener) run(steps []graphStep) error {
	for i := 0; i < len(steps); i++ {
		s := steps[i]

		if s.Do != inTx {
			if err := g.one(s); err != nil {
				return err
			}

			continue
		}

		// A session of its own can't be opened inside.
		body := slices.DeleteFunc(
			slices.Clone(steps[i+1:min(len(steps), i+1+s.A)]),
			func(s graphStep) bool { return s.Do == loadFlat || s.Do == loadTree || s.Do == inTx },
		)

		session := g.db

		err := session.Tx(g.ctx, func(tx *GraphDB) error {
			g.db = tx

			for _, s := range body {
				if err := g.one(s); err != nil {
					return err
				}
			}

			return nil
		})

		g.db = session

		if err != nil {
			return fmt.Errorf("in a transaction: %w", err)
		}

		i += s.A
	}

	return nil
}

func (g *gardener) one(s graphStep) error {
	if err := g.step(s); err != nil {
		return fmt.Errorf("%s: %w", s, err)
	}

	if err := g.compare(); err != nil {
		return fmt.Errorf("after %s: %w", s, err)
	}

	return nil
}

// grow runs steps on empty tables.
func grow(ctx context.Context, root *GraphDB, count *counter, steps []graphStep) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()

	for _, statement := range []string{
		"DELETE FROM pages",
		"DELETE FROM covers",
		"DELETE FROM seals",
		"UPDATE folders SET parent_id = NULL",
		"DELETE FROM folders",
		"DELETE FROM keepers",
	} {
		if _, err := root.DB().ExecContext(ctx, statement); err != nil {
			return err
		}
	}

	g := &gardener{
		ctx:    ctx,
		root:   root,
		count:  count,
		stored: emptyGraph(),
	}

	if err := g.load(loadFlat); err != nil {
		return err
	}

	return g.run(append(slices.Clone(steps), graphStep{Do: saveGraph}))
}

// A tracked graph is saved as it is in memory, however its rows refer to each other.
func TestGraphsMatchAModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		count := &counter{}

		db, err := ant.Open[GraphDB](
			t.Context(),
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(count),
		)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { db.Close() })

		if err := db.EnsureCreated(t.Context()); err != nil {
			t.Fatal(err)
		}

		for _, seed := range seeds(t, 40) {
			steps := randomGraph(rand.New(rand.NewPCG(seed, 2)), 30)

			err := grow(t.Context(), db, count, steps)
			if err == nil {
				continue
			}

			steps, err = shrink(
				steps,
				err,
				func(graphStep) [][]graphStep { return nil },
				func(steps []graphStep) error { return grow(t.Context(), db, count, steps) },
			)

			t.Fatalf("seed %d: %v\n\nsteps: %v", seed, err, steps)
		}
	})
}
