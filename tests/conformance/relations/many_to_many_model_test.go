package relations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/internal/testdb"
)

// The many-to-many guide tells users to model the join table once it carries
// data ("Keep data on the join table"). When that join model is registered like
// any other table, ant.Link must still work: it has to write the join model's
// columns that an Insert fills (the ant.Base timestamps and key), and repeating
// the same Link must stay idempotent because the pair is unique on the modelled
// join table, as it is on a model-less pivot table (#296).

type pivotModelGrade struct {
	ant.Base
	StudentID int64
	CourseID  int64
	Mark      int
	DeletedAt ant.DeletedAt
	Reviews   []pivotModelCourse
}

func (pivotModelGrade) Configure(b *ant.ModelBuilder[pivotModelGrade]) {
	b.Table("ANT_RELATED")

	b.Filter("grade_threshold", func(ctx context.Context) ant.Cond {
		minimum, _ := ctx.Value(gradeThreshold{}).(int)

		return ant.Gte(&PivotModelGrades.Mark, minimum)
	})

	b.ManyToMany(&PivotModelGrades.Reviews).
		Through("pivot_model_reviews").
		PivotColumns("grade_id", "course_id")

	b.Filter("reviewed", func(ctx context.Context) ant.Cond {
		if ctx.Value(requireReviewedGrade{}) == true {
			return ant.Has(&PivotModelGrades.Reviews)
		}

		return ant.Cond{}
	})

	b.Filter("note", func(ctx context.Context) ant.Cond {
		filter, _ := ctx.Value(gradeNoteFilter{}).(ant.Cond)

		return filter
	})
}

type pivotModelStudent struct {
	ant.Base
	Name      string
	Grades    []pivotModelCourse
	Notes     []pivotModelNote
	NoteCount int64 `ant:"computed"`
}

func (pivotModelStudent) Configure(b *ant.ModelBuilder[pivotModelStudent]) {
	b.Table("pivot_model_students")

	b.ManyToMany(&PivotModelStudents.Grades).
		Through("ANT_RELATED").
		PivotColumns("student_id", "course_id")

	b.HasManyThrough(
		&PivotModelStudents.Notes,
		&PivotModelGrades.StudentID,
		&PivotModelNotes.GradeID,
	)
}

type pivotModelCourse struct {
	ant.Base
	Title string
}

func (pivotModelCourse) Configure(b *ant.ModelBuilder[pivotModelCourse]) {
	b.Table("pivot_model_courses")
}

type pivotModelNote struct {
	ant.Base
	GradeID  int64
	Reviewed bool
}

var (
	PivotModelStudents = ant.Fields[pivotModelStudent]()
	PivotModelCourses  = ant.Fields[pivotModelCourse]()
	PivotModelGrades   = ant.Fields[pivotModelGrade]()
	PivotModelNotes    = ant.Fields[pivotModelNote]()
)

type pivotModelDB struct {
	ant.Context
	Students ant.Table[pivotModelStudent]
	Courses  ant.Table[pivotModelCourse]
	Grades   ant.Table[pivotModelGrade]
	Notes    ant.Table[pivotModelNote]
}

type throughModelDB struct {
	ant.Context
	Students ant.Table[pivotModelStudent]
}

type alternateGrade struct {
	ant.Base
	StudentID int64
	CourseID  int64
}

func (alternateGrade) Configure(b *ant.ModelBuilder[alternateGrade]) {
	b.Table("ANT_RELATED")
}

func TestConformanceAmbiguousFilteredJoinModel(t *testing.T) {
	type ambiguousDB struct {
		ant.Context
		Students   ant.Table[pivotModelStudent]
		Grades     ant.Table[pivotModelGrade]
		Alternates ant.Table[alternateGrade]
	}

	_, err := ant.Wrap[ambiguousDB](sqlite.Dialect, nil)
	require.ErrorIs(t, err, ant.ErrBadSchema)
	require.ErrorContains(t, err, "several models for filtered join table")
}

type gradeThreshold struct{}
type requireReviewedGrade struct{}
type gradeNoteFilter struct{}

