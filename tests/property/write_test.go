package property

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
)

// The models that random writes change. A ware has a column of each kind that a
// write treats in its own way, and Batches are the rows that InsertFrom and Merge
// read.
type (
	Ware struct {
		ID        int64
		SKU       string `ant:"unique"`
		Count     int64  `ant:"default=5"`
		Ready     bool   `ant:"default=true"`
		Sold      int64
		Note      *string
		Seen      *time.Time
		Data      []byte
		Rate      float64
		Version   int64 `ant:"version"`
		DeletedAt ant.DeletedAt
	}

	Batch struct {
		ID    int64
		SKU   string
		Count int64
		Sold  int64
		Rate  float64
		Note  *string
	}

	WriteDB struct {
		ant.Context
		Wares   ant.Table[Ware]
		Batches ant.Table[Batch]
	}
)

var (
	Wares   = ant.Fields[Ware]()
	Batches = ant.Fields[Batch]()
)

func (w *Ware) row() string {
	seen, data := "NULL", "NULL"

	if w.Seen != nil {
		seen = w.Seen.UTC().Format(time.RFC3339Nano)
	}

	if w.Data != nil {
		data = fmt.Sprintf("%x", w.Data)
	}

	return fmt.Sprintf(
		"%q id=%d count=%d ready=%v sold=%d note=%q seen=%s data=%s rate=%v version=%d deleted=%v",
		w.SKU,
		w.ID,
		w.Count,
		w.Ready,
		w.Sold,
		show(w.Note),
		seen,
		data,
		w.Rate,
		w.Version,
		w.DeletedAt.Valid,
	)
}

func copyWare(w *Ware) *Ware {
	out := *w
	out.Data = bytes.Clone(w.Data)

	return &out
}

// stock is what the table of wares should hold, by SKU. A row that a write just
// made has no ID yet: the database picks it, and may skip some.
type stock map[string]*Ware

func (s stock) clone() stock {
	out := make(stock, len(s))

	for sku, w := range s {
		out[sku] = copyWare(w)
	}

	return out
}

func (s stock) sorted() []*Ware {
	out := make([]*Ware, 0, len(s))

	for _, sku := range slices.Sorted(maps.Keys(s)) {
		out = append(out, s[sku])
	}

	return out
}

func (s stock) byID(id int64) *Ware {
	for _, w := range s {
		if w.ID == id {
			return w
		}
	}

	return nil
}

// writer makes random writes, and does the same to the stock.
type writer struct {
	r      *rand.Rand
	stock  stock
	copies []*Ware // rows as an earlier read or write left them
	breaks *breaker
	name   string
	log    []string
}

var errBroken = errors.New("the connection broke")

// breaker fails one statement before it is sent, BEGIN and COMMIT among them. It
// leaves rollbacks alone, since a transaction with one that failed has ended.
type breaker struct {
	left  int // statements until the one that fails, or 0 for none
	broke string
}

func (b *breaker) Before(ctx context.Context, s *ant.Statement) (context.Context, error) {
	if b.left == 0 || strings.HasPrefix(s.SQL, "ROLLBACK") {
		return ctx, nil
	}

	if b.left--; b.left == 0 {
		b.broke = s.SQL

		return ctx, errBroken
	}

	return ctx, nil
}

func (b *breaker) After(context.Context, *ant.Statement, ant.Outcome) {}

// call makes one write, sometimes with a statement that fails first. The failure must
// leave the rows and the structs given to the write as they were, so that the same
// write made again does what it would have the first time.
func (w *writer) call(ctx context.Context, db *WriteDB, write func() error, given ...*Ware) error {
	if w.r.IntN(3) > 0 {
		return write()
	}

	before := rows(given, (*Ware).row)
	*w.breaks = breaker{left: w.r.IntN(5) + 1}
	err := write()
	broke := w.breaks.broke
	*w.breaks = breaker{}

	if broke == "" {
		return err // had fewer statements
	}

	w.say("... after a failure of %q", broke)

	if !errors.Is(err, errBroken) {
		return fmt.Errorf("a statement that failed gives %w", errors.Join(err, errMissing))
	}

	if err := expect(
		"structs after a broken statement",
		rows(given, (*Ware).row),
		before,
	); err != nil {
		return err
	}

	if err := w.matches(ctx, db); err != nil {
		return fmt.Errorf("after a broken statement: %w", err)
	}

	return write()
}

