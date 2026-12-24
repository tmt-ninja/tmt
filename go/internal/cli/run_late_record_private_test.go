//go:build darwin || linux

package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// #9066: tmux answers more slowly than the launch's first time to record its
// agent, as on a busy computer. The agent runs, so its record comes later; a
// member without one counts as not running for good.
func TestALaunchRecordsItsAgentAfterABusyStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	world := t.TempDir()
	bin, fakes := filepath.Join(world, "bin"), filepath.Join(world, "fakes")
	for _, dir := range []string{bin, fakes} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, executable, "../../cmd/tmt")
	server := tmuxtest.Start(t)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	// Until the agent has run for 5 s, each tmux call takes longer than
	// foregroundStartupBudget.
	busy, calm := filepath.Join(world, "busy"), filepath.Join(world, "calm")
	for name, script := range map[string]string{
		"claude": `#!/bin/sh
sleep 5
: > "` + calm + `"
exec sleep 80
`,
		"tmux": `#!/bin/sh
[ -e "` + busy + `" ] && [ ! -e "` + calm + `" ] && sleep 3.3
PATH="` + clitest.ToolPath + `" exec tmux "$@"
`} {
		if err := os.WriteFile(filepath.Join(fakes, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	panePath, err := providerblock.Guard(fakes + ":" + bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+panePath,
		"TMT_EXECUTABLE="+executable, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"))
	stderr := filepath.Join(world, "stderr")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "busy", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" add "$TMUX_PANE" Busy -s --json > "$2.add" 2>&1 || exit 1
: > "$4"
"$1" run Busy claude 2> "$2"
IFS= read -r keep
`, "fixture", executable, stderr, panePath, busy},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	row := ""
	for end := time.Now().Add(40 * time.Second); !strings.HasPrefix(row, "running/"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			said, _ := os.ReadFile(stderr)
			t.Fatalf("the member is recorded as %s while its agent runs; the launch said %q\n%s", row, said,
				server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		row = exitedLaunchRowOf(t, ctx, root, "busy", "")
	}
	if !strings.Contains(row, "/runtime=true/") || !strings.Contains(row, "/owner=true/") {
		t.Errorf("the late record is %s", row)
	}
	if _, err := os.Stat(calm); err != nil {
		t.Error("the agent was recorded before the computer was calm, so this proves nothing")
	}
	if said, _ := os.ReadFile(stderr); strings.Contains(string(said), "could not be recorded") {
		t.Errorf("the launch gave up in between: %s", said)
	}
}
