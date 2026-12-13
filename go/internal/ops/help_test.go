package ops

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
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
		// #7420 expands Go's permissions. Keep the released Rust capture
		// intact and compare both complete pages with just that rule changed.
		if path == "squad cron" {
			const old = "Writes require the recorded user or the squad's lead. Change announcements are best effort."
			const revised = "Members can add, edit, pause, resume and remove their own jobs. Only the recorded user or squad lead can manage other jobs, reassign jobs or send now. The lead is notified of member changes when possible."
			page.Stdout = strings.Replace(page.Stdout, old, revised, 1)
			page.Color = strings.Replace(page.Color, old, revised, 1)
		}
		if got := c.Help(clistyle.Terminal{}); got != page.Stdout {
			t.Errorf("%q plain:\n--- got\n%s\n--- want\n%s", path, got, page.Stdout)
		}
		if got := c.Help(clistyle.Terminal{Depth: clistyle.ANSI16}); got != page.Color {
			t.Errorf("%q color:\n--- got\n%q\n--- want\n%q", path, got, page.Color)
		}
	}
}

// skill show admits exactly the authored references.
func TestSkillReferencesMatchTheAuthoredSkill(t *testing.T) {
	entries, err := os.ReadDir("../../../extensions/tmt-ops/skills/tmt-ops/references")
	if err != nil {
		t.Fatal(err)
	}
	var authored []string
	for _, entry := range entries {
		authored = append(authored, strings.TrimSuffix(entry.Name(), ".md"))
	}
	indexed := append([]string(nil), skillReferences...)
	sort.Strings(authored)
	sort.Strings(indexed)
	if !slices.Equal(authored, indexed) {
		t.Errorf("authored %v, indexed %v", authored, indexed)
	}
}