func TestConformanceRelationFiltersOnJoinModel(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()
		db, err := ant.Open[pivotModelDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })
		require.NoError(t, db.EnsureCreated(ctx))

		owner := &pivotModelStudent{Name: "Ann"}
		require.NoError(t, db.Students.Insert(ctx, owner))

		for _, title := range []string{"deleted", "hidden", "visible"} {
			course := &pivotModelCourse{Title: title}
			require.NoError(t, db.Courses.Insert(ctx, course))

			grade := &pivotModelGrade{StudentID: owner.ID, CourseID: course.ID, Mark: 90}

			if title == "hidden" {
				grade.Mark = 50
			}

			require.NoError(t, db.Grades.Insert(ctx, grade))

			require.NoError(
				t,
				db.Notes.Insert(
					ctx,
					&pivotModelNote{GradeID: grade.ID, Reviewed: title == "visible"},
				),
			)

			if title == "deleted" {
				require.NoError(t, db.Grades.DeleteByID(ctx, grade.ID))
			}

			if title == "visible" {
				require.NoError(t, ant.Link(ctx, db, grade, &PivotModelGrades.Reviews, course))
			}
		}

		ctx = context.WithValue(ctx, gradeThreshold{}, 70)
		got, err := db.Students.Include(&PivotModelStudents.Grades).
			Include(&PivotModelStudents.Notes).Find(ctx, owner.ID)
		require.NoError(t, err)
		require.Len(t, got.Grades, 1)
		require.Equal(t, "visible", got.Grades[0].Title)
		require.Len(t, got.Notes, 1)

		require.NoError(t, db.Students.Load(ctx, &PivotModelStudents.Grades, owner))
		require.Len(t, owner.Grades, 1)
		require.Equal(t, "visible", owner.Grades[0].Title)

		unrestricted, err := db.Students.Include(&PivotModelStudents.Grades).
			Find(t.Context(), owner.ID)
		require.NoError(t, err)
		require.Len(t, unrestricted.Grades, 2)

		got, err = db.Students.Include(&PivotModelStudents.Grades, func(q *ant.Query[pivotModelCourse]) *ant.Query[pivotModelCourse] {
			return q.OrderBy(&PivotModelCourses.Title).Limit(1)
		}).
			Find(ctx, owner.ID)
		require.NoError(t, err)
		require.Len(t, got.Grades, 1)
		require.Equal(t, "visible", got.Grades[0].Title)

		hidden := ant.Ne(&PivotModelCourses.Title, "visible")
		query := db.Students.Where(ant.Has(&PivotModelStudents.Grades, hidden))
		found, err := query.Exists(ctx)
		require.NoError(t, err)
		require.False(t, found)

		found, err = query.Exists(t.Context())
		require.NoError(t, err)
		require.True(t, found)

		sql, args, err := query.ToSQLContext(ctx)
		require.NoError(t, err)
		require.Contains(t, sql, "deleted_at")
		require.Contains(t, args, 70)

		found, err = db.Students.Where(ant.HasNone(&PivotModelStudents.Grades, hidden)).Exists(ctx)
		require.NoError(t, err)
		require.True(t, found)

		joined, err := db.Students.Query().JoinMany(&PivotModelStudents.Grades).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, joined)

		noVisibleGrade := context.WithValue(t.Context(), gradeThreshold{}, 100)
		left, err := db.Students.Query().
			LeftJoinMany(&PivotModelStudents.Grades).
			Count(noVisibleGrade)
		require.NoError(t, err)
		require.EqualValues(t, 1, left)

		got, err = db.Students.Query().
			With(&PivotModelStudents.NoteCount, ant.CountRelated(&PivotModelStudents.Notes)).
			Find(ctx, owner.ID)
		require.NoError(t, err)
		require.EqualValues(t, 1, got.NoteCount)

		through, err := ant.Open[throughModelDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { through.Close() })

		got, err = through.Students.Include(&PivotModelStudents.Notes).Find(ctx, owner.ID)
		require.NoError(t, err)
		require.Len(t, got.Notes, 1)

		reviewed := context.WithValue(t.Context(), requireReviewedGrade{}, true)
		found, err = db.Students.Where(ant.Has(&PivotModelStudents.Grades, hidden)).Exists(reviewed)
		require.NoError(t, err)
		require.False(t, found)

		found, err = db.Students.Where(ant.Has(&PivotModelStudents.Grades)).Exists(reviewed)
		require.NoError(t, err)
		require.True(t, found)

		type gradeDB struct {
			ant.Context
			Grades ant.Table[pivotModelGrade]
		}

		grades, err := ant.Open[gradeDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { grades.Close() })

		found, err = grades.Grades.Query().
			JoinOn[pivotModelStudent](ant.EqCol(&PivotModelGrades.StudentID, &PivotModelStudents.ID)).
			Where(ant.Has(&PivotModelStudents.Grades, hidden)).Exists(ctx)
		require.NoError(t, err)
		require.False(t, found)

		note := db.Notes.Where(
			ant.EqCol(&PivotModelNotes.GradeID, &PivotModelGrades.ID),
			ant.Eq(&PivotModelNotes.Reviewed, true),
		)

		for name, filter := range map[string]ant.Cond{
			"exists": ant.Exists(note),
			"in":     ant.InSub(&PivotModelGrades.ID, ant.SubOf(note, &PivotModelNotes.GradeID)),
			"scalar": ant.Col(&PivotModelGrades.ID).EqExpr(ant.SubOf(note, &PivotModelNotes.GradeID).Expr()),
		} {
			t.Run(name, func(t *testing.T) {
				filtered := context.WithValue(t.Context(), gradeNoteFilter{}, filter)

				found, err := query.Exists(filtered)
				require.NoError(t, err)
				require.False(t, found)

				found, err = db.Students.Where(ant.Has(&PivotModelStudents.Grades)).Exists(filtered)
				require.NoError(t, err)
				require.True(t, found)

				got, err := db.Students.Include(&PivotModelStudents.Grades, func(q *ant.Query[pivotModelCourse]) *ant.Query[pivotModelCourse] {
					return q.OrderBy(&PivotModelCourses.Title).Limit(1)
				}).
					Find(filtered, owner.ID)
				require.NoError(t, err)
				require.Len(t, got.Grades, 1)
				require.Equal(t, "visible", got.Grades[0].Title)

				count, err := db.Students.Query().
					JoinMany(&PivotModelStudents.Grades).
					Count(filtered)
				require.NoError(t, err)
				require.EqualValues(t, 1, count)

				joined := db.Grades.Query().
					JoinOn[pivotModelStudent](ant.EqCol(&PivotModelGrades.StudentID, &PivotModelStudents.ID))
				found, err = joined.Where(ant.Has(&PivotModelStudents.Grades, hidden)).
					Exists(filtered)
				require.NoError(t, err)
				require.False(t, found)

				found, err = joined.Where(ant.Has(&PivotModelStudents.Grades)).Exists(filtered)
				require.NoError(t, err)
				require.True(t, found)
			})
		}
	})
}