func (w *writer) say(format string, args ...any) {
	w.log = append(w.log, fmt.Sprintf(format, args...))
}

var skus = []string{"a", "b", "c", "d", "e", "f", "o'g", `h\`, "i%", "ž"}

// ware makes one with random values, many of them zero.
func (w *writer) ware(sku string) *Ware {
	out := &Ware{
		SKU:   sku,
		Count: w.r.Int64N(3),
		Ready: w.r.IntN(2) == 0,
		Sold:  w.r.Int64N(4),
		Rate:  float64(w.r.IntN(8)-4) / 4,
	}

	if w.r.IntN(2) == 0 {
		out.Note = new([]string{"", "x", `it's "ok"`, "ünï 🐜", `\n%_`}[w.r.IntN(5)])
	}

	if w.r.IntN(2) == 0 {
		zone := time.FixedZone("there", 5*3600+1800)
		out.Seen = new(born.AddDate(w.r.IntN(80), 0, 0).Add(1234 * time.Microsecond).In(zone))
	}

	switch w.r.IntN(4) {
	case 0:
		out.Data = []byte{}
	case 1:
		out.Data = []byte{0, 0xff, '\'', w.byte()}
	}

	return out
}

func (w *writer) byte() byte { return byte(w.r.IntN(256)) }

func (w *writer) sku() string { return skus[w.r.IntN(len(skus))] }

// distinct picks up to most SKUs, none twice.
func (w *writer) distinct(most int) []string {
	out := make([]string, 0, most)

	for _, i := range w.r.Perm(len(skus))[:w.r.IntN(most)+1] {
		out = append(out, skus[i])
	}

	return out
}

// inserted is what an insert of e stores.
func inserted(e *Ware) *Ware {
	out := copyWare(e)

	if out.Count == 0 {
		out.Count = 5
	}

	out.Ready = true // false is the zero value, which leaves it to the default

	if out.Version == 0 {
		out.Version = 1
	}

	return out
}

// meeting is a conflict, and what it does to a stored row.
type meeting struct {
	text     string
	conflict *ant.Conflict
	nothing  bool
	update   func(stored, offered *Ware)
}

func (w *writer) meeting() meeting {
	on := ant.OnConflict(&Wares.SKU)

	values := func(stored, offered *Ware) {
		stored.Count, stored.Ready, stored.Sold = offered.Count, offered.Ready, offered.Sold
		stored.Note, stored.Seen, stored.Data = offered.Note, offered.Seen, offered.Data
		stored.Rate = offered.Rate
	}

	switch w.r.IntN(6) {
	case 0:
		return meeting{"do nothing", on.DoNothing(), true, nil}
	case 1:
		return meeting{"update all", on, false, values}
	case 2:
		return meeting{
			"update count and note",
			on.DoUpdate(ant.F(&Wares.Count), ant.F(&Wares.Note)),
			false,
			func(stored, offered *Ware) { stored.Count, stored.Note = offered.Count, offered.Note },
		}
	case 3:
		return meeting{
			"count sold up",
			on.Set(ant.Inc(&Wares.Sold, 2)),
			false,
			func(stored, _ *Ware) { stored.Sold += 2 },
		}
	case 4:
		return meeting{
			"update ready, clear the note and restore",
			on.DoUpdate(ant.F(&Wares.Ready), ant.F(&Wares.DeletedAt)).
				Set(ant.Set(&Wares.Note, nil)),
			false,
			func(stored, offered *Ware) {
				stored.Ready, stored.Note = offered.Ready, nil
				stored.DeletedAt = offered.DeletedAt
			},
		}
	}

	return meeting{
		"keep the count as sold and update the count",
		on.Set(ant.SetExpr(&Wares.Sold, ant.Col(&Wares.Count))).DoUpdate(ant.F(&Wares.Rate)),
		false,
		func(stored, offered *Ware) { stored.Sold, stored.Rate = stored.Count, offered.Rate },
	}
}

