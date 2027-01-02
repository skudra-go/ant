package ant

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant/internal/valuer"
)

// The decimal type Values casts to keeps every digit the database has, and moves
// the point from where a decimal column has it only as far as the rows need.
func TestDecimalHolding(t *testing.T) {
	for _, c := range []struct {
		database        string
		whole, fraction int
		want            string
	}{
		{"sqlite", 40, 40, "numeric"},
		{"mysql", 3, 1, "decimal(65,30)"},
		{"mysql", 40, 1, "decimal(65,25)"},
		{"mysql", 65, 0, "decimal(65,0)"},
		{"mysql", 66, 0, ""},
		{"mysql", 1, 31, ""},
		{"mysql", 36, 30, ""},
		{"mariadb", 3, 1, "decimal(65,30)"},
		{"mariadb", 1, 38, "decimal(65,38)"},
		{"mariadb", 1, 39, ""},
		{"sqlserver", 3, 1, "decimal(38,18)"},
		{"sqlserver", 20, 18, "decimal(38,18)"},
		{"sqlserver", 21, 1, "decimal(38,17)"},
		{"sqlserver", 3, 35, "decimal(38,35)"},
		{"sqlserver", 21, 18, ""},
	} {
		got, err := valuer.DecimalType(c.database, c.whole, c.fraction)
		require.Equal(t, c.want, got, "%+v", c)
		require.Equal(t, c.want == "", err != nil, "%+v", c)
	}

	// A dialect of somebody else's is left as it was.
	got, err := valuer.DecimalType("other", 3, 1)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestDecimalDigits(t *testing.T) {
	for text, want := range map[string][2]int{
		"0":      {0, 0},
		"-10.50": {2, 1},
		"0.001":  {0, 3},
		"007":    {1, 0},
		".5":     {0, 1},
	} {
		whole, fraction, ok := valuer.DecimalDigits(text)
		require.True(t, ok, text)
		require.Equal(t, want, [2]int{whole, fraction}, text)
	}

	for _, text := range []string{"", "-", ".", "1e5", "NaN", "$1", "1.2.3"} {
		_, _, ok := valuer.DecimalDigits(text)
		require.False(t, ok, text)
	}
}
