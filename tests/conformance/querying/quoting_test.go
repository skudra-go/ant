package querying

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/internal/testdb"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func TestConformanceQuoting(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, target testdb.Target) {
		app := fixture.OpenApp(t, target)
		ctx := t.Context()
		tricky := `it's "quoted" ` + "`and`" + ` [bracketed]`
		u := &fixture.User{Name: tricky, Email: strings.Repeat("e", 40) + "@x"}
		require.NoError(t, app.Users.Insert(ctx, u))
		stored, err := app.Users.Where(ant.Eq(&fixture.Users.Name, tricky)).First(ctx)
		require.NoError(t, err)
		require.Equal(t, tricky, stored.Name)
	})
}