func TestConformanceManyToManyThroughModel(t *testing.T) {
	// EnsureCreated builds the modelled join table from its struct, which is
	// the path under fix; the database-backed EnsureCreated suite runs on
	// PostgreSQL (the migration engine is PostgreSQL-only).
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[pivotModelDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		ann := &pivotModelStudent{Name: "Ann"}
		math := &pivotModelCourse{Title: "Math"}

		require.NoError(t, db.Students.Insert(ctx, ann))
		require.NoError(t, db.Courses.Insert(ctx, math))
		require.NotZero(t, ann.ID)
		require.NotZero(t, math.ID)

		// The first Link writes the pair together with the join model's
		// NOT NULL timestamp and key columns.
		require.NoError(t, ant.Link(ctx, db, ann, &PivotModelStudents.Grades, math))

		grades, err := db.Grades.NoTracking().All(ctx)
		require.NoError(t, err)
		require.Len(t, grades, 1)
		require.Equal(t, ann.ID, grades[0].StudentID)
		require.Equal(t, math.ID, grades[0].CourseID)
		require.NotZero(t, grades[0].ID, "Link must assign the join model's key")
		require.False(t, grades[0].CreatedAt.IsZero(), "Link must stamp CreatedAt like an Insert")
		require.False(t, grades[0].UpdatedAt.IsZero(), "Link must stamp UpdatedAt like an Insert")

		// Repeating the same Link is harmless: the pair carries a unique key.
		for range 3 {
			require.NoError(t, ant.Link(ctx, db, ann, &PivotModelStudents.Grades, math))
		}

		pairCount, err := db.Grades.Where(
			ant.Eq(&PivotModelGrades.StudentID, ann.ID),
			ant.Eq(&PivotModelGrades.CourseID, math.ID),
		).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, pairCount, "a repeated Link must not duplicate the pair")

		// A second target gets its own join row, and repeating that Link is
		// idempotent too.
		art := &pivotModelCourse{Title: "Art"}
		require.NoError(t, db.Courses.Insert(ctx, art))
		require.NoError(t, ant.Link(ctx, db, ann, &PivotModelStudents.Grades, art))
		require.NoError(t, ant.Link(ctx, db, ann, &PivotModelStudents.Grades, art))

		studentCount, err := db.Grades.Where(
			ant.Eq(&PivotModelGrades.StudentID, ann.ID),
		).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, studentCount, "each distinct pair gets exactly one join row")
	})
}

