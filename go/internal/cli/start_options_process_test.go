package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestStartOptionsOfARunningAgent(t *testing.T) {
	root := home.Root{Dir: "/r"}
	const hooks = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/b/tmt' __hook claude --activity-only","timeout":3}]},{"hooks":[{"type":"command","command":"'/b/tmt' __digest-hook claude --launch '{}'"}]}]}}`
	for _, test := range []struct {
		name        string
		driver      core.DriverName
		argv        string
		kept, names string
		unknown     int
		unreadable  bool
	}{
		{"nothing typed", core.DriverClaude, "claude|--resume|s|--model|opus|--settings|" + hooks, "", "", 0, false},
		{"typed", core.DriverClaude, "/bin/sh|/x/claude|--permission-mode|plan|--settings|" + hooks, "--permission-mode|plan", "", 0, false},
		{"own settings", core.DriverClaude, "claude|--settings|/p/s.json", "", "--settings", 0, false},
		{"own and added settings", core.DriverClaude, "claude|--settings|" + strings.Replace(hooks, `{"hooks"`, `{"env":{},"hooks"`, 1), "", "--settings", 0, false},
		{"another hook", core.DriverClaude, "claude|--settings|" + strings.Replace(hooks, "__digest-hook", "x", 1), "", "--settings", 0, false},
		{"channel", core.DriverClaude, `claude|--mcp-config|{"mcpServers":{"tmt":{"command":"/b/tmt","args":["__channel-server"]}}}|--dangerously-load-development-channels|server:tmt`, "", "", 0, false},
		{"own server", core.DriverClaude, `claude|--mcp-config|{"mcpServers":{"mine":{"command":"x"}}}`, "", "--mcp-config", 0, false},
		{"not listed", core.DriverClaude, "claude|--later|x", "", "", 1, false},
		{"codex", core.DriverCodex, `node|/x/codex.js|resume|-c|hooks={Stop=[{hooks=[{type="command",command="'/b/tmt' __hook codex"}]}]}|-s|read-only|s|--no-daemon`, "-s|read-only", "", 0, false},
		{"codex hooks", core.DriverCodex, `codex|-c|hooks={Stop=[{hooks=[{type="command",command="mine"}]}]}`, "", "-c", 0, false},
		{"codex channel", core.DriverCodex, "codex|--remote|ws://127.0.0.1:1", "", "", 0, true},
		{"pi", "pi", "node|/x/pi|--extension|/r/e.ts|-t|read", "-t|read", "", 0, false},
		{"another program", core.DriverClaude, "node|/x/other|claude", "", "", 0, true},
		{"a tool without a list", "gemini", "gemini", "", "", 0, true},
	} {
		list := func(line string) []string { return strings.FieldsFunc(line, func(r rune) bool { return r == '|' }) }
		got, ok := startOptionsOf(root, test.driver, strings.Split(test.argv, "|"), "/p")
		if ok == test.unreadable {
			t.Errorf("%s: read %t", test.name, ok)
			continue
		}
		if want := (core.StartOptions{Kept: list(test.kept), Names: list(test.names), Unknown: test.unknown, Folder: "/p"}); ok &&
			(strings.Join(got.Kept, "|") != test.kept || strings.Join(got.Names, "|") != test.names || got.Unknown != want.Unknown || got.Folder != want.Folder) {
			t.Errorf("%s: %+v", test.name, got)
		}
	}
	if !reflect.DeepEqual(core.ReadStartOptions("{}"), &core.StartOptions{}) {
		t.Error("no options are known options")
	}
}
