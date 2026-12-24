//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestAPaneThatOutlivesItsServerIsBoundAgain covers a host that gives a pane
// the same ID after a restart, with a new shell in it. Two sleepers stand in for
// each run of the server and its pane.
func TestAPaneThatOutlivesItsServerIsBoundAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), privateFixtureTimeoutScale*60*time.Second)
	defer cancel()
	world := t.TempDir()
	launcher := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	start := func(file string) (core.ProcessIncarnation, func()) {
		t.Helper()
		sleeper := exec.CommandContext(ctx, "/bin/sleep", "120")
		if err := sleeper.Start(); err != nil {
			t.Fatal(err)
		}
		end := func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() }
		t.Cleanup(end)
		if err := os.WriteFile(filepath.Join(world, file), fmt.Appendln(nil, sleeper.Process.Pid), 0600); err != nil {
			t.Fatal(err)
		}
		found, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, sleeper.Process.Pid)
		if err != nil || !found.Incarnation.Valid() {
			t.Fatal(found, err)
		}
		return core.ProcessIncarnation{PID: uint64(found.Incarnation.PID), StartIdentity: found.Incarnation.Start}, end
	}
	_, endServer := start("server")
	_, endPane := start("pane")
	script := fmt.Sprintf(`#!/bin/sh
cd '%s' || exit 91
IFS= read -r request || :
read -r server < server; read -r pane < pane
[ -f marker ] || printf 'null\n' > marker
case "$3" in
capabilities) printf '%%s\n' '{"ok":{"protocols":[1],"kind":"host","name":"fixture","version":"0.1","ops":["server","resolve-target","snapshot","publish","clear"],"paneId":{"prefix":"fixture_"},"target":"fx{n}","conditionalPublish":true}}' ;;
server) printf '{"ok":{"server":{"socket":"%[1]s/s.sock","pid":%%d,"startTime":"x"}}}\n' "$server" ;;
resolve-target) printf '%%s\n' '{"ok":{"paneId":"fixture_1"}}' ;;
snapshot) read -r marker < marker
  printf '{"ok":{"panes":[{"id":"fixture_1","target":"fx1","cwd":null,"command":"sh","panePid":%%d,"suggestedName":null,"marker":%%s}]}}\n' "$pane" "$marker" ;;
publish) marker=${request#*'"marker":'}; printf '%%s}\n' "${marker%%%%'}'*}" > marker; printf '%%s\n' '{"ok":{}}' ;;
*) exit 93 ;;
esac
`, world)
	driver := filepath.Join(world, "fixture-driver")
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	run := func(want int, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, launcher, args...)
		cmd.Dir = world
		cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "XDG_CONFIG_HOME="+filepath.Join(world, "config"), "PATH="+clitest.ToolPath)
		out, _ := clitest.CombinedOutput(cmd)
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
			t.Fatalf("%v = %v, want exit %d: %s", args, cmd.ProcessState, want, out)
		}
		return string(out)
	}
	run(0, "driver", "install", driver, "--yes")
	var added struct{ ID string }
	if out := run(0, "add", "fx1", "Worker", "--save", "--json"); json.Unmarshal([]byte(out), &added) != nil || added.ID == "" {
		t.Fatal(out)
	}

	endServer()
	endPane()
	if err := os.Remove(filepath.Join(world, "marker")); err != nil {
		t.Fatal(err)
	}
	server, _ := start("server")
	pane, _ := start("pane")
	// A launch in a pane binds it with this digest, as a guarded add does.
	socket := filepath.Join(world, "s.sock")
	expect := discoveryDigest(discoveryFence{server: core.ServerEvidence{Host: "fixture", Socket: socket, PID: server.PID, StartTime: server.StartIdentity},
		serverProcess: server, process: pane}, "fixture_1", "")
	run(0, "add", "fixture_1", "--identity", added.ID, "--expect", expect, "--socket", socket)
}

// What a binding records counts as alive until its end is proved.
func TestRecordedAlive(t *testing.T) {
	start := func() (core.ProcessIncarnation, func()) {
		sleeper := exec.CommandContext(t.Context(), "/bin/sleep", "60")
		if err := sleeper.Start(); err != nil {
			t.Fatal(err)
		}
		end := func() { _ = sleeper.Process.Kill(); _ = sleeper.Wait() }
		t.Cleanup(end)
		found, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), sleeper.Process.Pid)
		if err != nil || !found.Incarnation.Valid() {
			t.Fatal(found, err)
		}
		return core.ProcessIncarnation{PID: uint64(found.Incarnation.PID), StartIdentity: found.Incarnation.Start}, end
	}
	live, _ := start()
	gone, end := start()
	end()
	reused := core.ProcessIncarnation{PID: live.PID, StartIdentity: "ps-v1:Mon Jan 1 00:00:00 2001"}
	binding := func(server, pane core.ProcessIncarnation, runtime *core.ProcessIncarnation) core.Binding {
		return core.Binding{Server: core.ServerEvidence{PID: server.PID, StartTime: server.StartIdentity}, PanePID: pane.PID,
			PaneIncarnation: &pane.StartIdentity, Session: core.BindingSessionState{Runtime: runtime}}
	}
	for name, test := range map[string]struct {
		binding core.Binding
		want    uint64
	}{
		"all ended":                      {binding(gone, gone, &gone), 0},
		"the server runs":                {binding(live, gone, nil), live.PID},
		"the shell runs":                 {binding(gone, live, nil), live.PID},
		"the agent ignored the end":      {binding(gone, gone, &live), live.PID},
		"another process has the number": {binding(gone, gone, &reused), 0},
		"a start nobody recorded":        {binding(gone, core.ProcessIncarnation{PID: live.PID}, nil), live.PID},
	} {
		if got := recordedAlive(t.Context(), test.binding); got != test.want {
			t.Errorf("%s: %d, want %d", name, got, test.want)
		}
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if recordedAlive(ended, binding(live, live, nil)) == 0 {
		t.Error("a process that cannot be read counts as ended")
	}
}