// A modelled join table with a bare string primary key and no generator or
// default must fail with ErrZeroKey, like an Insert of the same model: without
// the check the empty key inserts once and then makes every later distinct pair
// hit the primary key, where the target-less ON CONFLICT DO NOTHING silently
// drops the row.
type pivotStringOwner struct {
	ant.Base
	Name  string
	Links []pivotStringTarget
}

func (pivotStringOwner) Configure(b *ant.ModelBuilder[pivotStringOwner]) {
	b.Table("pivot_string_owners")

	b.ManyToMany(&PivotStringOwners.Links).
		Through("pivot_string_joins").
		PivotColumns("owner_id", "target_id")
}

type pivotStringTarget struct {
	ant.Base
	Title string
}

func (pivotStringTarget) Configure(b *ant.ModelBuilder[pivotStringTarget]) {
	b.Table("pivot_string_targets")
}

type pivotStringJoin struct {
	ID       string
	OwnerID  int64
	TargetID int64
}

func (pivotStringJoin) Configure(b *ant.ModelBuilder[pivotStringJoin]) {
	b.Table("pivot_string_joins")
}

var (
	PivotStringOwners  = ant.Fields[pivotStringOwner]()
	PivotStringTargets = ant.Fields[pivotStringTarget]()
)

type pivotStringDB struct {
	ant.Context
	Owners  ant.Table[pivotStringOwner]
	Targets ant.Table[pivotStringTarget]
	Joins   ant.Table[pivotStringJoin]
}

func TestConformanceManyToManyThroughModelZeroKey(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[pivotStringDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		owner := &pivotStringOwner{Name: "o"}
		tgt := &pivotStringTarget{Title: "t"}

		require.NoError(t, db.Owners.Insert(ctx, owner))
		require.NoError(t, db.Targets.Insert(ctx, tgt))

		err = ant.Link(ctx, db, owner, &PivotStringOwners.Links, tgt)
		require.ErrorIs(t, err, ant.ErrZeroKey)
	})
}

