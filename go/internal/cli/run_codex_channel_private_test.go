//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestFreshCodexOptInGetsOneDurableChannelReply(t *testing.T) {
	t.Run("talk", func(t *testing.T) { verifyPrivateCodexChannelReply(t, codexChannelCase{}) })
	t.Run("send-now", func(t *testing.T) { verifyPrivateCodexChannelReply(t, codexChannelCase{sendNow: true}) })
}

// CLI-23: fresh opt-in `run --channel` through the npm Codex launcher, laid
// out like native pty_host/codex_launcher.rs (package.json, bin/codex.js,
// a bin/codex symlink) with a node-named fake in place of Node.js, so the
// qualified foreground is the provider the launcher spawned. Both runtimes
// must enroll, deliver one receipt frame, retain the durable reply and
// withdraw the exact lease on Ctrl-C.
func TestNpmCodexOptInChannelMatchesNative(t *testing.T) {
	t.Run("go", func(t *testing.T) { verifyPrivateCodexChannelReply(t, codexChannelCase{npm: true}) })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) { verifyPrivateCodexChannelReply(t, codexChannelCase{npm: true, native: native}) })
	}
}

// threadFixtureSession is the one fresh thread the fake app-server supplies
// (test/fixtures/fakeprovider/codex_channel.go threadID).
const threadFixtureSession = "60000000-0000-4000-8000-000000000001"

// A fresh `run --channel` Codex foreground that exits at once, before its
// admission (admission.rs:168-174, run.rs:868-918): native records the exact
// child through the lease (foreground_started, the lease session it proves
// or none, reporting a failed proof) and still admits and finishes it,
// remembering the channel. Whether the one observation sees the child live
// or already exited, the row the finished launch leaves is the same; the
// exit status and that row must match.
func TestCodexChannelExitBeforeAdmissionMatchesNative(t *testing.T) {
	var goRow string
	t.Run("go", func(t *testing.T) { verifyPrivateCodexChannelReply(t, codexChannelCase{exited: &goRow}) })
	t.Logf("go: %s", goRow)
	if !strings.Contains(goRow, " exited=ended/ended/runtime=true/") || !strings.Contains(goRow, "/owner=true/") {
		t.Errorf("Go channel fast exit = %s, want an ended row with its owner", goRow)
	}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		var nativeRow string
		t.Run("native", func(t *testing.T) {
			verifyPrivateCodexChannelReply(t, codexChannelCase{native: native, exited: &nativeRow})
		})
		t.Logf("native: %s", nativeRow)
		if nativeRow != goRow {
			t.Errorf("channel fast exit\nGo:     %s\nnative: %s", goRow, nativeRow)
		}
	}
}

// codexChannelCase selects the launch: sendNow delivers with send-now, npm
// launches through the private npm layout, and native names the native
// runtime instead of the private Go build.
type codexChannelCase struct {
	sendNow, npm bool
	native       string
	// exited makes the channel foreground exit at once, before admission;
	// the outcome (status, stderr, finished row) is written to *exited.
	exited *string
}

