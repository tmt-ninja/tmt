package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestReadStartOptions(t *testing.T) {
	words := func(line string) []string {
		if line == "" {
			return nil
		}
		return strings.Split(line, "|")
	}
	for _, test := range []struct {
		name    string
		driver  core.DriverName
		args    string
		kept    string
		names   string
		unknown int
	}{
		{"nothing", core.DriverClaude, "", "", "", 0},
		{"exact words", core.DriverClaude, "--permission-mode|plan|--allowedTools|Bash(git *)|Edit|--model|opus", "--permission-mode|plan|--allowedTools|Bash(git *)|Edit", "", 0},
		{"one word", core.DriverClaude, "--permission-mode=plan|--effort=high", "--permission-mode=plan", "", 0},
		{"repeated, in order", core.DriverClaude, "--add-dir|/a|--tools|Read|--add-dir|/b", "--add-dir|/a|--tools|Read|--add-dir|/b", "", 0},
		{"after the first message", core.DriverClaude, "look at it|--permission-mode|plan", "--permission-mode|plan", "", 0},
		{"only the name of others", core.DriverClaude, `--settings|{"env":{"KEY":"secret"}}|--mcp-config|a.json|b.json|--settings|x`, "", "--settings|--mcp-config", 0},
		{"a value like an option", core.DriverClaude, "--append-system-prompt|--permission-mode|hello", "", "--append-system-prompt", 0},
		{"unknown word", core.DriverClaude, "--not-yet-known|-secret", "", "", 2},
		{"session options", core.DriverClaude, "--resume|0c7f|--permission-mode|plan|--fork-session", "--permission-mode|plan", "", 0},
		{"after the end of options", core.DriverClaude, "--|--permission-mode|plan", "", "", 0},
		{"no value left", core.DriverClaude, "--permission-mode", "--permission-mode", "", 0},
		{"codex", core.DriverCodex, "-s|read-only|-a|never|--search|--dangerously-bypass-hook-trust", "-s|read-only|-a|never|--search", "--dangerously-bypass-hook-trust", 0},
		{"Codex generated model and effort", core.DriverCodex, `-m|gpt-6.3-astra|-c|model_reasoning_effort="medium"`, "", "", 0},
		{"reviewer", core.DriverCodex, `-c|approvals_reviewer="guardian_subagent"|-c|approvals_reviewer=secret`, `-c|approvals_reviewer="guardian_subagent"`, "-c", 0},
		{"codex settings", core.DriverCodex, `-c|sandbox_mode="read-only"|--config=approval_policy=never|-c|model_reasoning_effort=high|-c|mcp_servers.x.env.KEY=secret`,
			`-c|sandbox_mode="read-only"|--config=approval_policy=never`, "-c", 0},
		{"switches", core.DriverClaude, "--strict-mcp-config|--verbose|--worktree|tree|--print", "--strict-mcp-config|--verbose", "", 0},
		{"codex resume", core.DriverCodex, "resume|0c7f|--full-auto", "--full-auto", "", 0},
		{"agy", core.DriverAgy, "--mode|plan|--sandbox|--settings|x", "--mode|plan|--sandbox", "--settings", 0},
		{"pi", "pi", "-nt|-t|read|--api-key|secret|--thinking|high", "-nt|-t|read", "--api-key", 0},
	} {
		got, known := readStartOptions(test.driver, words(test.args))
		want := core.StartOptions{Kept: words(test.kept), Names: words(test.names), Unknown: test.unknown}
		if !known || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", test.name, got, want)
		}
	}
	if _, known := readStartOptions("gemini", []string{"--sandbox"}); known {
		t.Error("options of a tool without a list are not known")
	}
}

// Each option has one meaning, so that no order of the lists decides.
func TestStartOptionTablesDoNotOverlap(t *testing.T) {
	for driver, table := range startOptionTables {
		seen := map[string]bool{}
		all := []map[string]optionTake{table.kept, table.passing, table.others, optionSet(takesOne, strings.Join(table.config, " "))}
		for _, set := range all {
			for name := range set {
				if seen[name] || !strings.HasPrefix(name, "-") {
					t.Errorf("%s: %s", driver, name)
				}
				seen[name] = true
			}
		}
	}
}