// D3 regression: on SQLite a default-tagged join column must be omitted from
// the pivot insert (the renderer refuses DEFAULT in a VALUES list), and the
// table default must fill it. Hand-written DDL stands in for the schema the
// fixed EnsureCreated emits; the database-backed EnsureCreated path is
// PostgreSQL-only.
func TestConformanceManyToManyThroughModelDefaultsSQLite(t *testing.T) {
	testdb.ForOnly(t, []string{"sqlite"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		ddl := `
CREATE TABLE pivot_sqlite_owners (id INTEGER PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE pivot_sqlite_targets (id INTEGER PRIMARY KEY, title TEXT NOT NULL);
CREATE TABLE pivot_sqlite_joins (
	id INTEGER PRIMARY KEY,
	owner_id INTEGER NOT NULL,
	target_id INTEGER NOT NULL,
	role TEXT NOT NULL DEFAULT 'member',
	UNIQUE (owner_id, target_id)
)`

		_, err := target.DB.ExecContext(ctx, ddl)
		require.NoError(t, err)

		db, err := ant.Open[pivotSQLiteDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		owner := &pivotSQLiteOwner{Name: "o"}
		tgt := &pivotSQLiteTarget{Title: "t"}

		require.NoError(t, db.Owners.Insert(ctx, owner))
		require.NoError(t, db.Targets.Insert(ctx, tgt))

		require.NoError(t, ant.Link(ctx, db, owner, &PivotSQLiteOwners.Links, tgt))
		require.NoError(t, ant.Link(ctx, db, owner, &PivotSQLiteOwners.Links, tgt))

		var (
			role string
			rows int
		)

		require.NoError(t, target.DB.QueryRowContext(
			ctx,
			`SELECT role, count(*) FROM pivot_sqlite_joins WHERE owner_id = ? AND target_id = ? GROUP BY role`,
			owner.ID,
			tgt.ID,
		).Scan(&role, &rows))

		require.Equal(t, "member", role)
		require.Equal(t, 1, rows)
	})
}

type pivotSQLiteOwner struct {
	ID    int64
	Name  string
	Links []pivotSQLiteTarget
}

func (pivotSQLiteOwner) Configure(b *ant.ModelBuilder[pivotSQLiteOwner]) {
	b.Table("pivot_sqlite_owners")

	b.ManyToMany(&PivotSQLiteOwners.Links).
		Through("pivot_sqlite_joins").
		PivotColumns("owner_id", "target_id")
}

type pivotSQLiteTarget struct {
	ID    int64
	Title string
}

func (pivotSQLiteTarget) Configure(b *ant.ModelBuilder[pivotSQLiteTarget]) {
	b.Table("pivot_sqlite_targets")
}

type pivotSQLiteJoin struct {
	ID       int64
	OwnerID  int64
	TargetID int64
	Role     string `ant:"default='member'"`
}

func (pivotSQLiteJoin) Configure(b *ant.ModelBuilder[pivotSQLiteJoin]) {
	b.Table("pivot_sqlite_joins")
}

var PivotSQLiteOwners = ant.Fields[pivotSQLiteOwner]()

type pivotSQLiteDB struct {
	ant.Context
	Owners  ant.Table[pivotSQLiteOwner]
	Targets ant.Table[pivotSQLiteTarget]
	Joins   ant.Table[pivotSQLiteJoin]
}

// #296 review: SyncLinks and Toggle reach the same modelled-join insert path
// as Link (pivotInsert with the join model), so each needs a case that asserts
// the join model's own columns are filled, not just the pair.
func TestConformanceManyToManyThroughModelSyncAndToggle(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		db, err := ant.Open[pivotModelDB](ctx, target.Dialect, target.DSN, ant.WithTracking(false))
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		ann := &pivotModelStudent{Name: "Ann"}
		math := &pivotModelCourse{Title: "Math"}
		art := &pivotModelCourse{Title: "Art"}
		music := &pivotModelCourse{Title: "Music"}

		require.NoError(t, db.Students.Insert(ctx, ann))
		require.NoError(t, db.Courses.Insert(ctx, math, art, music))

		gradesFor := func(studentID int64) []*pivotModelGrade {
			rows, err := db.Grades.NoTracking().Where(
				ant.Eq(&PivotModelGrades.StudentID, studentID),
			).All(ctx)
			require.NoError(t, err)

			return rows
		}

		t.Run("SyncLinks makes the modelled pair set exact", func(t *testing.T) {
			require.NoError(t, ant.Link(ctx, db, ann, &PivotModelStudents.Grades, math))
			require.NoError(t, ant.SyncLinks(ctx, db, ann, &PivotModelStudents.Grades, math, art))

			rows := gradesFor(ann.ID)
			require.Len(t, rows, 2)

			pairs := map[int64]bool{}

			for _, g := range rows {
				pairs[g.CourseID] = true
				require.NotZero(t, g.ID, "SyncLinks must assign the join model key")

				require.False(
					t,
					g.CreatedAt.IsZero(),
					"SyncLinks must stamp the join model CreatedAt",
				)

				require.False(
					t,
					g.UpdatedAt.IsZero(),
					"SyncLinks must stamp the join model UpdatedAt",
				)
			}

			require.True(t, pairs[math.ID])
			require.True(t, pairs[art.ID])

			// An empty target list removes every pair for the owner.
			require.NoError(t, ant.SyncLinks(ctx, db, ann, &PivotModelStudents.Grades))
			require.Empty(t, gradesFor(ann.ID))
		})

		t.Run("Toggle adds and removes modelled pairs", func(t *testing.T) {
			require.NoError(t, ant.Link(ctx, db, ann, &PivotModelStudents.Grades, math))
			require.NoError(t, ant.Toggle(ctx, db, ann, &PivotModelStudents.Grades, math, art))

			rows := gradesFor(ann.ID)
			require.Len(t, rows, 1)

			require.Equal(
				t,
				art.ID,
				rows[0].CourseID,
				"Toggle removes the linked math pair and adds the art pair",
			)

			require.NotZero(t, rows[0].ID)

			require.False(
				t,
				rows[0].CreatedAt.IsZero(),
				"Toggle must stamp the join model CreatedAt",
			)

			require.NoError(t, ant.Toggle(ctx, db, ann, &PivotModelStudents.Grades, art))
			require.Empty(t, gradesFor(ann.ID))
		})
	})
}

