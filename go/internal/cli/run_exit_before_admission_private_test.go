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

// Native admit_foreground observes the owned child once before anything
// waits on it and admits an UnreapedZombie with client_exit
// (admission.rs:61-62, :172-174): a provider launch whose child exits at
// once is finished as Ended with its owner, never left unrecorded. Each
// shape launches a bound member whose provider exits immediately and
// compares the row the finished launch leaves.
func TestProviderExitBeforeAdmissionMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	world := t.TempDir()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", goBinary, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	for _, provider := range []string{"pi"} {
		results := map[string]string{}
		for _, rt := range runtimes {
			results[rt.name] = providerExitOutcome(t, ctx, rt.executable, rt.rootKey, filepath.Dir(goBinary), provider)
			t.Logf("%s %s: %s", rt.name, provider, results[rt.name])
		}
		if !strings.Contains(results["go"], " exited=ended/ended/runtime=true/") ||
			!strings.Contains(results["go"], "/owner=true/") {
			t.Errorf("Go %s fast exit = %s, want an ended row with its owner", provider, results["go"])
		}
		if native, ok := results["native"]; ok && native != results["go"] {
			t.Errorf("%s fast exit\nGo:     %s\nnative: %s", provider, results["go"], native)
		}
	}
}

// bin is the private directory of the Go build: the native executable is
// named by its absolute path, never put on PATH (it lives in the account).
func providerExitOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, provider string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	fakes := filepath.Join(world, "fakes")
	if err := os.Mkdir(fakes, 0o700); err != nil {
		t.Fatal(err)
	}
	// The provider exits at once, before any hook or admission.
	if err := os.WriteFile(filepath.Join(fakes, provider), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		"PI_CODING_AGENT_DIR="+filepath.Join(world, "pi-home"),
		"CODEX_HOME="+filepath.Join(world, "codex-home"),
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"))
	panePath, err := providerblock.Guard(fakes + ":" + bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "quick", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" add "$TMUX_PANE" Quick -s --json > "$2.add" 2>&1 || { printf 'add\n' > "$2.final"; exit 1; }
"$1" run Quick "$4" > "$2.out" 2> "$2.err"; printf '%s\n' "$?" > "$2.final.tmp" && /bin/mv "$2.final.tmp" "$2.final"
IFS= read -r keep
`, "fixture", executable, steps, panePath, provider},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	for {
		if _, err := os.Stat(steps + ".final"); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s %s: %v", filepath.Base(executable), provider, ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
	status, _ := os.ReadFile(steps + ".final")
	stderr, _ := os.ReadFile(steps + ".err")
	private := strings.NewReplacer(executable, "<tmt>", server.Socket, "<socket>", filepath.Base(executable)+":", "<tmt>:")
	return "status=" + strings.TrimSpace(string(status)) +
		" stderr=" + strings.ReplaceAll(private.Replace(strings.TrimSpace(string(stderr))), "\n", "\\n") +
		" exited=" + exitedLaunchRowOf(t, ctx, root, "quick", "")
}
