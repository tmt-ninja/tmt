//go:build darwin || linux

package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// direct-session.e2e.test.ts:618-619: after an independently started Claude
// recorded its session on the saved binding (here committed through the
// same first-key admission and CommitIndependentSession the caller-session
// worker uses) and then exited, 'resume Direct' in that pane resumes the
// remembered session. Native exits 0 with '--resume <session>'.
func TestResumeAfterIndependentlyRecordedSessionMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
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
		results[rt.name] = independentResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	if !strings.HasPrefix(results["go"], "status=0 ") {
		t.Errorf("Go resume after an independently recorded session = %s", results["go"])
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("resume after an independently recorded session\nGo:     %s\nnative: %s", results["go"], native)
	}
}

func independentResumeOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin string) string {
	t.Helper()
	const session = "01234567-89ab-7cde-8fab-0123456789ab"
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	fakes := filepath.Join(world, "fakes")
	if err := os.Mkdir(fakes, 0o700); err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(world, "resume-args")
	if err := os.WriteFile(filepath.Join(fakes, "claude"),
		[]byte("#!/bin/sh\nprintf '%s ' \"$@\" > '"+args+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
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
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "direct", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
"$1" add "$TMUX_PANE" Direct -s --json > "$2.add" 2>&1; printf '%s\n' "$?" > "$2.added.tmp" && /bin/mv "$2.added.tmp" "$2.added"
until [ -e "$2.go" ]; do /bin/sleep 0.02; done
"$1" resume Direct > "$2.out" 2> "$2.err"; printf '%s\n' "$?" > "$2.final.tmp" && /bin/mv "$2.final.tmp" "$2.final"
IFS= read -r keep
`, "fixture", executable, steps, panePath},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	poll := func(what, path string) {
		t.Helper()
		for {
			if _, err := os.Stat(path); err == nil {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: %s: %v", filepath.Base(executable), what, ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	poll("add", steps+".added")
	if status, _ := os.ReadFile(steps + ".added"); strings.TrimSpace(string(status)) != "0" {
		added, _ := os.ReadFile(steps + ".add")
		t.Fatalf("add = %s %s", status, added)
	}
	recordIndependentSession(t, ctx, root, session)
	if err := os.WriteFile(steps+".go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	poll("resume", steps+".final")
	status, _ := os.ReadFile(steps + ".final")
	stderr, _ := os.ReadFile(steps + ".err")
	argv, _ := os.ReadFile(args)
	return "status=" + strings.TrimSpace(string(status)) + " argv=" + strings.TrimSpace(string(argv)) +
		" stderr=" + strings.ReplaceAll(strings.TrimSpace(string(stderr)), "\n", "\\n")
}

// recordIndependentSession commits what an independently started Claude
// leaves after it exited: the first-key admission and the Started commit of
// a process that is now gone.
func recordIndependentSession(t *testing.T, ctx context.Context, root home.Root, session string) {
	t.Helper()
	child := exec.Command("/bin/sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, child.Process.Pid)
	_ = child.Process.Kill()
	_ = child.Wait()
	if err != nil || observed.State != runtime.Alive {
		t.Fatalf("observe runtime = %+v, %v", observed, err)
	}
	incarnation := core.ProcessIncarnation{PID: uint64(observed.Incarnation.PID), StartIdentity: observed.Incarnation.Start}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	read := func(tx ports.StoreTx) *core.ResumeSnapshot {
		identity, err := tx.Identities().FindByCanonicalName("direct")
		if err != nil || identity == nil {
			t.Fatalf("identity = %v, %v", identity, err)
		}
		snapshot, err := tx.Bindings().ReadResume(identity.ID)
		if err != nil || snapshot == nil || snapshot.PriorBinding == nil {
			t.Fatalf("resume snapshot = %+v, %v", snapshot, err)
		}
		return snapshot
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		snapshot := read(tx)
		ok, err := tx.Bindings().AdoptInitialSession(ports.InitialSessionAdoption{Expected: *snapshot.PriorBinding,
			Fence: snapshot.Fence, Runtime: incarnation, Driver: core.DriverClaude, ProviderSession: session, ObservedAtMs: 5000})
		if err != nil || !ok {
			t.Fatalf("adopt = %t, %v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		snapshot := read(tx)
		next, ok := snapshot.PriorBinding.Session.Admit(incarnation, new(session), core.LaunchTransitionStarted)
		if !ok {
			t.Fatalf("no Started proposal from %+v", snapshot.PriorBinding.Session)
		}
		committed, err := tx.Bindings().CommitIndependentSession(ports.IndependentSessionCommit{Expected: *snapshot.PriorBinding,
			Fence: snapshot.Fence, Next: next, Driver: core.DriverClaude, Mode: core.ResumeRuntimeDefault,
			ProviderSession: session, ObservedAtMs: 5001})
		if err != nil || !committed {
			t.Fatalf("commit = %t, %v", committed, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