// meet does to the stock what an insert of e does.
func (w *writer) meet(e *Ware, m meeting) (wrote bool) {
	stored := w.stock[e.SKU]

	switch {
	case stored == nil:
		w.stock[e.SKU] = inserted(e)

		return true
	case m.nothing:
		return false
	}

	m.update(stored, copyWare(e))
	stored.Version++

	return true
}

// same tells whether e is as the row it was read back from.
func (w *writer) keep(e *Ware) { w.copies = append(w.copies, copyWare(e)) }

// where picks rows that are not deleted.
func (w *writer) where() (string, ant.Cond, func(*Ware) bool) {
	n := w.r.Int64N(5)

	switch w.r.IntN(4) {
	case 0:
		return fmt.Sprintf("sold < %d", n),
			ant.Lt(&Wares.Sold, n),
			func(w *Ware) bool { return w.Sold < n }
	case 1:
		return "note is null",
			ant.IsNull(&Wares.Note),
			func(w *Ware) bool { return w.Note == nil }
	case 2:
		return "ready", ant.Eq(&Wares.Ready, true), func(w *Ware) bool { return w.Ready }
	}

	list := w.distinct(4)

	return fmt.Sprintf("sku in %q", list),
		ant.In(&Wares.SKU, list...),
		func(w *Ware) bool { return slices.Contains(list, w.SKU) }
}

// check compares what a write returned with what it should have.
func expect[V comparable](what string, got, want V) error {
	if got != want {
		return fmt.Errorf("%s: got %v, want %v", what, got, want)
	}

	return nil
}

// step makes one random write in db.
func (w *writer) step(ctx context.Context, db *WriteDB) error {
	kind := w.r.IntN(12)

	// SQL Server has no ON CONFLICT.
	if w.name == "sqlserver" && kind >= 1 && kind <= 4 {
		kind = 5 + w.r.IntN(7)
	}

	switch kind {
	case 0:
		return w.insertMany(ctx, db)
	case 1, 2:
		return w.insertManyMeeting(ctx, db)
	case 3, 4:
		return w.upsert(ctx, db)
	case 5:
		return w.updateMany(ctx, db)
	case 6, 7:
		return w.update(ctx, db)
	case 8:
		return w.insertFrom(ctx, db)
	case 9:
		return w.merge(ctx, db)
	case 10:
		return w.firstOrCreate(ctx, db)
	}

	return w.bulk(ctx, db)
}

// insertMany inserts rows without a conflict clause, so one that is there already
// stops them all, and leaves the structs as they were.
func (w *writer) insertMany(ctx context.Context, db *WriteDB) error {
	var list []*Ware

	for _, sku := range w.distinct(6) {
		list = append(list, w.ware(sku))
	}

	size := w.r.IntN(4) + 1
	one := w.r.IntN(3) == 0

	w.say("insert many, %d at a time, one by one %v:\n%s", size, one, rows(list, (*Ware).row))

	before := rows(list, (*Ware).row)
	taken := slices.ContainsFunc(list, func(e *Ware) bool { return w.stock[e.SKU] != nil })

	err := w.call(
		ctx,
		db,
		func() error {
			if one {
				return db.Wares.Insert(ctx, list...)
			}

			n, err := db.Wares.InsertMany(ctx, list, ant.BatchSize(size))
			if err != nil {
				return err
			}

			return expect("count", n, int64(len(list)))
		},
		list...,
	)

	if taken {
		if !ant.IsUniqueViolation(err) {
			return fmt.Errorf("a SKU that is taken gives %w", errors.Join(err, errMissing))
		}

		return expect("structs after the failure", rows(list, (*Ware).row), before)
	}

	if err != nil {
		return err
	}

	for _, e := range list {
		stored, err := db.Wares.Find(ctx, e.ID)
		if err != nil {
			return fmt.Errorf("%q: %w", e.SKU, err)
		}

		if err := expect("struct", e.row(), stored.row()); err != nil {
			return err
		}

		clean := copyWare(e)
		w.stock[e.SKU] = clean
		w.keep(e)
	}

	return nil
}