func TestGiveStartOptions(t *testing.T) {
	const session = "0c7f0000-0000-4000-8000-000000000000"
	for _, test := range []struct {
		name            string
		driver          core.DriverName
		kept, from, dir string
		args, want      string
		refused         bool
		preset          string
	}{
		{"none", core.DriverClaude, "", "/p", "/q", "--resume|" + session, "--resume|" + session, false, ""},
		{"a list ends at the conversation", core.DriverClaude, "--permission-mode|plan|--allowedTools|Bash(git *)|Edit", "/p", "/p",
			"--resume|" + session + "|--model|opus", "--permission-mode|plan|--allowedTools|Bash(git *)|Edit|--resume|" + session + "|--model|opus", false, ""},
		{"a list ends at the first message", core.DriverClaude, "--tools|Read", "/p", "/p", "--|go on", "--tools|Read|--|go on", false, ""},
		{"a list and nothing else", core.DriverClaude, "--tools|Read", "/p", "/p", "", "--tools|Read", false, ""},
		{"a list before a bare message", core.DriverClaude, "--tools|Read", "/p", "/p", "go on", "", true, ""},
		{"relative folders", core.DriverClaude, "--add-dir|../a|/b|--add-dir=c", "/p", "/q", "--model|opus",
			"--add-dir|/p/../a|/b|--add-dir=/p/c|--model|opus", false, ""},
		{"the same folder", core.DriverClaude, "--add-dir|../a", "/p", "/p", "", "--add-dir|../a", false, ""},
		{"a folder that is not known", core.DriverClaude, "--add-dir|../a", "", "/q", "", "", true, ""},
		{"codex", core.DriverCodex, `-s|read-only|-c|approval_policy="never"|--no-daemon`, "/p", "/p", "resume|-m|x|" + session + "|--no-daemon|--|go on",
			`resume|-s|read-only|-c|approval_policy="never"|-m|x|` + session + "|--no-daemon|--|go on", false, ""},
		{"codex without a conversation", core.DriverCodex, "--add-dir|a", "/p", "/q", "", "--add-dir|/p/a", false, ""},
		{"agy", core.DriverAgy, "--mode|plan", "/p", "/p", "--conversation|x", "--mode|plan|--conversation|x", false, ""},
		{"pi", "pi", "-t|read,grep|--no-mcp", "/p", "/p", "--session|" + session, "-t|read,grep|--no-mcp|--session|" + session, false, ""},
		{"another tool", core.DriverCodex, "--permission-mode|plan", "/p", "/p", "", "", true, ""},
		{"a tool without a list", "gemini", "--sandbox", "/p", "/p", "", "", true, ""},
		{"no value", core.DriverClaude, "--permission-mode", "/p", "/p", "", "", true, ""},
		{"the person's preset", core.DriverClaude, "--permission-mode|plan", "/p", "/p", "--resume|" + session,
			"--permission-mode|plan|--mcp-config|a|b|--resume|" + session, false, "--mcp-config|a|b"},
		{"a preset before a bare message", core.DriverClaude, "", "/p", "/p", "go on", "", true, "--mcp-config|a|b"},
	} {
		split := func(line string) []string { return strings.FieldsFunc(line, func(r rune) bool { return r == '|' }) }
		kept := split(test.kept)
		got, given := giveStartOptions(test.driver, kept, split(test.preset), test.from, test.dir, split(test.args))
		if given == test.refused || strings.Join(got, "|") != test.want {
			t.Errorf("%s: %q %t, want %q", test.name, got, given, test.want)
		}
		if !given {
			continue
		}
		// What a later start gives is what the next record keeps.
		if again, _ := readStartOptions(test.driver, got); test.from == test.dir && !strings.Contains(test.args, "--no-daemon") &&
			strings.Join(again.Kept, "|") != test.kept {
			t.Errorf("%s: read back %q", test.name, again.Kept)
		}
		if strings.Join(kept, "|") != test.kept {
			t.Errorf("%s: the record changed to %q", test.name, kept)
		}
	}
}

