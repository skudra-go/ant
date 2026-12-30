package mysql

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/schema"
)

// A number becomes the UUID that has it in its last digits, and any other change
// to char(36) is left to MySQL. TestNumberedKeyBecomesAUUID runs it.
func TestAlterColumnMakesUUIDsOfNumbers(t *testing.T) {
	for _, c := range []struct {
		from, to, cast string
	}{
		{"int", "char(36)", "SIGNED"},
		{"BIGINT(20)", "char(36)", "SIGNED"},
		{"bigint unsigned", "char(36)", "UNSIGNED"},
		{"bigint", "varchar(36)", ""},
		{"varchar(36)", "char(36)", ""},
	} {
		t.Run(c.from+" to "+c.to, func(t *testing.T) {
			got, err := impl{}.Migrations().Statements(schema.AlterColumn{
				Table: schema.Ref{Name: "hooks"},
				From:  &schema.Column{Name: "v", Type: c.from},
				To:    &schema.Column{Name: "v", Type: c.to},
			})
			require.NoError(t, err)

			want := []string{"ALTER TABLE `hooks` MODIFY COLUMN `v` " + c.to + " NOT NULL"}

			if c.cast != "" {
				digits := "LPAD(HEX(CAST(`v` AS " + c.cast + ")), 16, '0')"

				want = append(
					want,
					"UPDATE `hooks` SET `v` = LOWER(CONCAT('00000000-0000-0000-', LEFT("+
						digits+", 4), '-', RIGHT("+digits+", 12)))",
				)
			}

			require.Equal(t, want, got)
		})
	}
}