var errMissing = errors.New("no error, or another")

func (w *writer) insertManyMeeting(ctx context.Context, db *WriteDB) error {
	var list []*Ware

	m := w.meeting()

	for _, sku := range w.distinct(7) {
		list = append(list, w.ware(sku))
	}

	// PostgreSQL refuses to update a row twice in one statement.
	if m.nothing && w.r.IntN(2) == 0 {
		list = append(list, w.ware(list[0].SKU))
	}

	size := w.r.IntN(5) + 1
	w.say("insert many, %d at a time, %s:\n%s", size, m.text, rows(list, (*Ware).row))

	if err := w.call(
		ctx,
		db,
		func() error {
			_, err := db.Wares.InsertMany(
				ctx,
				list,
				ant.BatchSize(size),
				ant.WithConflict(m.conflict),
			)

			return err
		},
		list...,
	); err != nil {
		return err
	}

	for _, e := range list {
		if err := expect("version", e.Version, 0); err != nil {
			return err
		}

		w.meet(e, m)
	}

	return nil
}

func (w *writer) upsert(ctx context.Context, db *WriteDB) error {
	e, m := w.ware(w.sku()), w.meeting()
	w.say("upsert, %s: %s", m.text, e.row())

	given := copyWare(e)

	var wrote bool

	if err := w.call(
		ctx,
		db,
		func() (err error) {
			wrote, err = db.Wares.Upsert(ctx, e, m.conflict)

			return err
		},
		e,
	); err != nil {
		return err
	}

	want := w.meet(given, m)

	if err := expect("wrote", wrote, want); err != nil {
		return err
	}

	if !wrote {
		return expect("struct after nothing", e.row(), given.row())
	}

	stored := *w.stock[e.SKU]
	if stored.ID == 0 {
		stored.ID = e.ID
	}

	w.keep(e)

	return expect("struct", e.row(), stored.row())
}

func (w *writer) updateMany(ctx context.Context, db *WriteDB) error {
	var list []*Ware

	for _, sku := range w.distinct(6) {
		e := w.ware(sku)

		if stored := w.stock[sku]; stored != nil {
			e.ID = stored.ID
		} else {
			e.ID = 1 << 40
		}

		list = append(list, e)
	}

	// One row twice, where the last one stays.
	if w.r.IntN(3) == 0 {
		e := w.ware(list[0].SKU)
		e.ID = list[0].ID
		list = append(list, e)
	}

	few := w.r.IntN(2) == 0
	fields := []ant.FieldRef{ant.F(&Wares.Note), ant.F(&Wares.Count)}

	if !few {
		fields = append(
			fields,
			ant.F(&Wares.Ready),
			ant.F(&Wares.Seen),
			ant.F(&Wares.Data),
			ant.F(&Wares.Rate),
		)
	}

	w.say("update many, few fields %v:\n%s", few, rows(list, (*Ware).row))

	var n int64

	if err := w.call(
		ctx,
		db,
		func() (err error) {
			n, err = db.Wares.UpdateMany(ctx, list, fields...)

			return err
		},
		list...,
	); err != nil {
		return err
	}

	want := int64(0)

	for _, e := range list {
		stored := w.stock[e.SKU]
		if stored == nil || stored.DeletedAt.Valid {
			continue
		}

		want++
		e = copyWare(e)
		stored.Note, stored.Count = e.Note, e.Count
		stored.Version++

		if !few {
			stored.Ready, stored.Seen, stored.Data = e.Ready, e.Seen, e.Data
			stored.Rate = e.Rate
		}
	}

	return expect("count", n, want)
}

