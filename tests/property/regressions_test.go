package property

import "testing"

// What TestTrackerMatchesAModel found, cut down. Each lost a change, failed a
// save that should pass, or sent a statement with nothing to write.
func TestTrackerRegressions(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []step
	}{
		{
			// An inserted entity's empty relation was not known, so what went into
			// it later was sent by every save, and taking it out was not seen.
			"link after insert",
			[]step{{Op: addOwner}, {Op: save}, {Op: link}, {Op: save}, {Op: unlink}, {Op: save}},
		},
		{
			"child after insert",
			[]step{{Op: addOwner}, {Op: save}, {Op: addItem}, {Op: save}, {Op: removeItem}, {Op: save}},
		},
		{
			// Only the parent declares the relation, and was deleted first, which
			// took the child along before its own DELETE.
			"child and parent removed",
			[]step{{Op: addOwner, A: 2}, {Op: save}, {Op: removeItem}, {Op: removeOwner}, {Op: save}},
		},
		{
			// The child was ordered by the parent it moved to, not its row's.
			"child moved, both parents removed",
			[]step{
				{Op: addOwner, A: 2},
				{Op: addOwner, A: 2},
				{Op: save},
				{Op: moveItem, B: 1, C: 1},
				{Op: removeOwner},
				{Op: removeOwner},
			},
		},
		{
			// It stayed with the parent it left.
			"child moved to a removed parent",
			[]step{
				{Op: addOwner},
				{Op: addNote},
				{Op: addOwner},
				{Op: save},
				{Op: moveNote, C: 1},
				{Op: removeOwner, A: 1},
			},
		},
		{
			// The slice shifted over the removed child, whose entry the rollback
			// then did not track again.
			"removal rolled back",
			[]step{
				{Op: addOwner, A: 3},
				{Op: save},
				{Op: removeItem},
				{Op: rollback, Body: []step{{Op: save}}},
			},
		},
		{
			// The elements kept the keys of rows the rollback took back.
			"append, then rollback",
			[]step{
				{Op: addOwner, A: 2},
				{Op: rollback, Body: []step{{Op: save}, {Op: addItem}}},
			},
		},
		{
			"reorder, then rollback",
			[]step{
				{Op: addOwner, A: 3},
				{Op: rollback, Body: []step{{Op: save}, {Op: shuffle, B: 1}}},
			},
		},
		{
			"append, then retry",
			[]step{
				{Op: addOwner, A: 2},
				{Op: addNote},
				{Op: retry, Body: []step{{Op: save}, {Op: addNote}, {Op: save}}},
			},
		},
		{
			// The entry of the removed note went to the new one, as the cleared
			// memory of the first and the second both had no key.
			"new child in the memory of a removed one",
			[]step{
				{Op: addOwner},
				{Op: addNote},
				{Op: addOwner},
				{Op: save},
				{Op: load},
				{Op: removeNote},
				{Op: addNote},
				{Op: moveNote, C: 1},
			},
		},
		{
			// The child kept the key of the new parent the rollback took back, and
			// the next save wrote it as the application's own.
			"moved to a new parent and back, over a rollback",
			[]step{
				{Op: addOwner},
				{Op: addNote},
				{Op: save},
				{Op: addOwner},
				{Op: moveNote, C: 1},
				{Op: rollback, Body: []step{{Op: save}, {Op: moveNote, A: 1}}},
			},
		},
		{
			// Remove gave the address of a sorted row to another entry, and the
			// row that had it was no longer tracked.
			"removal from a sorted slice",
			[]step{
				{Op: addOwner, A: 2},
				{Op: save},
				{Op: shuffle, B: 1},
				{Op: markItem},
				{Op: editItem},
			},
		},
		{
			// A row that lost its address got a copy, which was taken for the
			// application's own, so Remove deleted another row.
			"two removals after a move",
			[]step{
				{Op: addOwner, A: 1},
				{Op: addItem},
				{Op: addOwner, A: 2},
				{Op: save},
				{Op: removeItem},
				{Op: moveItem, A: 1},
				{Op: markItem, A: 1},
				{Op: markItem, B: 1},
			},
		},
		{
			// The append left a copy of the row in the slice's old memory, so
			// Remove took the row whose place it had taken.
			"removal of a child that took another's place",
			[]step{
				{Op: addOwner, A: 2},
				{Op: addOwner, A: 2},
				{Op: save},
				{Op: moveItem, A: 1, B: 1},
				{Op: moveItem, C: 1},
				{Op: markItem, A: 1, B: 1},
			},
		},
		{
			// The child kept the key of the owner that the rollback took it back
			// from.
			"child moved back after a rollback",
			[]step{
				{Op: addOwner},
				{Op: addNote},
				{Op: addOwner},
				{Op: save},
				{Op: moveNote, C: 1},
				{Op: rollback, Body: []step{{Op: save}}},
				{Op: moveNote, A: 1},
			},
		},
		{
			// The child's cleared memory was written over its row.
			"child removed after a save that was rolled back",
			[]step{
				{Op: addOwner},
				{Op: addOwner},
				{Op: addNote},
				{Op: save},
				{
					Op: rollback,
					Body: []step{
						{Op: moveNote, C: 1},
						{Op: save},
						{Op: removeNote, A: 1},
					},
				},
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) { replay(t, c.steps) })
	}
}

// Edits that once broke a migration, each cut down from a random run.
func TestMigrationRegressions(t *testing.T) {
	for _, c := range []struct {
		name  string
		edits []edit
	}{
		{
			// Old rows took an empty text, which the check that keeps an enum's
			// values refuses.
			"a required enum column on a table with rows",
			[]edit{
				{Op: addTable},
				{Op: migrateNow},
				{Op: insert},
				{Op: addColumn, B: kindEnum, C: 1},
				{Op: migrateNow},
			},
		},
		{
			// SQL Server left the old rows NULL, where the others gave them the
			// default.
			"a nullable column with a default on a table with rows",
			[]edit{
				{Op: addTable},
				{Op: migrateNow},
				{Op: insert},
				{Op: addColumn, B: kindFloat, C: 6},
				{Op: migrateNow},
			},
		},
		{
			// SQLite's checks were compared by their place in the table, and the
			// new name put the column's elsewhere in the models' order. SQL Server
			// would not rename a column that a check reads.
			"a renamed column with a check, beside another",
			[]edit{
				{Op: addTable},
				{Op: addColumn, B: kindEnum, C: 6},
				{
					Op: addColumn,
					A:  1,
					B:  9,
					C:  11,
				},
				{Op: migrateNow},
				{Op: insert},
				{
					Op: renameColumn,
					A:  4,
					B:  4,
					C:  1,
				},
				{Op: migrateNow},
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) { migrateThrough(t, c.edits) })
	}
}
