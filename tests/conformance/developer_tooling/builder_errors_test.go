package developer_tooling

import (
	"errors"
	"strings"
	"testing"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

// Builder errors must reach the terminal call, ahead of ErrNotImplemented.
func TestBuilderErrorsSurfaceAtTerminal(t *testing.T) {
	var (
		users ant.Table[fixture.User]
		posts ant.Table[fixture.Post]
	)

	x := 5
	ctx := t.Context()

	cases := []struct {
		name string
		run  func() error
		want error
		// says is what the error names, when it names a field: a chain is not
		// bisected to find which one it was (#166).
		says string
	}{
		{
			"non-probe condition",
			func() error {
				//antvet:ignore not a probe, on purpose: the test checks the error
				_, err := users.Where(ant.Gt(&x, 3)).All(ctx)

				return err
			},
			ant.ErrNotProbe,
			"",
		},
		{
			"wrong model condition",
			func() error {
				//antvet:ignore another model's probe, on purpose: the test checks the error
				_, err := posts.Where(ant.Gt(&fixture.Users.Age, 18)).All(ctx)

				return err
			},
			ant.ErrWrongModel,
			"User.Age in a query of Post",
		},
		{
			"wrong model nested in Or",
			func() error {
				//antvet:ignore another model's probe in Or, on purpose: the test checks the error
				_, err := posts.Where(ant.Or(ant.Eq(&fixture.Posts.Published, true), ant.Gt(&fixture.Users.Age, 18))).
					All(ctx)

				return err
			},
			ant.ErrWrongModel,
			"User.Age in a query of Post",
		},
		{
			"wrong model order",
			func() error {
				//antvet:ignore another model's field, on purpose: the test checks the error
				_, err := posts.OrderBy(&fixture.Users.Name).All(ctx)

				return err
			},
			ant.ErrWrongModel,
			"User.Name in a query of Post",
		},
		{
			"wrong model assignment",
			func() error {
				//antvet:ignore another model's field, on purpose: the test checks the error
				_, err := posts.Where().Update(ctx, ant.Set(&fixture.Users.Age, 1))

				return err
			},
			ant.ErrWrongModel,
			"User.Age in a query of Post",
		},
		{
			"non-probe relation",
			func() error {
				var rel []fixture.Post

				//antvet:ignore not a probe, on purpose: the test checks the error
				_, err := users.Include(&rel).All(ctx)

				return err
			},
			ant.ErrNotProbe,
			"",
		},
		{
			"probe of an unjoined model in a join",
			func() error {
				type other struct{ ID int64 }

				o := ant.Fields[other]()
				//antvet:ignore another model's field, on purpose: the test checks the error
				_, err := posts.Join(&fixture.Posts.User).Where(ant.Eq(&o.ID, int64(1))).
					Select(func(p *fixture.Post, u *fixture.User) string { return u.Name }).All(ctx)

				return err
			},
			ant.ErrWrongModel,
			"other.ID in a query of Post, User",
		},
		{
			"relation of an unjoined model",
			func() error {
				//antvet:ignore another model's field, on purpose: the test checks the error
				_, err := posts.Include(&fixture.Users.Posts).All(ctx)

				return err
			},
			ant.ErrWrongModel,
			"User.Posts in a query of Post",
		},
		{
			"error survives Join",
			func() error {
				//antvet:ignore not a probe, on purpose: the test checks the error
				_, err := posts.Where(ant.Gt(&x, 3)).Join(&fixture.Posts.User).
					Select(func(p *fixture.Post, u *fixture.User) string { return u.Name }).All(ctx)

				return err
			},
			ant.ErrNotProbe,
			"",
		},
		{
			"error reaches Each",
			func() error {
				//antvet:ignore not a probe, on purpose: the test checks the error
				for _, err := range users.Where(ant.Gt(&x, 3)).Each(ctx) {
					return err
				}

				return nil
			},
			ant.ErrNotProbe,
			"",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.run()
			if !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}

			if c.says != "" && !strings.Contains(err.Error(), c.says) {
				t.Errorf("err = %v, want it to say %q", err, c.says)
			}
		})
	}
}

func TestValidChainHasNoBuilderErrors(t *testing.T) {
	var posts ant.Table[fixture.Post]

	_, err := posts.
		Join(&fixture.Posts.User).
		Where(ant.Eq(&fixture.Posts.Published, true), ant.Gt(&fixture.Users.Age, 18)).
		OrderBy(&fixture.Users.CreatedAt).
		Select(func(p *fixture.Post, u *fixture.User) string { return p.Title }).
		All(t.Context())
	if !errors.Is(err, ant.ErrNotOpen) || errors.Is(err, ant.ErrWrongModel) {
		t.Errorf("err = %v", err)
	}
}

func TestUnopenedTable(t *testing.T) {
	var users ant.Table[fixture.User]
	if _, err := users.All(t.Context()); !errors.Is(err, ant.ErrNotOpen) {
		t.Errorf("All: %v", err)
	}

	if err := users.Insert(t.Context(), &fixture.User{}); !errors.Is(err, ant.ErrNotOpen) {
		t.Errorf("Insert: %v", err)
	}

	if _, err := users.Find(t.Context(), 1); !errors.Is(err, ant.ErrNotOpen) {
		t.Errorf("Find: %v", err)
	}
}

func TestOpenRejectsTypeWithoutContext(t *testing.T) {
	type notAContext struct{}

	_, err := ant.Open[notAContext](t.Context(), nil, "")
	if !errors.Is(err, ant.ErrNoContext) {
		t.Errorf("err = %v", err)
	}
}