// update writes copies that were read or written earlier, which may be stale.
func (w *writer) update(ctx context.Context, db *WriteDB) error {
	if len(w.copies) == 0 {
		return nil
	}

	var list []*Ware

	for range w.r.IntN(3) + 1 {
		held := w.copies[w.r.IntN(len(w.copies))]

		if slices.ContainsFunc(list, func(e *Ware) bool { return e.ID == held.ID }) {
			continue
		}

		e := w.ware(held.SKU)
		e.ID, e.Version, e.DeletedAt = held.ID, held.Version, held.DeletedAt

		if w.r.IntN(4) == 0 {
			e.Version = 0 // takes the row's
		}

		list = append(list, e)
	}

	w.say("update:\n%s", rows(list, (*Ware).row))

	before := rows(list, (*Ware).row)
	fine := true

	for _, e := range list {
		stored := w.stock.byID(e.ID)

		if stored == nil || stored.DeletedAt.Valid ||
			e.Version != 0 && e.Version != stored.Version {
			fine = false
		}
	}

	err := w.call(ctx, db, func() error { return db.Wares.Update(ctx, list...) }, list...)

	if !fine {
		if !errors.Is(err, ant.ErrConcurrency) && !errors.Is(err, ant.ErrNotFound) {
			return fmt.Errorf("a stale or missing row gives %w", errors.Join(err, errMissing))
		}

		return expect("structs after the failure", rows(list, (*Ware).row), before)
	}

	if err != nil {
		return err
	}

	for _, e := range list {
		stored := w.stock.byID(e.ID)
		version := stored.Version + 1
		*stored = *copyWare(e)
		stored.Version = version

		if err := expect("version", e.Version, version); err != nil {
			return err
		}

		w.keep(e)
	}

	return nil
}

// batches puts rows into the table that InsertFrom and Merge read.
func (w *writer) batches(ctx context.Context, db *WriteDB) ([]*Batch, error) {
	if _, err := db.Batches.AllRows().Delete(ctx); err != nil {
		return nil, err
	}

	var list []*Batch

	for _, sku := range w.distinct(6) {
		e := w.ware(sku)
		list = append(list, &Batch{
			SKU:   sku,
			Count: w.r.Int64N(4),
			Sold:  e.Sold,
			Rate:  e.Rate,
			Note:  e.Note,
		})
	}

	return list, db.Batches.Insert(ctx, list...)
}

func (b *Batch) row() string {
	return fmt.Sprintf(
		"%q count=%d sold=%d rate=%v note=%q",
		b.SKU,
		b.Count,
		b.Sold,
		b.Rate,
		show(b.Note),
	)
}