func verifyPrivateCodexChannelReply(t *testing.T, c codexChannelCase) {
	t.Helper()
	sendNow := c.sendNow
	world := t.TempDir()
	bin := filepath.Join(world, "bin")
	caseHome := filepath.Join(world, "home")
	for _, dir := range []string{bin, caseHome, filepath.Join(world, "codex-home"), filepath.Join(world, "claude"), filepath.Join(world, "gemini")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	executable, fake := filepath.Join(bin, flavor.Binary), filepath.Join(bin, "codex")
	if c.native != "" {
		executable = c.native
	} else {
		buildPrivateFixture(t, ctx, executable, "../../cmd/tmt-go")
	}
	implementation := filepath.Join(bin, "codex-channel-fixture")
	if c.npm {
		// Native observes the launcher's direct child by the name codex
		// (evidence.rs observe_direct_main_child), as codex_launcher.rs's
		// native/codex (here provider/codex, apart from the TMT_HOME decoy).
		implementation = filepath.Join(world, "provider", "codex")
		if err := os.Mkdir(filepath.Dir(implementation), 0700); err != nil {
			t.Fatal(err)
		}
	}
	buildPrivateFixture(t, ctx, implementation, "../../test/fixtures/fakeprovider")
	var launcherEnv []string
	if c.npm {
		launcherEnv = privateNpmCodexLayout(t, ctx, world, bin, implementation, executable)
	} else {
		wrapper := "#!/bin/sh\nexec " + core.CommandWord(implementation) + " \"$@\"\n"
		if err := os.WriteFile(fake, []byte(wrapper), 0700); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("HOME", caseHome)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	server := tmuxtest.Start(t)
	for _, name := range []string{"claude", "gemini"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmux, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	if c.native != "" {
		t.Setenv("TMT_HOME", root.Dir)
		launcherEnv = append(launcherEnv, "TMT_HOME="+root.Dir)
	}
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "fake-channel", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-ic", `
PATH="$1/bin:/usr/bin:/bin"; export PATH
for provider in codex claude gemini; do
 [ "$(command -v "$provider")" = "$1/bin/$provider" ] || exit 91
done
/bin/stty -echo || exit
"$2" run --save --channel Worker "$3"
printf '%s\n' "$?" > "$1/run-exit.tmp" && /bin/mv "$1/run-exit.tmp" "$1/run-exit"
IFS= read -r keep
`, "fixture", world, executable, fake},
			Env: clitest.RequireEnvironment(t, append(append(tmuxtest.GuardEnv(), flavor.EnvHome+"="+root.Dir, "HOME="+caseHome, "CODEX_HOME="+filepath.Join(world, "codex-home"),
				"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude"), "GEMINI_CLI_HOME="+filepath.Join(world, "gemini"), "TMT_GO_CODEX_FIXTURE="+world, "TMT_EXECUTABLE="+executable,
				"TMT_GO_CODEX_FOREGROUND_EXIT="+map[bool]string{true: "1"}[c.exited != nil]), launcherEnv...))}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			screen, _ := host.Capture(context.Background(), endpoint, ports.CaptureOpts{})
			t.Logf("private pane: %s", screen.Text)
		}
	})
	if c.exited != nil {
		waitForPrivateFake(t, ctx, func() (bool, error) {
			_, err := os.Stat(filepath.Join(world, "run-exit"))
			return err == nil, nil
		})
		code, _ := os.ReadFile(filepath.Join(world, "run-exit"))
		screen, err := host.Capture(ctx, endpoint, ports.CaptureOpts{})
		if err != nil {
			t.Fatal(err)
		}
		// The pane shows the run's stderr; mask the per-arm executable,
		// socket and world.
		private := strings.NewReplacer(executable, "<tmt>", world, "<world>", server.Socket, "<socket>",
			filepath.Base(executable)+":", "<tmt>:")
		// The pane's notes depend on whether the one observation saw the
		// child live or already exited (the readiness note follows only a
		// Running admission), so they are logged, not compared.
		t.Logf("pane: %s", strings.Join(strings.Fields(private.Replace(screen.Text)), " "))
		*c.exited = "status=" + strings.TrimSpace(string(code)) +
			" exited=" + exitedLaunchRowOf(t, ctx, root, "worker", threadFixtureSession)
		return
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var seen *core.Binding
	var generation string
	waitForPrivateFake(t, ctx, func() (bool, error) {
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			owner, err := core.FindIdentityByName(tx.Identities(), "Worker")
			if err != nil || owner == nil {
				return err
			}
			seen, err = tx.Bindings().FindByIdentity(owner.ID)
			return err
		})
		if err != nil || seen == nil || seen.Session.ProviderSessionID == nil || seen.Session.RuntimeState != "running" {
			return false, err
		}
		record, err := os.ReadFile(filepath.Join(root.Dir, "channels", "codex", string(seen.ID)+".json"))
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		var lease struct {
			BindingID  core.BindingID           `json:"bindingId"`
			Generation string                   `json:"generation"`
			Ready      *struct{ Thread string } `json:"ready"`
		}
		if err := json.Unmarshal(record, &lease); err != nil {
			return false, err
		}
		generation = lease.Generation
		return lease.BindingID == seen.ID && core.ValidUUID(generation) &&
			lease.Ready != nil && lease.Ready.Thread == *seen.Session.ProviderSessionID, nil
	})
	if *seen.Session.ProviderSessionID != "60000000-0000-4000-8000-000000000001" {
		t.Fatal("admitted wrong thread")
	}
	command := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = world
		cmd.Env = append(tmuxtest.Env(), "PATH="+bin+":"+clitest.ToolPath)
		got, err := clitest.CombinedOutput(cmd)
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, got)
		}
		return got
	}
	var response struct {
		RequestID string
		Response  string
	}
	message := "private café"
	if sendNow {
		message = "private café!"
		service, prepared := seedPrivateTerminalRequest(t, ctx, store, seen.IdentityID, message)
		got := command("send-now", string(prepared.RequestID), "--identity", "Sender", "--json")
		var report sendNowReport
		if err := json.Unmarshal(got, &report); err != nil ||
			report != (sendNowReport{Status: "sent", RequestID: prepared.RequestID, State: "delivered"}) {
			t.Fatalf("send-now %q: %v", got, err)
		}
		waitForPrivateFake(t, ctx, func() (bool, error) {
			result, err := service.Result(ctx, prepared.RequestID)
			if err != nil || result.Final == nil {
				return false, err
			}
			response.RequestID, response.Response = string(prepared.RequestID), result.Final.Body
			return true, nil
		})
		if response.Response != "ack: "+message {
			t.Fatalf("send-now reply = %q", response.Response)
		}
	} else {
		got := command("talk", "Worker", message, "--urgent", "--timeout", "10s", "--json")
		if err := json.Unmarshal(got, &response); err != nil || response.RequestID == "" || response.Response != "ack: "+message {
			t.Fatalf("talk %q: %v", got, err)
		}
	}
	var retained struct{ RequestID, Response string }
	if err := json.Unmarshal(command("result", response.RequestID, "--json"), &retained); err != nil ||
		retained.RequestID != response.RequestID || retained.Response != response.Response {
		t.Fatalf("response was not retained: %v", err)
	}
	frame, err := os.ReadFile(filepath.Join(world, "queued"))
	if err != nil || !strings.HasPrefix(string(frame), message+"\n\n") ||
		strings.Count(string(frame), flavor.Binary+" reply "+response.RequestID+" --receipt ") != 1 {
		t.Fatalf("fake queue did not retain the one correlated request: %v", err)
	}
	server.Run("send-keys", "-t", endpoint.PaneID, "C-c")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		raw, err := os.ReadFile(filepath.Join(world, "run-exit"))
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(string(raw)) != "130" {
			return false, fmt.Errorf("launch status %s", raw)
		}
		return true, nil
	})
	for _, item := range []string{string(seen.ID) + ".json", generation} {
		if _, err := os.Stat(filepath.Join(root.Dir, "channels", "codex", item)); !os.IsNotExist(err) {
			t.Fatalf("channel lease or capability generation not withdrawn: %v", err)
		}
	}
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		final, err := tx.Bindings().FindByIdentity(seen.IdentityID)
		if err != nil || final == nil || final.Session.RuntimeState != "ended" {
			return fmt.Errorf("foreground exit not settled: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// privateNpmCodexLayout lays out the npm @openai/codex package of native
// codex_launcher.rs in the private world: bin/codex links to the package's
// bin/codex.js, whose `#!/usr/bin/env node` finds the node-named fake on
// PATH, which spawns the private provider. It returns the launch
// environment the fakes need.
func privateNpmCodexLayout(t *testing.T, ctx context.Context, world, bin, implementation, executable string) []string {
	t.Helper()
	buildPrivateFixture(t, ctx, filepath.Join(bin, "node"), "../../test/fixtures/fakenode")
	pkg := filepath.Join(world, "node_modules", "@openai", "codex")
	if err := os.MkdirAll(filepath.Join(pkg, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"),
		[]byte(`{"name":"@openai/codex","bin":{"codex":"bin/codex.js"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(pkg, "bin", "codex.js")
	if err := os.WriteFile(script, []byte("#!/usr/bin/env node\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(script, filepath.Join(bin, "codex")); err != nil {
		t.Fatal(err)
	}
	return []string{"TMT_GO_FAKE_NODE_TARGET=" + implementation, "TMT_EXECUTABLE=" + executable}
}
