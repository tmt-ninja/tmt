//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Native delivery.rs recover through the Pi driver (pi.rs observe_replacement):
// after a managed Pi launch ends, a talk to the member finds the independent
// Pi the user started by hand in the same pane, before that Pi's own startup
// callback, and admits it as Started (no provider session, no launch owner).
// Go and native agree on the talk's exit and the stored session.
func TestTalkRecoversAnIndependentPiReplacementMatchesNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	fakePi := filepath.Join(world, "bin", "pi")
	if err := os.Mkdir(filepath.Dir(fakePi), 0700); err != nil {
		t.Fatal(err)
	}
	buildPrivateFixture(t, ctx, fakePi, "../../test/fixtures/fakepi")
	type runtimeCase struct{ name, executable, rootKey, scope string }
	runtimes := []runtimeCase{{"go", goBinary, flavor.EnvHome, hookLaunchEnv}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME", "TMT_LAUNCH_OBSERVATION"})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		pi := launchIndependentPi(t, ctx, world, rt.name+"-talk", rt.executable, rt.rootKey, rt.scope, fakePi, nil)
		before := pi.session()
		talk, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: rt.executable,
			Args: []string{"talk", "Member", "hello from the recovery pair", "--detach", "--json"},
			Env:  pi.env, Dir: world, Timeout: 30 * time.Second, MaxOut: 64 * 1024})
		if err != nil || talk.Truncated {
			t.Fatalf("%s talk = %+v, %v", rt.name, talk, err)
		}
		t.Logf("%s talk exit %d stdout %q stderr %q", rt.name, talk.ExitCode, talk.Stdout, talk.Stderr)
		typed := typedPaneInput(ctx, pi.server, pi.pane)
		after := pi.session()
		pi.stop()
		recovered := "kept"
		if after.Runtime != nil && after.Runtime.PID == pi.pid {
			recovered = "independent"
		}
		owner, provider := "none", "none"
		if after.LaunchOwner != nil {
			owner = "kept"
		}
		if after.ProviderSessionID != nil {
			provider = "set"
		}
		was := "none"
		if before.Runtime != nil && before.Runtime.PID != pi.pid {
			was = "managed"
		}
		results[rt.name] = fmt.Sprintf("before=%s/%s talk exit=%d out=%q pane=%q after=%s/%s runtime=%s owner=%s provider=%s",
			before.RuntimeState, was, talk.ExitCode, normalizeTalkText(string(talk.Stdout)), typed,
			after.RuntimeState, valueOr(after.LastTransition), recovered, owner, provider)
	}
	t.Logf("talk recovery: %v", results)
	if want := "runtime=independent owner=none provider=none"; !strings.HasSuffix(results["go"], want) ||
		strings.Contains(results["go"], "<no input>") {
		t.Fatalf("Go talk recovery %q, want suffix %q", results["go"], want)
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("talk recovery Go %q, native %q", results["go"], native)
	}
}

// talkVolatile matches the per-run values in talk output and pasted input:
// request ids, receipts, UUIDs and millisecond times.
var talkVolatile = regexp.MustCompile(`req_[0-9a-f-]{36}|v2_[A-Za-z0-9_-]+|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|\b[0-9]{12,}\b`)

func normalizeTalkText(text string) string {
	return talkVolatile.ReplaceAllStringFunc(strings.TrimSpace(text), func(value string) string {
		switch {
		case strings.HasPrefix(value, "req_"):
			return "req_<id>"
		case strings.HasPrefix(value, "v2_"):
			return "v2_<receipt>"
		case strings.Count(value, "-") == 4:
			return "<uuid>"
		default:
			return "<ms>"
		}
	})
}

