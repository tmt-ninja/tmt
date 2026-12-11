package ops

import (
	"strings"
	"testing"
)

type mapRow map[string]string

func (r mapRow) Value(field string) (string, bool) { v, ok := r[field]; return v, ok }

// Ports filter.rs tests.
func TestFiltersMatchAndRejectLikeNative(t *testing.T) {
	must := func(text string) *Filter {
		f, problem := ParseFilter(text)
		if problem != "" {
			t.Fatalf("%q: %s", text, problem)
		}
		return f
	}
	f := must("pending or state = blocked and not presence = offline")
	for row, want := range map[*mapRow]bool{
		{"pending": "approve"}:                      true,
		{"state": "blocked", "presence": "active"}:  true,
		{"state": "blocked", "presence": "offline"}: false,
		{"state": "working"}:                        false,
	} {
		if f.Matches(*row) != want {
			t.Errorf("%v != %v", *row, want)
		}
	}
	g := must("(pending or state = blocked) and presence != offline")
	if g.Matches(mapRow{"pending": "x", "presence": "offline"}) || !g.Matches(mapRow{"pending": "x"}) {
		t.Error("grouped")
	}
	q := must(`task = "rotate \"session\" tokens"`)
	if !q.Matches(mapRow{"task": `rotate "session" tokens`}) || q.Matches(mapRow{"task": `Rotate "session" tokens`}) {
		t.Error("quoted")
	}
	if must("pending").Matches(mapRow{"pending": ""}) {
		t.Error("empty is absent")
	}
	if !must("pr_link = https://example.com/pull/4").Matches(mapRow{"pr_link": "https://example.com/pull/4"}) {
		t.Error("link word")
	}
	for _, text := range []string{"", "state =", "= x", "(state", "state)", "and", "a or", "not", "state ! x", "\"unterminated", "a = \"\\n\"", "a $ b", "a b",
		strings.Repeat("(", 40) + "a" + strings.Repeat(")", 40), strings.Repeat("not ", 40) + "a", strings.Repeat("a or ", 300)} {
		if _, problem := ParseFilter(text); problem == "" {
			t.Errorf("%q parsed", text)
		}
	}
	if _, problem := ParseFilter("a b"); problem != "unexpected 'b'" {
		t.Errorf("message = %q", problem)
	}
}