func (w *writer) insertFrom(ctx context.Context, db *WriteDB) error {
	list, err := w.batches(ctx, db)
	if err != nil {
		return err
	}

	m := w.meeting()
	least := w.r.Int64N(3)
	free := w.name == "sqlserver"

	w.say("insert from, count >= %d, %s:\n%s", least, m.text, rows(list, (*Batch).row))

	source := db.Batches.Where(ant.Gte(&Batches.Count, least))

	var options []ant.InsertOption

	switch {
	case !free:
		if strings.Contains(m.text, "ready") {
			return nil // names a field that the projection does not map
		}

		options = append(options, ant.WithConflict(m.conflict))
	default:
		source = source.Where(ant.NotIn(&Batches.SKU, slices.Collect(maps.Keys(w.stock))...))
	}

	var n int64

	if err := w.call(ctx, db, func() (err error) {
		n, err = db.Wares.InsertFrom(
			ctx,
			ant.Project[Ware](
				source,
				ant.Into(&Wares.SKU, &Batches.SKU),
				ant.Into(&Wares.Count, &Batches.Count),
				ant.Into(&Wares.Sold, &Batches.Sold),
				ant.Into(&Wares.Rate, &Batches.Rate),
				ant.Into(&Wares.Note, &Batches.Note),
			),
			options...,
		)

		return err
	}); err != nil {
		return err
	}

	want := int64(0)

	for _, b := range list {
		if b.Count < least || free && w.stock[b.SKU] != nil {
			continue
		}

		stored := w.stock[b.SKU]

		switch {
		case stored == nil:
			w.stock[b.SKU] = &Ware{
				SKU:     b.SKU,
				Count:   b.Count,
				Ready:   true,
				Sold:    b.Sold,
				Rate:    b.Rate,
				Note:    b.Note,
				Version: 1,
			}
		case m.nothing:
			continue
		default:
			offered := copyWare(stored)
			offered.Count, offered.Note = b.Count, b.Note
			offered.Sold, offered.Rate = b.Sold, b.Rate
			m.update(stored, offered)
			stored.Version++
		}

		want++
	}

	if w.name == "mysql" || w.name == "mariadb" {
		return nil // counts an updated row twice
	}

	return expect("count", n, want)
}

func (w *writer) merge(ctx context.Context, db *WriteDB) error {
	if w.name != "postgres" && w.name != "sqlserver" {
		return w.bulk(ctx, db)
	}

	list, err := w.batches(ctx, db)
	if err != nil {
		return err
	}

	m := ant.Merge(&db.Wares, db.Batches.Query(), ant.EqCol(&Wares.SKU, &Batches.SKU))

	// clause is what a merge does to a matched row that fits.
	type clause struct {
		fits func(stored *Ware, b *Batch) bool
		do   func(stored *Ware, b *Batch)
	}

	var (
		clauses []clause
		text    []string
	)

	for range w.r.IntN(4) + 1 {
		n := w.r.Int64N(4)

		fits := []struct {
			text string
			cond ant.Cond
			test func(stored *Ware, b *Batch) bool
		}{
			{
				fmt.Sprintf("count = %d", n),
				ant.Eq(&Batches.Count, n),
				func(_ *Ware, b *Batch) bool { return b.Count == n },
			},
			{
				fmt.Sprintf("sold > %d", n),
				ant.Gt(&Wares.Sold, n),
				func(stored *Ware, _ *Batch) bool { return stored.Sold > n },
			},
			{
				"the note is another",
				ant.Not(ant.EqCol(&Wares.Note, &Batches.Note)),
				func(stored *Ware, b *Batch) bool {
					return stored.Note != nil && b.Note != nil && *stored.Note != *b.Note
				},
			},
		}[w.r.IntN(3)]

		var do func(stored *Ware, b *Batch)

		switch w.r.IntN(4) {
		case 0:
			fits.text += ": delete"
			m = m.WhenMatchedIf(fits.cond).Delete()
			do = func(stored *Ware, _ *Batch) { stored.DeletedAt.Valid = true }
		case 1:
			fits.text += ": sold = count, count = its count"

			m = m.WhenMatchedIf(
				fits.cond,
				ant.SetExpr(&Wares.Sold, ant.Col(&Wares.Count)),
				ant.SetExpr(&Wares.Count, ant.Col(&Batches.Count)),
			)

			do = func(stored *Ware, b *Batch) { stored.Sold, stored.Count = stored.Count, b.Count }
		case 2:
			fits.text += ": clear note, seen and data"

			m = m.WhenMatchedIf(
				fits.cond,
				ant.Set(&Wares.Note, nil),
				ant.Set(&Wares.Seen, nil),
				ant.Set(&Wares.Data, nil),
			)

			do = func(stored *Ware, _ *Batch) {
				stored.Note, stored.Seen, stored.Data = nil, nil, nil
			}
		case 3:
			e := w.ware("")
			fits.text += ": values of " + e.row()

			m = m.WhenMatchedIf(
				fits.cond,
				ant.Set(&Wares.Note, e.Note),
				ant.Set(&Wares.Seen, e.Seen),
				ant.Set(&Wares.Data, e.Data),
				ant.Set(&Wares.Rate, e.Rate),
				ant.Set(&Wares.Ready, e.Ready),
			)

			do = func(stored *Ware, _ *Batch) {
				stored.Note, stored.Seen, stored.Data = e.Note, e.Seen, bytes.Clone(e.Data)
				stored.Rate, stored.Ready = e.Rate, e.Ready
			}
		}

		clauses = append(clauses, clause{fits.test, do})
		text = append(text, fits.text)
	}

	w.say("merge, when %s:\n%s", strings.Join(text, "; when "), rows(list, (*Batch).row))

	m = m.WhenNotMatched(
		ant.Into(&Wares.SKU, &Batches.SKU),
		ant.Into(&Wares.Sold, &Batches.Sold),
		ant.Into(&Wares.Rate, &Batches.Rate),
		ant.Into(&Wares.Note, &Batches.Note),
	)

	var n int64

	if err := w.call(ctx, db, func() (err error) {
		n, err = m.Exec(ctx)

		return err
	}); err != nil {
		return err
	}

	want := int64(0)

	for _, b := range list {
		stored := w.stock[b.SKU]

		if stored == nil {
			want++

			w.stock[b.SKU] = &Ware{
				SKU:     b.SKU,
				Count:   5,
				Ready:   true,
				Sold:    b.Sold,
				Rate:    b.Rate,
				Note:    b.Note,
				Version: 1,
			}

			continue
		}

		if stored.DeletedAt.Valid {
			continue
		}

		for _, c := range clauses {
			if c.fits(stored, b) {
				want++
				stored.Version++
				c.do(stored, b)

				break
			}
		}
	}

	return expect("count", n, want)
}

