package ops

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// testdata/help_native.json holds every `tmt ops ... -h` page of the
// released tmt-ops 0.1.0-alpha.382, captured with a private HOME and
// TMT_HOME and no Core, plain and with CLICOLOR_FORCE=1.
func TestHelpMatchesNativePages(t *testing.T) {
	raw, err := os.ReadFile("testdata/help_native.json")
	if err != nil {
		t.Fatal(err)
	}
	var pages map[string]struct {
		Exit   int    `json:"exit"`
		Stdout string `json:"stdout"`
		Color  string `json:"color"`
	}
	if err := json.Unmarshal(raw, &pages); err != nil {
		t.Fatal(err)
	}
	root := Grammar("0.1.0-dev")
	for path, page := range pages {
		var names []string
		if path != "" {
			names = strings.Split(path, " ")
		}
		c := root.path(names...)
		if c == nil {
			t.Errorf("%q: no command", path)
			continue
		}
		if got := c.Help(clistyle.Terminal{}); got != page.Stdout {
			t.Errorf("%q plain:\n--- got\n%s\n--- want\n%s", path, got, page.Stdout)
		}
		if got := c.Help(clistyle.Terminal{Depth: clistyle.ANSI16}); got != page.Color {
			t.Errorf("%q color:\n--- got\n%q\n--- want\n%q", path, got, page.Color)
		}
	}
}

// The embedded skill is the authored tmt-ops skill, byte for byte.
func TestEmbeddedSkillMatchesAuthoredSkill(t *testing.T) {
	for _, name := range append([]string{""}, skillReferences...) {
		path := "../../../extensions/tmt-ops/skills/tmt-ops/SKILL.md"
		if name != "" {
			path = "../../../extensions/tmt-ops/skills/tmt-ops/references/" + name + ".md"
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := skillText(name); got != string(want) {
			t.Errorf("skill %q differs from %s", name, path)
		}
	}
	entries, err := os.ReadDir("../../../extensions/tmt-ops/skills/tmt-ops/references")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(skillReferences) {
		t.Errorf("authored references = %d, indexed = %d", len(entries), len(skillReferences))
	}
}