func TestPresetOptions(t *testing.T) {
	preset := strings.Split("--model|opus|--permission-mode|plan|--settings|a|--mcp-config|b|c|--later", "|")
	for _, test := range []struct {
		names       string
		passing     bool
		words, want string
	}{
		{"", false, "", ""},
		{"--settings", false, "--settings|a", "--settings"},
		{"--mcp-config|--agents", true, "--model|opus|--mcp-config|b|c", "--mcp-config"},
	} {
		words, found := presetOptions(core.DriverClaude, preset, strings.Split(test.names, "|"), test.passing)
		if strings.Join(words, "|") != test.words || strings.Join(found, "|") != test.want {
			t.Errorf("%s: %q %q", test.names, words, found)
		}
	}
}

func TestWithoutStartOptions(t *testing.T) {
	for _, tc := range []struct {
		driver     core.DriverName
		args, want string
	}{
		{core.DriverClaude, "--permission-mode|plan|--allowedTools|Read|Bash(ls:*)|--model|opus|--append-system-prompt|text", "--model|opus"},
		{core.DriverClaude, "--add-dir|/a|--effort=high|--|--model|late", "--effort=high|--|--model|late"},
		{core.DriverClaude, "--verbose|fix it", "fix it"},
		{core.DriverClaude, "--new-option|x", "--new-option|x"},
		{core.DriverCodex, "-s|read-only|-m|gpt|-c|model_reasoning_effort=low|-c|approval_policy=never", "-m|gpt|-c|model_reasoning_effort=low"},
		{"pi", "--tools|read|--thinking|high", "--thinking|high"},
		{"other", "--tools|read", "--tools|read"},
	} {
		if got := strings.Join(withoutStartOptions(tc.driver, strings.Split(tc.args, "|")), "|"); got != tc.want {
			t.Errorf("%s %s leaves %s, want %s", tc.driver, tc.args, got, tc.want)
		}
	}
}

func TestSameKept(t *testing.T) {
	options := func(kept string) core.StartOptions {
		return core.StartOptions{Kept: strings.Fields(kept), Folder: "/p"}
	}
	for _, test := range []struct {
		driver core.DriverName
		a, b   string
		same   bool
	}{
		{core.DriverClaude, "--permission-mode plan --verbose", "--permission-mode plan --verbose", true},
		{core.DriverClaude, "--permission-mode plan --permission-mode default", "--permission-mode default --permission-mode plan", false},
		{core.DriverClaude, "--chrome --no-chrome", "--no-chrome --chrome", false},
		{core.DriverCodex, "-s read-only --sandbox danger-full-access", "--sandbox danger-full-access -s read-only", false},
		{core.DriverCodex, "-a never -a untrusted", "-a untrusted -a never", false},
	} {
		if sameKept(test.driver, options(test.a), options(test.b)) != test.same {
			t.Errorf("%q and %q: same is not %t", test.a, test.b, test.same)
		}
	}
}

func TestAnEnterIsNoAnswer(t *testing.T) {
	for typed, want := range map[string]struct {
		yes   bool
		asked int
	}{
		"y\n": {true, 1}, "No\n": {false, 1}, "\n\nyes\n": {true, 3}, "\nn\ny\n": {false, 2},
		strings.Repeat("y", 300) + "\nn\n": {false, 2}, "": {false, 1}, "\n": {false, 2},
	} {
		var out strings.Builder
		if yes := askYesOrNo(strings.NewReader(typed), &out, "Start it?"); yes != want.yes || strings.Count(out.String(), "[y/n] ") != want.asked {
			t.Errorf("%.20q: %v after %q", typed, yes, out.String())
		}
	}
}

func TestRetryAfterMissingOptionsKeepsTheDestination(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		idle     bool
		want     string
	}{
		{"headless", "pty", true, "--host pty"},
		{"headless", "pty", false, "--host pty --now"},
		{"pty", "headless", true, "--host headless"},
		{"", "", true, "--when-idle"},
	} {
		got := restartAgain(&core.MemberOperation{FromHost: tc.from, Host: tc.to, WhenIdle: tc.idle})
		if !strings.HasSuffix(got, " restart --accept-missing-options "+tc.want) {
			t.Fatal(got)
		}
	}
	for _, host := range []string{"headless", "pty", "tmux"} {
		inv := invocation{options: map[string]string{"host": host}}
		inv.settleHeadless()
		if got := resumeAgain(inv, "worker"); !strings.HasSuffix(got, " resume --accept-missing-options --host "+host+" -- worker") {
			t.Fatal(got)
		}
	}
}
