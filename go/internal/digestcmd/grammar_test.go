package digestcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestDurationMillisMatchesDigestSettingsGrammar(t *testing.T) {
	for _, test := range []struct {
		text string
		want uint64
	}{
		{"5", 5000}, {"0.001s", 1}, {"1.5m", 90_000}, {"0.000000125d", 0},
		{"0.000000125h", 0}, {"0.000000125s", 0}, {"1.000000000s", 1000},
		{"9007199254740991ms", settings.MaxMillis}, {"9007199254740992ms", 0},
		{"18446744073709551615h", 0}, {"1.0000000000s", 0}, {"1.s", 0},
		{".1s", 0}, {"+1s", 0}, {"1e3s", 0}, {"0s", 0}, {"-1s", 0},
	} {
		got, ok := settings.DurationMillis(test.text)
		if ok != (test.want != 0) || got != test.want {
			t.Errorf("durationMillis(%q) = %d, %t, want %d, %t", test.text, got, ok, test.want, test.want != 0)
		}
	}
}

func TestGrammarAdmitsDigestCommandsBeforeCoreDiscovery(t *testing.T) {
	for _, test := range []struct {
		args []string
		want route
	}{
		{[]string{"rules", "list", "--team", "core", "--json"}, rulesRoute},
		{[]string{"rules", "set", "ci", "--team", "core", "--mode", "observe", "--if-revision", "0", "--reason", "test", "--json"}, rulesRoute},
		{[]string{"usage", "report", "--since", "1h", "--json"}, reportRoute},
		{[]string{"usage", "report", "--explain-price"}, reportRoute},
		{[]string{"usage", "report", "--explain-price", "--json"}, reportRoute},
		{[]string{"usage", "report", "--since", "7d", "--explain-price"}, reportRoute},
		{[]string{"worker", "5m"}, memberRoute},
		{[]string{"global", "on"}, globalRoute},
		{[]string{"status", "--json"}, statusRoute},
		{[]string{"skill"}, skillRoute},
		{[]string{"decisions", "--report", "--recompute", "20m", "--json"}, decisionsRoute},
		{[]string{"usage", "report", "--csv", "exchange"}, reportRoute},
		{[]string{"tick", "--component-lease", "token", "--component-until-ms", "42"}, tickRoute},
	} {
		got, err := parse(test.args)
		if err != nil || got.route != test.want || got.help || got.version {
			t.Errorf("parse(%q) = %+v, %v, want route %q", test.args, got, err, test.want)
		}
	}
	for _, args := range [][]string{
		{"rules", "set", "ci", "--team", "core", "--enabled", "false", "--if-revision", "2"}, {"rules", "revert", "ci", "--team", "core", "--reason", " ", "--if-revision", "1"}, {"--"}, {"--json"}, {"worker", "0s"}, {"global", "1s", "--max-count", "101"},
		{"tick", "--component-lease", "token"}, {"status"},
		{"status", "--window", "lifetime", "--max-buckets", "1", "--json"},
		{"decisions", "--recompute", "20m", "--json"}, {"usage", "report", "--json", "--csv", "usage"},
		{"usage", "report", "--explain-price", "--csv", "usage"},
		{"usage", "report", "--explain-price=true"},
	} {
		if _, err := parse(args); err == nil {
			t.Errorf("parse(%q) admitted invalid arguments", args)
		}
	}
}

func TestDigestRuleFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.toml")
	const team = "30000000-0000-4000-8000-000000000001"
	const raw = "version=1\nteamId='" + team + "'\n[rules.checks]\ntrigger={kind='discipline',mode='passive'}\noutput={prompt='Use notifications.'}\n[seats." + team + ".rules.checks]\ntrigger.n=7\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	id, v, err := settings.ReadRuleFile(path, "checks", "")
	if err != nil || id != team || !v.Normalize() || v.Mode != "observe" || v.Trigger.N != 5 {
		t.Fatalf("%+v %v", v, err)
	}
	_, patch, err := settings.ReadRuleFile(path, "checks", team)
	if err != nil || patch.Trigger.N != 7 {
		t.Fatalf("%+v %v", patch, err)
	}
}

func TestDigestCIWatchExample(t *testing.T) {
	doc, err := os.ReadFile("../../../extensions/tmt-digest/contracts/digest-v1.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(doc), "## Team rules\n")
	if !ok {
		t.Fatal("missing team rules section")
	}
	_, example, found := strings.Cut(section, "```toml\n")
	raw, _, closed := strings.Cut(example, "```")
	if !found || !closed {
		t.Fatal("missing TOML example")
	}
	path := filepath.Join(t.TempDir(), "rules.toml")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	_, poll, err := settings.ReadRuleFile(path, "poll", "")
	if err != nil || !poll.Normalize() || !*poll.Enabled || poll.Trigger.Matcher != "polling" || !poll.Matches(core.DigestRuleEvent{Kind: "hook", Tool: "shell", Command: "gh run watch 123"}) {
		t.Fatalf("invalid polling example %v", err)
	}
	_, rule, err := settings.ReadRuleFile(path, "ci", "")
	if err != nil {
		t.Fatal(err)
	}
	if !rule.Normalize() || !*rule.Enabled || rule.Mode != "observe" || rule.Check.Kind != "none" || rule.Output.Action != "block" {
		t.Fatalf("expected an enabled observe-only would-block rule, got %+v", rule)
	}
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{"gh run watch 123", true},
		{"gh run watch", true},
		{"gh pr checks --watch", true},
		{"gh pr checks 123 --watch --interval 30", true},
		{"gh run view 123", false},
		{"gh run watcher", false},
		{"gh pr checks 123", false},
		{"gh pr checks --watching", false},
		{"gh pr checks 123 && echo --watch", false},
		{"echo gh run watch 123", false},
		{"cd x && gh run watch 123", false},
	} {
		if got := rule.Matches(core.DigestRuleEvent{Kind: "hook", Tool: "shell", Command: tc.command}); got != tc.want {
			t.Errorf("match %q = %t, want %t", tc.command, got, tc.want)
		}
	}
}
