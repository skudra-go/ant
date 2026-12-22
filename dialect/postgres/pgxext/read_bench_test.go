package pgxext_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/internal/exec"
	"github.com/skudra-go/ant/internal/pgfake"
)

type person struct {
	ant.Base
	Name  string
	Email string
	Age   int
	Bio   *string
}

type people struct {
	ant.Context
	People ant.Table[person]
}

func peopleRows(n int) *pgfake.Result {
	r := &pgfake.Result{
		Columns: []pgfake.Column{
			{Name: "id", OID: pgtype.Int8OID},
			{Name: "created_at", OID: pgtype.TimestamptzOID},
			{Name: "updated_at", OID: pgtype.TimestamptzOID},
			{Name: "name", OID: pgtype.TextOID},
			{Name: "email", OID: pgtype.TextOID},
			{Name: "age", OID: pgtype.Int8OID},
			{Name: "bio", OID: pgtype.TextOID},
		},
	}

	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	for i := range n {
		r.Rows = append(r.Rows, []any{
			int64(1000 + i),
			at,
			at,
			"user " + strconv.Itoa(i),
			"user@example.com",
			int64(30),
			nil,
		})
	}

	return r
}

// BenchmarkRead reads through ant on both paths, from a server in this process.
func BenchmarkRead(b *testing.B) {
	for _, size := range []int{1, 1000} {
		result := peopleRows(size)
		server := &pgfake.Server{Answer: func(string) *pgfake.Result { return result }}

		for _, path := range []string{"pgx", "database-sql"} {
			b.Run("rows="+strconv.Itoa(size)+"/"+path, func(b *testing.B) {
				exec.ReadersOff = path == "database-sql"

				defer func() { exec.ReadersOff = false }()

				db, err := ant.Wrap[people](
					postgres.Dialect,
					server.Open(b),
					ant.WithTracking(false),
				)
				if err != nil {
					b.Fatal(err)
				}

				b.ReportAllocs()

				for b.Loop() {
					out, err := db.People.All(context.Background())
					if err != nil || len(out) != size {
						b.Fatal(err, len(out))
					}
				}
			})
		}
	}
}
