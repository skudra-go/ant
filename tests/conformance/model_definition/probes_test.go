package model_definition

import (
	"testing"

	"github.com/skudra-go/ant/internal/meta"
	"github.com/skudra-go/ant/tests/conformance/fixture"
)

func columnOf[V any](t *testing.T, field *V) string {
	t.Helper()

	ref, ok := meta.Resolve(field)
	if !ok || ref.Field == nil {
		t.Fatalf("not a column: %+v", ref)
	}

	return ref.Model.Table.Name + "." + ref.Field.Column
}

func TestProbeMapsUser(t *testing.T) {
	for want, got := range map[string]string{
		"users.id":         columnOf(t, &fixture.Users.ID),
		"users.created_at": columnOf(t, &fixture.Users.CreatedAt),
		"users.updated_at": columnOf(t, &fixture.Users.UpdatedAt),
		"users.name":       columnOf(t, &fixture.Users.Name),
		"users.email":      columnOf(t, &fixture.Users.Email),
		"users.age":        columnOf(t, &fixture.Users.Age),
		"users.bio":        columnOf(t, &fixture.Users.Bio),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestProbeMapsPost(t *testing.T) {
	for want, got := range map[string]string{
		"posts.id":        columnOf(t, &fixture.Posts.ID),
		"posts.user_id":   columnOf(t, &fixture.Posts.UserID),
		"posts.title":     columnOf(t, &fixture.Posts.Title),
		"posts.published": columnOf(t, &fixture.Posts.Published),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestProbeMapsRelations(t *testing.T) {
	if ref, ok := meta.Resolve(&fixture.Users.Posts); !ok || ref.Relation == nil {
		t.Errorf("Posts: %+v", ref)
	}

	if ref, ok := meta.Resolve(&fixture.Posts.User); !ok || ref.Relation == nil {
		t.Errorf("User: %+v", ref)
	}
}
