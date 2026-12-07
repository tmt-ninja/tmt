//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// CLI-34: native provider_hook_command.rs execute(worker=true) writes
// workspace_hook::Observation, whose workspace names the bound server only
// for a committed observation. A `tmt run` Codex's SessionStart, run as the
// worker, names its own tmux server; a prompt for a thread the binding does
// not run names none. Go and native must agree on both rows.
func TestCodexHookWorkerNamesItsServerLikeNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	codexFake := filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, codexFake, "../../test/fixtures/fakeprovider")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = codexWorkerOutcome(t, ctx, rt.executable, rt.rootKey, bin, codexFake)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	if !strings.Contains(results["go"], "start: status=0 workspace=own-server") {
		t.Fatalf("Go worker did not name its server for the admitted start: %s", results["go"])
	}
	// The mapping itself is pinned by TestDriverTokenFollowsTheDeclaredHueLikeNative;
	// here the address must be painted at all, and as native paints it.
	if strings.Contains(results["go"], "ls address: none") {
		t.Fatalf("Go ls did not paint the codex address: %s", results["go"])
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Codex hook worker\nGo:     %s\nnative: %s", results["go"], native)
	}
}

func codexWorkerOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, codexFake string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	codexDir, codexHome := filepath.Join(world, "codex-fixture"), filepath.Join(world, "codex-home")
	for _, dir := range []string{codexDir, codexHome} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	installPrivateCodexStop(t, codexHome, executable)
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"CODEX_HOME="+codexHome, "TMT_GO_CODEX_HOOK_FIXTURE="+codexDir)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "codex-worker", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v codex)" = "$2" ] || { printf '97\n' > "$3.run"; exit 97; }
/bin/stty -echo || exit
"$1" run --save Worker "$2"; printf '%s\n' "$?" > "$3.run.tmp" && /bin/mv "$3.run.tmp" "$3.run"
IFS= read -r keep
`, "fixture", executable, codexFake, steps, panePath},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	t.Cleanup(func() { waitPrivateLaunchSettled(t, steps+".run", root) })
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatalf("%s: %s: %v", filepath.Base(executable), what, ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	exists := func(path string) func() bool {
		return func() bool { _, err := os.Stat(path); return err == nil }
	}
	send := func(text string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", text)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	// observe runs one worker stage and normalizes its Observation: the
	// server is compared with the test's own tmux server, and the context,
	// which names private paths, only by presence (its text is paired
	// elsewhere, GO2-22).
	observe := func(stage string) string {
		send("worker:" + stage)
		path := filepath.Join(codexDir, "worker-"+strings.ReplaceAll(stage, ":", "-"))
		poll("worker "+stage, exists(path))
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		status, body, _ := strings.Cut(string(raw), "\n")
		if body == "" {
			return status + " stdout=empty"
		}
		var observation struct {
			Version   int    `json:"version"`
			Context   string `json:"context"`
			Workspace *struct {
				Host   string `json:"host"`
				Socket string `json:"socket"`
			} `json:"workspace"`
		}
		if err := json.Unmarshal([]byte(body), &observation); err != nil {
			return status + fmt.Sprintf(" stdout=%q", body)
		}
		workspace := "null"
		if w := observation.Workspace; w != nil {
			workspace = "other:" + w.Host
			if w.Host == "tmux" && w.Socket == server.Socket {
				workspace = "own-server"
			}
		}
		return fmt.Sprintf("%s workspace=%s version=%d context=%t", status, workspace, observation.Version,
			observation.Context != "")
	}
	poll("codex ready", exists(filepath.Join(codexDir, "provider-ready")))
	poll("codex admitted", func() bool { return resumedWorkerRunning(t, ctx, root) })
	started := observe("start")
	foreign := observe("turn-start@2")
	// Native driver_style.rs through binding_command/presentation.rs:418-422:
	// with colour forced, the ls human row paints a member's address with its
	// driver's hue (codex is Green, the Working role). Only the escape sequence
	// in front of the address is compared; the row's other cells name private
	// paths and panes.
	listed, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Args: []string{"ls"}, Dir: world,
		Env:     append(append([]string(nil), env...), "CLICOLOR_FORCE=1", "TERM=xterm-256color", "COLORTERM=", "NO_COLOR="),
		Timeout: 20 * time.Second, MaxOut: 1 << 16})
	if err != nil || listed.ExitCode != 0 {
		t.Fatalf("%s ls: %+v, %v", filepath.Base(executable), listed, err)
	}
	address := "none"
	if match := regexp.MustCompile(`((?:\x1b\[[0-9;]*m)+)codex:`).FindSubmatch(listed.Stdout); match != nil {
		address = fmt.Sprintf("%q", match[1])
	}
	send("quit")
	poll("codex run exit", exists(steps+".run"))
	return "start: " + started + " | foreign prompt: " + foreign + " | ls address: " + address
}
