package relations

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/features/fixture"
)

// A join table holding data of its own is a model, as the many-to-many page
// says ("Keep data on the join table"), and it is registered like any other
// table. It gets the timestamps its embedded Base asks for, and they are NOT
// NULL, so Link has to fill what an insert of the model fills. The pair also
// gets a unique key, so repeating a Link stays harmless.
type Grade struct {
	ant.Base
	StudentID int64
	CourseID  int64
	Mark      int
}

type GradeStudent struct {
	ID     int64
	Name   string
	Grades []GradeCourse
}

func (GradeStudent) Configure(b *ant.ModelBuilder[GradeStudent]) {
	b.ManyToMany(&GradeStudents.Grades).
		Through("grades").
		PivotColumns("student_id", "course_id")
}

type GradeCourse struct {
	ID    int64
	Title string
}

type GradeDB struct {
	ant.Context
	GradeStudents ant.Table[GradeStudent]
	GradeCourses  ant.Table[GradeCourse]
	Grades        ant.Table[Grade]
}

var (
	GradeStudents = ant.Fields[GradeStudent]()
	GradeCourses  = ant.Fields[GradeCourse]()
)

func TestManyToManyThroughAModel(t *testing.T) {
	fixture.Each(t, func(t *testing.T, target testdb.Target) {
		db := fixture.Open[GradeDB](t, target)
		ctx := t.Context()
		require.NoError(t, db.EnsureCreated(ctx))

		ann := &GradeStudent{Name: "Ann"}
		math := &GradeCourse{Title: "Math"}

		require.NoError(t, db.GradeStudents.Insert(ctx, ann))
		require.NoError(t, db.GradeCourses.Insert(ctx, math))

		count := func(t *testing.T) int {
			t.Helper()

			rows, err := ant.Raw[int](
				db,
				`SELECT count(*) FROM grades WHERE student_id = ? AND course_id = ?`,
				ann.ID,
				math.ID,
			).First(ctx)
			require.NoError(t, err)

			return *rows
		}

		t.Run("Link writes the pair and the columns the model needs", func(t *testing.T) {
			require.NoError(t, ant.Link(ctx, db, ann, &GradeStudents.Grades, math))
			require.Equal(t, 1, count(t))
		})

		t.Run("repeating a Link is harmless", func(t *testing.T) {
			for range 3 {
				require.NoError(t, ant.Link(ctx, db, ann, &GradeStudents.Grades, math))
			}

			require.Equal(t, 1, count(t))
		})
	})
}
