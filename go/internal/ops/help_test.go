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
			const revised = "Jobs send normal messages by default. Set routine checks to low so Digest can deliver them with other work. Members can add, edit, pause, resume and remove their own jobs in their own squad. Other members' jobs, reassignment, send now and other squads' jobs stay with the recorded user or that squad's lead; a refusal names them. The lead is notified of member changes when possible."
			page.Stdout = strings.Replace(page.Stdout, old, revised, 1)
			page.Color = strings.Replace(page.Color, old, revised, 1)
		}
		page.Stdout = cronPriorityCapture(rankingsCapture(page.Stdout, "", ""), "", "")
		page.Color = cronPriorityCapture(rankingsCapture(page.Color, "\x1b[1m", "\x1b[0m"), "\x1b[1m", "\x1b[0m")
		if got := c.Help(clistyle.Terminal{}); got != page.Stdout {
			t.Errorf("%q plain:\n--- got\n%s\n--- want\n%s", path, got, page.Stdout)
		}
		if got := c.Help(clistyle.Terminal{Depth: clistyle.ANSI16}); got != page.Color {
			t.Errorf("%q color:\n--- got\n%q\n--- want\n%q", path, got, page.Color)
		}
	}
}

// #8582 adds a read-only sibling without changing the released capture.
func rankingsCapture(page, bold, reset string) string {
	const help = "Rank providers and agents by token usage in the board window"
	anchor := "  " + bold + "ls" + reset + "         List members or a board tab"
	return strings.Replace(page, anchor, "  "+bold+"rankings"+reset+"   "+help+"\n"+anchor, 1)
}

// #8531 changes the released add/edit help and the required edit group
// in both human and JSON errors. Keep comparing the complete captured output.
func cronPriorityCapture(page, bold, reset string) string {
	if !strings.Contains(page, "tmt ops squad cron") {
		return page
	}
	return strings.NewReplacer(
		"Change a job's message or schedule", "Change a job's message, priority or schedule",
		"--message <message>|", "--message <message>|--priority <priority>|--max-wait <max-wait>|",
		"Standard five-field cron expression", "Standard five-field cron expression\n"+
			"      "+bold+"--priority"+reset+" <priority>  Message priority: normal (default), low for routine checks, or urgent\n"+
			"      "+bold+"--max-wait"+reset+" <max-wait>  Low only: override Digest's max wait (30s to 60m, default 60m)",
		"Send a reminder every thirty minutes", "Schedule a routine check",
		"--every 30m 'Review the queue'", "--every 30m --priority low 'Review the queue'",
		"Change the interval", "Limit the wait for a routine check",
		"edit product c1 --every 2h", "edit product c1 --priority low --max-wait 15m",
	).Replace(page)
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

func TestEmbeddedGuidance(t *testing.T) {
	check := func(file string, args ...string) {
		t.Helper()
		want, err := os.ReadFile("../../../extensions/tmt-ops/" + file)
		if err != nil {
			t.Fatal(err)
		}
		status, out, diagnostic := run(t, args...)
		if status != 0 || diagnostic != "" || out != string(want) {
			t.Errorf("%v: status=%d stderr=%q exact=%v", args, status, diagnostic, out == string(want))
		}
	}
	for _, ref := range append([]string{""}, skillReferences...) {
		file := "SKILL.md"
		args := []string{"skill", "show"}
		if ref != "" {
			file = "references/" + ref + ".md"
			args = append(args, ref)
		}
		check("skills/tmt-ops/"+file, args...)
		check("skills/tmt-ops/"+file, append(args, "--json")...)
	}
	check("playbooks/tmux-squad/SKILL.md", "playbook", "show", "tmux-squad")
}

// Walk the real command tree so a new command cannot silently escape the
// frozen pages. Completion is the only hidden shell entry.
func TestOpsCommandExamplesAndHiddenEntries(t *testing.T) {
	root := Grammar(Version)
	var hidden []string
	var walk func(*Command)
	walk = func(c *Command) {
		if c.Hidden {
			hidden = append(hidden, c.BinName)
		} else {
			if c.Spec.Summary == "" || len(c.Spec.Examples) < 1 || len(c.Spec.Examples) > 3 {
				t.Errorf("%s needs a summary and one to three examples", c.BinName)
			}
			for _, example := range c.Spec.Examples {
				words, ok := shellWords(example.Command)
				if !ok || len(words) < 2 || words[0] != "tmt" || words[1] != "ops" {
					t.Errorf("invalid example %q", example.Command)
					continue
				}
				m, err := root.Parse(words[2:])
				if err != nil {
					t.Errorf("%s: %q: %v", c.BinName, example.Command, err)
					continue
				}
				for m != nil && m.Command != c {
					m = m.Sub
				}
				if m == nil {
					t.Errorf("%s example invokes a different command: %q", c.BinName, example.Command)
				}
			}
		}
		for _, child := range c.Subs {
			walk(child)
		}
	}
	walk(root)
	if !slices.Equal(hidden, []string{"tmt ops __complete"}) {
		t.Errorf("unexpected hidden commands %q", hidden)
	}
}

// Help names a key once for what it does (#8713).
func TestHelpDescribesRankingsKeyTheSameWay(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.snapshot().Preferences.LiveBoardOff = false
	var found []string
	for _, section := range a.helpModel().Sections {
		for _, entry := range section.Entries {
			if entry.Keys == "4" {
				found = append(found, entry.Description)
			}
		}
	}
	if len(found) != 2 || found[0] != rankingsHelp || !strings.HasPrefix(found[1], rankingsHelp+".") {
		t.Fatalf("4 = %q", found)
	}
}