// The tracked SaveChanges path (pivotChange.run in track_unit.go) must insert
// through the modelled join too, filling its key and timestamps, and must
// remove pivots for relations detached from the tracked slice (#296).
func TestConformanceManyToManyThroughModelTrackedSave(t *testing.T) {
	testdb.ForOnly(t, []string{"postgres"}, func(t *testing.T, target testdb.Target) {
		ctx := t.Context()

		// Tracking stays enabled (the default) so ant.Session reconciles the
		// loaded relation slice through pivotChange.
		db, err := ant.Open[pivotModelDB](ctx, target.Dialect, target.DSN)
		require.NoError(t, err)
		t.Cleanup(func() { db.Close() })

		require.NoError(t, db.EnsureCreated(ctx))

		ann := &pivotModelStudent{Name: "Ann"}
		math := &pivotModelCourse{Title: "Math"}
		art := &pivotModelCourse{Title: "Art"}
		music := &pivotModelCourse{Title: "Music"}

		require.NoError(t, db.Students.Insert(ctx, ann))
		require.NoError(t, db.Courses.Insert(ctx, math, art, music))

		require.NoError(t, ant.SyncLinks(ctx, db, ann, &PivotModelStudents.Grades, math, art))

		session := ant.Session(db)
		got, err := session.Students.Include(
			&PivotModelStudents.Grades,
			func(q *ant.Query[pivotModelCourse]) *ant.Query[pivotModelCourse] {
				return q.OrderBy(&PivotModelCourses.Title)
			},
		).Find(ctx, ann.ID)
		require.NoError(t, err)
		require.Len(t, got.Grades, 2)

		// Replace the tracked set: keep Math, drop Art, add Music.
		got.Grades = []pivotModelCourse{*math, *music}

		require.NoError(t, session.SaveChanges(ctx))

		rows, err := db.Grades.NoTracking().Where(
			ant.Eq(&PivotModelGrades.StudentID, ann.ID),
		).All(ctx)
		require.NoError(t, err)
		require.Len(t, rows, 2)

		pairs := map[int64]bool{}

		for _, g := range rows {
			pairs[g.CourseID] = true
			require.NotZero(t, g.ID, "tracked SaveChanges must assign the join model key")
			require.False(t, g.CreatedAt.IsZero(), "tracked pivot insert must stamp CreatedAt")
			require.False(t, g.UpdatedAt.IsZero(), "tracked pivot insert must stamp UpdatedAt")
		}

		require.True(t, pairs[math.ID])
		require.True(t, pairs[music.ID])
		require.False(t, pairs[art.ID], "the detached Art pivot must be removed")

		// Removing a link never deletes the target course.
		artCount, err := db.Courses.Where(ant.Eq(&PivotModelCourses.ID, art.ID)).Count(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, artCount)
	})
}