// typedPaneInput is what the talk typed into the pane: the joined screen from
// the message's first line on, normalized. A pane that never shows the
// message within the bound is "<no input>", so both arms still compare.
func typedPaneInput(ctx context.Context, server *tmuxtest.Server, pane string) string {
	const message = "hello from the recovery pair"
	deadline := time.Now().Add(10 * time.Second)
	for {
		screen := server.Run("capture-pane", "-p", "-J", "-t", pane)
		if at := strings.Index(screen, message); at >= 0 {
			var lines []string
			for line := range strings.SplitSeq(screen[at:], "\n") {
				lines = append(lines, strings.TrimRight(line, " "))
			}
			return normalizeTalkText(strings.Join(lines, "\n"))
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return "<no input>"
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func valueOr(value *string) string {
	if value == nil {
		return "none"
	}
	return *value
}

// namedSleeper copies /bin/sleep to dir/name, so a pane can run a live process
// whose command name is a provider's executable without any provider.
func namedSleeper(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	path := filepath.Join(dir, name)
	target, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(target, source); err != nil {
		t.Fatal(err)
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// waitCommandName waits until pid has exec'd into name: a forked child keeps
// its shell's name until then, and a replacement is matched by name.
func waitCommandName(t *testing.T, ctx context.Context, pid uint64, name string) {
	t.Helper()
	observer := runtime.Observer{Process: process.Runner{}}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		table, err := observer.ReadCallerProcessTable(ctx)
		if err != nil {
			return false, nil
		}
		commands, err := table.Commands(int(pid))
		return err == nil && len(commands) > 0 && commands[0] == name, nil
	})
}

func readFixturePID(t *testing.T, ctx context.Context, path string) uint64 {
	t.Helper()
	var pid uint64
	waitForPrivateFake(t, ctx, func() (bool, error) {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		pid, err = strconv.ParseUint(strings.TrimSpace(string(data)), 10, 31)
		return err == nil && pid > 0, nil
	})
	return pid
}

// Native delivery.rs recover through the Claude driver (claude.rs
// observe_replacement): after a managed Claude launch exits, a talk to the
// member admits the one live claude the user started by hand in the same
// pane. Go and native agree on the talk's exit and the stored session.
func TestTalkRecoversAHandStartedClaudeReplacementMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	fake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeclaude")
	type fixtureRuntime struct{ name, executable string }
	runtimes := []fixtureRuntime{{"Go", launcher}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
		if !filepath.IsAbs(native) {
			t.Fatal("native talk recovery oracle must be an absolute path")
		}
		runtimes = append(runtimes, fixtureRuntime{"Rust", native})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		t.Run(rt.name, func(t *testing.T) {
			results[rt.name] = claudeTalkRecovery(t, ctx, rt.executable, fake)
		})
	}
	t.Logf("talk recovery: %v", results)
	if want := "runtime=replacement owner=none provider=none"; !strings.HasSuffix(results["Go"], want) ||
		strings.Contains(results["Go"], "<no input>") {
		t.Fatalf("Go talk recovery %q, want suffix %q", results["Go"], want)
	}
	if native, ok := results["Rust"]; ok && native != results["Go"] {
		t.Fatalf("talk recovery Go %q, native %q", results["Go"], native)
	}
}

func claudeTalkRecovery(t *testing.T, ctx context.Context, executable, fake string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	providerHome := filepath.Join(world, "provider")
	if err := os.Mkdir(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	replacement := namedSleeper(t, filepath.Join(world, "by-hand"), "claude")
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir,
		"PATH="+world+":"+filepath.Dir(fake)+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"TMT_FAKE_CLAUDE="+world, "CLAUDE_CONFIG_DIR="+providerHome))
	if err := invoke.CheckTmuxTestObservedSocket(server.Socket, env); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exitFile, pidFile := filepath.Join(world, "exit"), filepath.Join(world, "replacement.pid")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "recover", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c",
			`"$1" run --save Worker "$2"; printf '%s\n' "$?" > "$3.tmp" && /bin/mv "$3.tmp" "$3"; ` +
				`"$4" 600 & printf '%s\n' "$!" > "$5.tmp" && /bin/mv "$5.tmp" "$5"; wait`,
			"fixture", executable, fake, exitFile, replacement, pidFile}, Env: env}})
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	send := func(stage string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	read("ready")
	waitForPrivateFake(t, ctx, func() (bool, error) { return claudeWorkerRunning(t, ctx, root), nil })
	send("startup")
	if got := read("startup"); !strings.Contains(got, `"hookEventName":"SessionStart"`) {
		t.Fatalf("managed startup = %q", got)
	}
	send("exit")
	if status := strings.TrimSpace(read("exit")); status != "0" {
		t.Fatalf("managed launch exited %q", status)
	}
	byHand := readFixturePID(t, ctx, pidFile)
	waitCommandName(t, ctx, byHand, "claude")
	session := func() core.BindingSessionState {
		store, err := storage.Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		var state core.BindingSessionState
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			entry, err := readBindingEntry(tx, "Worker", core.HostTargets{})
			if err == nil && entry.binding != nil {
				state = entry.binding.Session
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := session()
	talk, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable,
		Args: []string{"talk", "Worker", "hello from the recovery pair", "--detach", "--json"},
		Env:  env, Dir: world, Timeout: 30 * time.Second, MaxOut: 64 * 1024})
	if err != nil || talk.Truncated {
		t.Fatalf("talk = %+v, %v", talk, err)
	}
	t.Logf("talk exit %d stdout %q stderr %q", talk.ExitCode, talk.Stdout, talk.Stderr)
	typed := typedPaneInput(ctx, server, pane.PaneID)
	after := session()
	recovered, owner, provider, was := "kept", "none", "none", "none"
	if after.Runtime != nil && after.Runtime.PID == byHand {
		recovered = "replacement"
	}
	if after.LaunchOwner != nil {
		owner = "kept"
	}
	if after.ProviderSessionID != nil {
		provider = "set"
	}
	if before.Runtime != nil && before.Runtime.PID != byHand {
		was = "managed"
	}
	return fmt.Sprintf("before=%s/%s talk exit=%d out=%q pane=%q after=%s/%s runtime=%s owner=%s provider=%s",
		before.RuntimeState, was, talk.ExitCode, normalizeTalkText(string(talk.Stdout)), typed,
		after.RuntimeState, valueOr(after.LastTransition), recovered, owner, provider)
}

