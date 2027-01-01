package validate

import (
	"encoding/json"
	"math"
	"regexp"
	"testing"

	"github.com/skudra-go/ant/secure"
)

func check[V any](t *testing.T, rule func(V) error, good, bad V) {
	t.Helper()

	if err := rule(good); err != nil {
		t.Errorf("%v was refused: %v", good, err)
	}

	if rule(bad) == nil {
		t.Errorf("%v was accepted", bad)
	}
}

func TestRules(t *testing.T) {
	check(t, Required[string](), "x", "")
	check(t, Required[int](), 1, 0)
	check(t, Required[secure.Value[string]](), secure.New("x"), secure.New(""))
	check(t, Required[secure.Exact[string]](), secure.NewExact("x"), secure.NewExact(""))

	var empty secure.Value[string]
	if err := json.Unmarshal([]byte(`""`), &empty); err != nil {
		t.Fatal(err)
	}

	if err := Required[secure.Value[string]]()(empty); err == nil {
		t.Error("JSON empty string was accepted")
	}

	var body struct{ SSN secure.Value[string] }

	if err := json.Unmarshal([]byte(`{"SSN": ""}`), &body); err != nil {
		t.Fatal(err)
	}

	if err := Required[secure.Value[string]]()(body.SSN); err == nil {
		t.Error("JSON SSN empty string was accepted")
	}

	check(t, MinLength(2), "ab", "a")
	check(t, MaxLength(2), "ää", "äää")
	check(t, Range(1, 3), 3, 4)
	check(t, OneOf("a", "b"), "b", "c")
	check(t, Matches(regexp.MustCompile(`^\d+$`)), "12", "a")
	check(t, Email, "a@example.com", "nope")
	check(t, All(MinLength(1), MaxLength(2)), "a", "abc")
}

func TestRangeRejectsNaN(t *testing.T) {
	check(t, Range(0.0, 1.0), 0.5, math.NaN())
	check(t, Range(math.Inf(-1), math.Inf(1)), 0.5, math.NaN())
}

func TestEmailRejectsDisplayNamesAndComments(t *testing.T) {
	for _, v := range []string{
		"Alice <alice@example.com>",
		"<a@b.co>",
		"a@b.co (hi)",
	} {
		if err := Email(v); err == nil {
			t.Errorf("%q was accepted", v)
		}
	}
}