func (w *writer) firstOrCreate(ctx context.Context, db *WriteDB) error {
	e := w.ware(w.sku())
	w.say("first or create %s", e.row())

	var (
		got     *Ware
		created bool
	)

	err := w.call(
		ctx,
		db,
		func() (err error) {
			got, created, err = db.Wares.FirstOrCreate(ctx, e, ant.Eq(&Wares.SKU, e.SKU))

			return err
		},
		e,
	)

	stored := w.stock[e.SKU]

	switch {
	case stored != nil && stored.DeletedAt.Valid:
		if !ant.IsUniqueViolation(err) {
			return fmt.Errorf("a deleted row in the way gives %w", errors.Join(err, errMissing))
		}

		return expect("key after the failure", e.ID, 0)
	case err != nil:
		return err
	}

	if stored == nil {
		stored = inserted(e)
		w.stock[e.SKU] = stored
	}

	w.keep(got)

	return errors.Join(
		expect("created", created, got == e),
		expect("struct", got.row(), stored.row()),
	)
}

// bulk changes the rows that meet a condition.
func (w *writer) bulk(ctx context.Context, db *WriteDB) error {
	text, cond, test := w.where()
	kind := w.r.IntN(4)

	w.say("%s where %s", []string{"delete", "delete for good", "restore", "update"}[kind], text)

	var (
		n    int64
		want int64
	)

	q := db.Wares.Where(cond)

	if err := w.call(ctx, db, func() (err error) {
		switch kind {
		case 0:
			n, err = q.Delete(ctx)
		case 1:
			n, err = q.ForceDelete(ctx)
		case 2:
			n, err = q.Restore(ctx)
		case 3:
			n, err = q.Update(
				ctx,
				ant.SetExpr(&Wares.Count, ant.Col(&Wares.Sold)),
				ant.SetExpr(&Wares.Sold, ant.Col(&Wares.Count)),
			)
		}

		return err
	}); err != nil {
		return err
	}

	for _, stored := range w.stock.sorted() {
		if stored.DeletedAt.Valid != (kind == 2) || !test(stored) {
			continue
		}

		want++
		stored.Version++

		switch kind {
		case 0:
			stored.DeletedAt.Valid = true
		case 1:
			delete(w.stock, stored.SKU)
		case 2:
			stored.DeletedAt.Valid = false
		case 3:
			stored.Count, stored.Sold = stored.Sold, stored.Count
		}
	}

	return expect("count", n, want)
}