// Native runtime/evidence.rs observe_replacement through each driver's
// lifecycle (claude.rs, codex.rs, pi.rs, agy.rs) on real processes: one live
// process named for the driver under a private pane is the replacement, a
// second one makes it ambiguous, and Codex also needs to be its own
// independent host.
func TestObserveReplacementFindsTheOneLiveDriverProcessUnderAPrivatePane(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	server := tmuxtest.Start(t)
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+t.TempDir(), flavor.EnvHome+"="+root.Dir,
		"PATH="+clitest.ToolPath))
	if err := invoke.CheckTmuxTestObservedSocket(server.Socket, env); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	observer := runtime.Observer{Process: process.Runner{}}
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex, "pi", core.DriverAgy} {
		for _, copies := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d", driver, copies), func(t *testing.T) {
				dir := t.TempDir()
				executable := namedSleeper(t, filepath.Join(dir, "bin"), string(driver))
				pids := filepath.Join(dir, "pids")
				script := ""
				for i := range copies {
					script += fmt.Sprintf(`"$1" 600 & printf '%%s\n' "$!" > "$2.%d"; `, i)
				}
				script += `printf done > "$2.ready"; wait`
				pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t",
					Window: fmt.Sprintf("%s-%d", driver, copies), Dir: dir,
					Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", script, "fixture", executable, pids}, Env: env}})
				if err != nil {
					t.Fatal(err)
				}
				for i := range copies {
					waitCommandName(t, ctx, readFixturePID(t, ctx, fmt.Sprintf("%s.%d", pids, i)), string(driver))
				}
				waitForPrivateFake(t, ctx, func() (bool, error) {
					_, err := os.Stat(pids + ".ready")
					return err == nil, nil
				})
				want := core.ProcessIncarnation{}
				if copies == 1 {
					pid := readFixturePID(t, ctx, pids+".0")
					observed, err := observer.Observe(ctx, int(pid))
					if err != nil || observed.State != runtime.Alive {
						t.Fatalf("observe %d = %+v, %v", pid, observed, err)
					}
					want = core.ProcessIncarnation{PID: pid, StartIdentity: observed.Incarnation.Start}
				}
				panePID, err := strconv.ParseUint(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.PaneID, "#{pane_pid}")), 10, 31)
				if err != nil {
					t.Fatal(err)
				}
				got, err := observer.ObserveReplacement(ctx, panePID, driver)
				if err != nil || got != want {
					t.Fatalf("%s replacement under pane %d = %+v, %v; want %+v", driver, panePID, got, err, want)
				}
				// Another pane's process is never this pane's replacement.
				if got, err := observer.ObserveReplacement(ctx, 1, driver); err != nil || got != (core.ProcessIncarnation{}) {
					t.Fatalf("PID 1 as pane = %+v, %v", got, err)
				}
			})
		}
	}
}
