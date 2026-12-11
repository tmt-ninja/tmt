package ops

import (
	"math"
	"strings"
	"testing"
)

func readStatesText(t *testing.T, text string, layout Layout) (*States, *SquadError) {
	t.Helper()
	document, err := ParseTOML(text)
	if err != nil {
		t.Fatal(err)
	}
	squad, _ := TableLike(document.Get("squad"))
	table, _ := TableLike(squad.Get("x"))
	return readStates(table, "x", layout)
}

func ptr(s string) *string { return &s }

// Ports of config/states.rs tests.
func TestGlobMatchesScalarsWithoutBacktracking(t *testing.T) {
	for _, c := range []struct {
		pattern, text string
		want          bool
	}{{"*", "", true}, {"a**b", "ab", true}, {"a*b", "axyb", true}, {"a*b", "axybc", false}, {"?", "é", true}, {"?", "", false}, {"?", "ab", false}, {"a.b", "a.b", true}, {"a.b", "axb", false}, {"[ab]", "a", false}, {"blocked*", "blocked", true}, {"blocked*", "Blocked-on-ci", false}, {"*a*a*b", "aaaaaac", false}} {
		if newGlob(c.pattern, false).matches(c.text) != c.want {
			t.Errorf("%q %q", c.pattern, c.text)
		}
	}
	if !newGlob("Ä?*", true).matches("äİrest") || !newGlob("İ", true).matches("İ") || newGlob("İ", true).matches("i") {
		t.Error("ignore case")
	}
	if newGlob(strings.Repeat("*a", 127)+"b", false).matches(strings.Repeat("a", 100_000)) || !newGlob(strings.Repeat("?", 256), false).matches(strings.Repeat("x", 256)) {
		t.Error("bounds")
	}
	for _, prefix := range []int{63, 64, 127, 128, 254} {
		g := newGlob(strings.Repeat("a", prefix)+"*?", false)
		if !g.matches(strings.Repeat("a", prefix)+"xyz") || g.matches(strings.Repeat("a", prefix)) {
			t.Errorf("prefix %d", prefix)
		}
	}
}

func TestExactAndPresetWinThenFirstPatternThenDefault(t *testing.T) {
	states, err := readStatesText(t, `
[squad.x.states]
blocked = { color = "red", sort = 7 }
custom = { color = "dim" }
empty = {}
[[squad.x.state_patterns]]
match = "blocked*"
color = "blocked"
sort = 0
[[squad.x.state_patterns]]
match = "*"
color = "accent"
sort = 1
`, LayoutCrew)
	if err != nil {
		t.Fatal(err)
	}
	color := func(s *string) string { c, _ := states.Color(s); return c }
	if color(ptr("blocked")) != "red" || !states.Rank(ptr("idle")).Less(states.Rank(ptr("blocked"))) || color(ptr("working")) != "working" ||
		color(ptr("blocked-on-ci")) != "blocked" || states.Rank(ptr("blocked-on-ci")) != (Rank{0, false, math.MaxInt}) ||
		color(ptr("custom")) != "dim" || states.Rank(ptr("custom")) != defaultRank || color(ptr("empty")) != "" ||
		states.Rank(ptr("empty")) != defaultRank || color(ptr("other")) != "accent" || color(nil) != "" {
		t.Fatal("resolution")
	}
	insensitive, _ := readStatesText(t, "[[squad.x.state_patterns]]\nmatch = 'Blocked*'\ncolor = 'amber'\nignore_case = true\n", LayoutMinimal)
	if c, _ := insensitive.Color(ptr("blocked-on-ci")); c != "amber" || insensitive.Rank(ptr("blocked-on-ci")) != defaultRank {
		t.Fatal("insensitive")
	}
	if _, ok := insensitive.Color(ptr("other")); ok {
		t.Fatal("other")
	}
}

func TestStateValidationNamesEachBadSetting(t *testing.T) {
	for _, c := range [][2]string{{"match = ''\ncolor = 'dim'", "match"}, {"match = 4\ncolor = 'dim'", "match"}, {"match = '*'", "color"}, {"match = '*'\ncolor = 'pink'", "color"}, {"match = '*'\ncolor = 4", "color"}, {"match = '*'\ncolor = 'dim'\nsort = 1000", "sort"}, {"match = '*'\ncolor = 'dim'\nsort = -1", "sort"}, {"match = '*'\ncolor = 'dim'\nsort = 'first'", "sort"}, {"match = '*'\ncolor = 'dim'\nignore_case = 1", "ignore_case"}, {"match = '*'\ncolor = 'dim'\nlabel = 'alias'", "label"}} {
		_, err := readStatesText(t, "[[squad.x.state_patterns]]\nmatch = 'valid'\ncolor = 'dim'\n[[squad.x.state_patterns]]\n"+c[0]+"\n", LayoutCrew)
		if err == nil || err.Code != "SQUAD_CONFIG_INVALID" || !strings.Contains(err.Message, "squad.x.state_patterns[1]."+c[1]) {
			t.Errorf("%q: %v", c[0], err)
		}
	}
	one := "[[squad.x.state_patterns]]\nmatch = '*'\ncolor = 'dim'\n"
	if _, err := readStatesText(t, strings.Repeat(one, 64), LayoutCrew); err != nil {
		t.Fatal(err)
	}
	if _, err := readStatesText(t, strings.Repeat(one, 65), LayoutCrew); err == nil || !strings.Contains(err.Message, "at most 64") {
		t.Fatal(err)
	}
	if _, err := readStatesText(t, "[[squad.x.state_patterns]]\nmatch = '"+strings.Repeat("é", 129)+"'\ncolor = 'dim'\n", LayoutCrew); err == nil || !strings.Contains(err.Message, "state_patterns[0].match") {
		t.Fatal(err)
	}
	if _, err := readStatesText(t, "[squad.x]\nstate_patterns = '*'\n", LayoutCrew); err == nil || !strings.Contains(err.Message, "squad.x.state_patterns") {
		t.Fatal(err)
	}
}
