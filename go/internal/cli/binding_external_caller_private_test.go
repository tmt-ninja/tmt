package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestExternalCallerNameWhoamiUnbindMatchesNative pins native
// binding_command.rs run_with for a caller in an approved external host's
// pane (CLI-25): name, whoami and unbind take the caller's host
// (caller_context::required_host), not tmux. The herdr fixture pane's shell
// is this test process, an ancestor of every command it runs; no tmux
// server is involved.
func TestExternalCallerNameWhoamiUnbindMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	results := map[string]string{}
	for _, rt := range runtimes {
		world := t.TempDir()
		state := filepath.Join(world, "state")
		if err := os.Mkdir(state, 0o700); err != nil {
			t.Fatal(err)
		}
		write := func(name, content string, mode os.FileMode) {
			if err := os.WriteFile(filepath.Join(world, name), []byte(content), mode); err != nil {
				t.Fatal(err)
			}
		}
		driver := filepath.Join(world, "tmt-driver-herdr")
		write("tmt-driver-herdr", herdrFixtureDriver, 0o700)
		write("capabilities", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`, 0o600)
		socket := filepath.Join(world, "herdr.sock")
		write("caller", fmt.Sprintf(`{"ok":{"pane":{"id":"herdr-1","socket":%q,"shellPid":%d}}}`, socket, os.Getpid()), 0o600)
		write("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()), 0o600)
		write("snapshot", fmt.Sprintf(`{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":null,"suggestedName":null,"marker":__MARKER__}]}}`, os.Getpid()), 0o600)
		write("marker", "null", 0o600)
		base := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(world, "home"), "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
			rt.rootKey+"="+state, "PATH="+clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=")
		run := func(env []string, args ...string) string {
			res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: rt.executable, Args: args, Env: env, Dir: world,
				Timeout: 20 * time.Second, MaxOut: 1 << 16})
			if err != nil {
				t.Fatalf("%s %q: %v", rt.name, args, err)
			}
			text := strings.ReplaceAll(string(res.Stdout)+"|"+string(res.Stderr), filepath.Base(rt.executable), "<tmt>")
			text = herdrOpaque.ReplaceAllString(strings.ReplaceAll(text, world, "<world>"), "<id>")
			return fmt.Sprintf("%q -> %d %s", strings.Join(args, " "), res.ExitCode, text)
		}
		if out := run(base, "driver", "install", driver, "--yes"); !strings.Contains(out, "-> 0 ") {
			t.Fatalf("%s driver install: %s", rt.name, out)
		}
		inPane := append(append([]string{}, base...), "FIXTURE_HERDR_PANE=herdr-1")
		var rows []string
		for _, args := range [][]string{
			{"whoami", "--json"},
			{"name", "Member", "--json"},
			{"whoami", "--json"},
			{"ls", "--here", "--json"},
			{"unbind", "--json"},
			{"whoami", "--json"},
		} {
			rows = append(rows, run(inPane, args...))
		}
		// A caller outside the host removes a bound member: the recorded host's
		// driver observes the pane and clears its marker, not tmux.
		rows = append(rows, run(inPane, "name", "Leaver", "--json"))
		if marker, err := os.ReadFile(filepath.Join(world, "marker")); err != nil || !strings.Contains(string(marker), `"Leaver"`) {
			t.Fatalf("the bound pane has marker %s, %v", marker, err)
		}
		rows = append(rows, run(base, "rm", "Leaver", "--force", "--json"))
		marker, _ := os.ReadFile(filepath.Join(world, "marker"))
		rows = append(rows, "marker: "+herdrOpaque.ReplaceAllString(string(marker), "<id>"))
		results[rt.name] = strings.Join(rows, "\n")
		t.Logf("%s:\n%s", rt.name, results[rt.name])
	}
	for _, want := range []string{
		`"name Member --json" -> 0 {"bound":true`,
		`"whoami --json" -> 0 {"bound":true,"id":"<id>","name":"Member"`,
		`"unbind --json" -> 0 {"unbound":true`,
		`"name Leaver --json" -> 0 {"bound":true`,
		`"rm Leaver --force --json" -> 0 `,
		"marker: null",
	} {
		if !strings.Contains(results["go"], want) {
			t.Fatalf("Go in an approved external caller pane, missing %s:\n%s", want, results["go"])
		}
	}
}