// compare checks the table against the stock, and sometimes keeps a row for later.
func (w *writer) compare(ctx context.Context, db *WriteDB) error {
	if err := w.matches(ctx, db); err != nil {
		return err
	}

	if list := w.stock.sorted(); len(list) > 0 && w.r.IntN(2) == 0 {
		w.keep(list[w.r.IntN(len(list))])
	}

	return nil
}

// matches checks the table against the stock, and takes the IDs that the database
// picked.
func (w *writer) matches(ctx context.Context, db *WriteDB) error {
	list, err := db.Wares.WithDeleted().NoTracking().All(ctx)
	if err != nil {
		return err
	}

	slices.SortFunc(list, func(a, b *Ware) int { return strings.Compare(a.SKU, b.SKU) })

	for _, got := range list {
		if stored := w.stock[got.SKU]; stored != nil && stored.ID == 0 {
			stored.ID = got.ID
		}
	}

	got, want := rows(list, (*Ware).row), rows(w.stock.sorted(), (*Ware).row)
	if got != want {
		return fmt.Errorf("the table holds\n%s\nwant\n%s", got, want)
	}

	return nil
}

// turn makes a write and compares, or a few of them in a transaction, which it may
// undo.
func (w *writer) turn(ctx context.Context, db *WriteDB, depth int) error {
	if depth == 0 || w.r.IntN(4) > 0 {
		if err := w.step(ctx, db); err != nil {
			return err
		}

		return w.compare(ctx, db)
	}

	before, copies := w.stock.clone(), slices.Clone(w.copies)
	undo := w.r.IntN(2) == 0

	w.say("begin")

	err := db.Tx(ctx, func(tx *WriteDB) error {
		for range w.r.IntN(4) + 1 {
			if err := w.turn(ctx, tx, depth-1); err != nil {
				return err
			}
		}

		if undo {
			return errUndo
		}

		return nil
	})

	switch {
	case undo && errors.Is(err, errUndo):
		w.say("rollback")
		w.stock, w.copies = before, copies
	case err != nil:
		return err
	default:
		w.say("commit")
	}

	return w.compare(ctx, db)
}

// Each way to write rows must leave the table, and the structs it fills, as Go
// does the same to a map.
func TestWritesMatchAModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		breaks := &breaker{}

		db, err := ant.Open[WriteDB](
			ctx,
			target.Dialect,
			target.DSN,
			ant.WithInterceptor(breaks),
		)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { db.Close() })

		if err := db.EnsureCreated(ctx); err != nil {
			t.Fatal(err)
		}

		for _, seed := range seeds(t, 10) {
			if _, err := db.Wares.WithDeleted().AllRows().ForceDelete(ctx); err != nil {
				t.Fatal(err)
			}

			w := &writer{
				r:      rand.New(rand.NewPCG(seed, 4)),
				stock:  stock{},
				breaks: breaks,
				name:   target.Dialect.Name(),
			}

			for range 25 {
				if err := w.turn(ctx, db, 2); err != nil {
					t.Fatalf(
						"seed %d: %v\n\nthe last writes:\n%s",
						seed,
						err,
						strings.Join(w.log[max(len(w.log)-6, 0):], "\n"),
					)
				}
			}
		}
	})
}
