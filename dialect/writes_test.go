package dialect_test

import (
	"context"
	"errors"
	"testing"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/qb"
)

// A write whose parts read what it changes is written so that they read it as it
// was. Any other keeps its plain form.
func TestWritesThatReadWhatTheyChange(t *testing.T) {
	items := &qb.TableRef{Name: "items"}
	column := func(name string) qb.Expr { return qb.Column{Table: items, Name: name} }
	is := func(name string, v any) qb.Cond {
		return qb.Compare{Left: column(name), Op: qb.OpEq, Right: qb.Param{Value: v}}
	}

	most := qb.Subquery{
		Select: &qb.Select{
			Columns: []qb.Selected{{Value: qb.Func{Name: "MAX", Args: []qb.Expr{column("a")}}}},
			From:    qb.Source{Table: items},
		},
	}

	inItems := qb.In{
		Left: column("id"),
		Sub: &qb.Select{
			Columns: []qb.Selected{{Value: column("id")}},
			From:    qb.Source{Table: items},
			Where:   []qb.Cond{is("a", 9)},
		},
	}

	update := func(where []qb.Cond, set ...qb.Assignment) qb.Statement {
		return &qb.Update{
			Table: items,
			Set:   set,
			Where: where,
			Keys:  []string{"id"},
		}
	}

	one := []qb.Cond{is("id", 1)}

	for _, tt := range []struct {
		name string
		d    dialect.Dialect
		stmt qb.Statement
		want string
	}{
		{
			"plain values keep their order",
			mysql.Dialect,
			update(
				one,
				qb.Assignment{Column: "a", Value: qb.Param{Value: 1}},
				qb.Assignment{Column: "b", Value: qb.Binary{Left: column("b"), Op: "+", Right: qb.Param{Value: 1}}},
			),
			"UPDATE `items` SET `a` = ?, `b` = (`items`.`b` + ?) WHERE `items`.`id` = ?",
		},
		{
			"a reader goes before what it reads",
			mysql.MariaDB,
			update(
				one,
				qb.Assignment{Column: "a", Value: qb.Param{Value: 1}},
				qb.Assignment{Column: "b", Value: column("a")},
				qb.Assignment{Column: "c", Value: qb.Fragment{SQL: "`B` + 1"}},
			),
			"UPDATE `items` SET `c` = `B` + 1, `b` = `items`.`a`, `a` = ? WHERE `items`.`id` = ?",
		},
		{
			"a string that holds a column's name reads nothing",
			mysql.Dialect,
			update(
				one,
				qb.Assignment{Column: "a", Value: qb.Param{Value: 1}},
				qb.Assignment{Column: "b", Value: qb.Fragment{SQL: "CONCAT('a', items.c)"}},
			),
			"UPDATE `items` SET `a` = ?, `b` = CONCAT('a', items.c) WHERE `items`.`id` = ?",
		},
		{
			"two columns trade places",
			mysql.Dialect,
			update(
				one,
				qb.Assignment{Column: "a", Value: column("b")},
				qb.Assignment{Column: "b", Value: column("a")},
			),
			"UPDATE `items` JOIN (SELECT `items`.`id` AS `ant_k1`, `items`.`a` AS `ant_v2` FROM `items` " +
				"WHERE `items`.`id` = ? LIMIT 18446744073709551615) AS `ant_rows` ON `items`.`id` = `ant_rows`.`ant_k1` " +
				"SET `items`.`a` = `items`.`b`, `items`.`b` = `ant_rows`.`ant_v2`",
		},
		{
			"two columns trade places where SET reads the old row",
			postgres.Dialect,
			update(
				one,
				qb.Assignment{Column: "a", Value: column("b")},
				qb.Assignment{Column: "b", Value: column("a")},
			),
			`UPDATE "items" SET "a" = "items"."b", "b" = "items"."a" WHERE "items"."id" = $1`,
		},
		{
			"a value reads the table",
			mysql.MariaDB,
			update(
				one,
				qb.Assignment{Column: "b", Value: qb.Param{Value: 1}},
				qb.Assignment{Column: "a", Value: most},
			),
			"UPDATE `items` JOIN (SELECT `items`.`id` AS `ant_k1`, (SELECT MAX(`items`.`a`) FROM `items`) AS `ant_v2` " +
				"FROM `items` WHERE `items`.`id` = ? LIMIT 18446744073709551615) AS `ant_rows` " +
				"ON `items`.`id` = `ant_rows`.`ant_k1` SET `items`.`b` = ?, `items`.`a` = `ant_rows`.`ant_v2`",
		},
		{
			"a value reads the table on SQLite",
			sqlite.Dialect,
			update(one, qb.Assignment{Column: "a", Value: most}),
			`UPDATE "items" SET "a" = (SELECT MAX("items"."a") FROM "items") FROM (SELECT 1) AS "ant_rows" ` +
				`WHERE "items"."id" = ?`,
		},
		{
			"a condition reads the table, with a key of two columns",
			mysql.Dialect,
			&qb.Update{
				Table: items,
				Set:   []qb.Assignment{{Column: "a", Value: qb.Param{Value: 1}}},
				Where: []qb.Cond{inItems, qb.Or{}},
				Keys:  []string{"id", "part"},
			},
			"UPDATE `items` JOIN (SELECT `items`.`id` AS `ant_k1`, `items`.`part` AS `ant_k2` FROM `items` " +
				"WHERE `items`.`id` IN (SELECT `items`.`id` FROM `items` WHERE `items`.`a` = ?) AND (CONNECTION_ID() = 0) " +
				"LIMIT 18446744073709551615) AS `ant_rows` ON `items`.`id` = `ant_rows`.`ant_k1` " +
				"AND `items`.`part` = `ant_rows`.`ant_k2` SET `items`.`a` = ?",
		},
		{
			"a condition reads the table on MariaDB, which allows it",
			mysql.MariaDB,
			update([]qb.Cond{inItems}, qb.Assignment{Column: "a", Value: qb.Param{Value: 1}}),
			"UPDATE `items` SET `a` = ? WHERE `items`.`id` IN (SELECT `items`.`id` FROM `items` WHERE `items`.`a` = ?)",
		},
		{
			"a delete whose condition reads the table",
			mysql.Dialect,
			&qb.Delete{Table: items, Where: []qb.Cond{inItems}, Keys: []string{"id"}},
			"DELETE `items` FROM `items` JOIN (SELECT `items`.`id` AS `ant_k1` FROM `items` " +
				"WHERE `items`.`id` IN (SELECT `items`.`id` FROM `items` WHERE `items`.`a` = ?) " +
				"LIMIT 18446744073709551615) AS `ant_rows` ON `items`.`id` = `ant_rows`.`ant_k1`",
		},
		{
			"a delete whose raw condition only qualifies a column",
			mysql.Dialect,
			&qb.Delete{Table: items, Where: []qb.Cond{qb.Fragment{SQL: "items.a > 1"}}, Keys: []string{"id"}},
			"DELETE FROM `items` WHERE (items.a > 1)",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, _, err := tt.d.Render(tt.stmt)
			if err != nil {
				t.Fatal(err)
			}

			if got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

// A statement that is written twice builds each Lazy condition once, and gives it
// to the part it belongs to, though the parts change places.
func TestWritesBuildLazyOnce(t *testing.T) {
	items := &qb.TableRef{Name: "items"}
	builds := 0

	highest := func(column string, above int) qb.Expr {
		return qb.Subquery{
			Select: &qb.Select{
				Columns: []qb.Selected{{
					Value: qb.Func{
						Name: "MAX",
						Args: []qb.Expr{qb.Column{Table: items, Name: column}},
					},
				}},
				From: qb.Source{Table: items},
				Where: []qb.Cond{qb.Lazy{
					Build: func(context.Context) (qb.Cond, error) {
						builds++

						return qb.Compare{
							Left:  qb.Column{Table: items, Name: column},
							Op:    qb.OpGt,
							Right: qb.Param{Value: above},
						}, nil
					},
				}},
			},
		}
	}

	_, args, err := mysql.Dialect.Render(&qb.Update{
		Table: items,
		Set: []qb.Assignment{
			{Column: "a", Value: qb.Param{Value: 1}},
			{Column: "b", Value: highest("a", 2)},
			{Column: "c", Value: highest("b", 3)},
		},
		Keys: []string{"id"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if builds != 2 || len(args) != 3 || args[0] != 2 || args[1] != 3 || args[2] != 1 {
		t.Errorf("built %d times, args %v", builds, args)
	}
}

// ON DUPLICATE KEY UPDATE runs from left to right too, and has no row to join.
func TestUpsertsThatReadWhatTheyChange(t *testing.T) {
	items := &qb.TableRef{Name: "items"}
	column := func(name string) qb.Expr { return qb.Column{Table: items, Name: name} }

	upsert := func(set ...qb.Assignment) qb.Statement {
		return &qb.Insert{
			Table:    items,
			Columns:  []string{"id"},
			Rows:     [][]qb.Expr{{qb.Param{Value: 1}}},
			Conflict: &qb.Conflict{Columns: []string{"id"}, Set: set},
		}
	}

	got, _, err := mysql.Dialect.Render(upsert(
		qb.Assignment{Column: "a", Value: qb.Column{Alias: "excluded", Name: "a"}},
		qb.Assignment{Column: "b", Value: column("a")},
	))
	if err != nil {
		t.Fatal(err)
	}

	want := "INSERT INTO `items` (`id`) VALUES (?) ON DUPLICATE KEY UPDATE `b` = `items`.`a`, `a` = VALUES(`a`)"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	trade := upsert(
		qb.Assignment{Column: "a", Value: column("b")},
		qb.Assignment{Column: "b", Value: column("a")},
	)

	for _, d := range []dialect.Dialect{mysql.Dialect, mysql.MariaDB} {
		if _, _, err := d.Render(trade); !errors.Is(err, ant.ErrUnsupported) {
			t.Errorf("%s: got %v, want ErrUnsupported", d.Name(), err)
		}
	}

	if _, _, err := sqlite.Dialect.Render(trade); err != nil {
		t.Errorf("sqlite: %v", err)
	}
}
