//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	// Native resume answers the recorded process first in preflight_attached
	// (run_command/resume.rs:26-64, check_process :66-89), then rechecks it
	// at launch in can_admit (run.rs:548-566): gone resumes, live and stopped
	// refuse (a live one as already running), unknown refuses as unconfirmed. A fresh run
	// has only can_admit (run.rs:548-605): live and stopped refuse, gone
	// launches, and unknown fences the row to unknown and warns that
	// delivery is off; the Claude launch's exact-row intent then refuses the
	// changed row (run.rs:745-760), so the old key stays.
	const attached = "status=5 argv= stderr=error: An agent is still attached to this pane (possibly suspended). Resume it with fg or exit it first"
	want := map[string]string{
		"resume gone":         "status=0 ",
		"resume live":         "status=5 argv= stderr=error: Direct is already running in tmux pane ",
		"resume stopped":      "status=5 argv= stderr=error: Direct's agent is suspended in pane ",
		"resume unknown":      "status=5 argv= stderr=error: TMT could not read process 2147483648 of Direct, which may still run in pane ",
		"resume unbound":      "status=5 argv= stderr=warning: Direct's agent still runs in process ",
		"resume unbound gone": "status=0 ",
		"resume unbound ends": "status=0 ",
		"run gone":            "status=0 ",
		"run live":            attached,
		"run stopped":         attached,
		"run unknown":         "status=1 argv= stderr=warning: " + flavor.Binary + ": automatic delivery is off for this run: TMT can't confirm who owns this pane; retry after this command exits",
	}
	for _, command := range []string{"resume", "run"} {
		for _, mode := range []string{"gone", "live", "stopped", "unknown", "unbound", "unbound gone", "unbound ends"} {
			row := command + " " + mode
			if want[row] == "" {
				continue // Only a resume continues the remembered session.
			}
			results := map[string]string{}
			for _, rt := range runtimes {
				results[rt.name] = independentResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin, command, mode)
				t.Logf("%s %s: %s", rt.name, row, results[rt.name])
			}
			got := strings.ReplaceAll(results["go"], "warning: "+flavor.Binary+": no launch preset is associated with this session; using its registered driver command\\n", "")
			if !strings.HasPrefix(got, want[row]) ||
				row == "resume unbound" && !strings.Contains(got, "error: Direct's session still runs in process ") ||
				row == "resume unbound ends" && (!strings.Contains(got, "Waiting for it to end") || !strings.Contains(got, "--resume")) ||
				row == "run unknown" &&
					(!strings.Contains(got, "error: The binding changed before launch. No new agent was launched; inspect the member and rerun this command") ||
						!strings.HasSuffix(got, " runtime=unknown,"+strconv.FormatUint(1<<31, 10))) {
				t.Errorf("Go %s = %s, want prefix %s", row, results["go"], want[row])
			}
		}
	}
}

// launchCoordinates matches the per-run values in the Digest hook's
// --launch JSON, as quoted inside the settings argument.
var launchCoordinates = regexp.MustCompile(`(\\?"(identity_id|binding_id|owner_pid|owner_start)\\?":)(\\?"[^"\\]*\\?"|[0-9]+)`)

func independentResumeOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, command, mode string) string {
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
"$1" "$4" Direct > "$2.out" 2> "$2.err"; printf '%s\n' "$?" > "$2.final.tmp" && /bin/mv "$2.final.tmp" "$2.final"
IFS= read -r keep
`, "fixture", executable, steps, panePath, command},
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
	pid, end := recordIndependentSession(t, ctx, root, session, mode)
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	storagetest.KnowStartOptions(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if mode == "stopped" {
		// Stop the recorded agent from the test's own private tmux server;
		// continue it before its cleanup kill.
		server.Run("run-shell", "/bin/kill -STOP "+strconv.Itoa(pid))
		t.Cleanup(func() { server.Run("run-shell", "/bin/kill -CONT "+strconv.Itoa(pid)) })
		// SIGSTOP takes effect when the kernel next schedules the process, so
		// a state read right after the signal can still be Running: wait,
		// bounded by the test context, for the observable stopped state.
		for {
			observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
			if err == nil && observed.State == runtime.Suspended {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("stopped runtime = %+v, %v", observed, err)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	if strings.HasPrefix(mode, "unbound") {
		detachOnlyBinding(t, root)
	}
	if err := os.WriteFile(steps+".go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if mode == "unbound ends" {
		// The agent ends only after the resume has said that it waits for it.
		for {
			if said, _ := os.ReadFile(steps + ".err"); strings.Contains(string(said), "Waiting for it to end") {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("the resume did not wait: %v", ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
		end()
	}
	poll("resume", steps+".final")
	status, _ := os.ReadFile(steps + ".final")
	stderr, _ := os.ReadFile(steps + ".err")
	argv, _ := os.ReadFile(args)
	// Each arm has its own executable (in the hook settings), private tmux
	// socket (in the border hint) and identity, binding and owner process
	// (in the Digest hook's launch coordinates).
	private := strings.NewReplacer(executable, "<tmt>", server.Socket, "<socket>")
	launched := launchCoordinates.ReplaceAllString(private.Replace(strings.TrimSpace(string(argv))), `$1<$2>`)
	outcome := "status=" + strings.TrimSpace(string(status)) + " argv=" + launched +
		" stderr=" + strings.ReplaceAll(private.Replace(strings.TrimSpace(string(stderr))), "\n", "\\n")
	if mode == "gone" {
		// The launched child exits at once: native admits it as an unreaped
		// zombie and finishes it (client_exit). Compare what that leaves.
		outcome += " exited=" + exitedLaunchRow(t, ctx, root, session)
	}
	if command == "run" && mode == "unknown" {
		// Native admit_foreground records nothing for the launched child when
		// can_admit is false (admission.rs:108-129): the old key stays.
		outcome += " runtime=" + recordedRuntime(t, ctx, root)
	}
	return outcome
}

// detachOnlyBinding leaves the remembered session, with the process that its
// last hook reported, and no binding: its host lost the marker while the agent
// keeps running.
func detachOnlyBinding(t *testing.T, root home.Root) {
	t.Helper()
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var bound core.Binding
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName("direct")
		if err != nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		if err != nil {
			return err
		}
		bound = *binding
		detached, err := tx.Bindings().Detach(bound, uint64(time.Now().UnixMilli()))
		if err == nil && !detached {
			t.Error("the binding was not detached")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	result, err := db.ExecContext(t.Context(), `UPDATE identity_session_preferences SET driver_state_version=3,
		driver_state=json_object('activity',json_object('session',provider_session_id,'pid',?,'start',?,
			'state','idle','turn',NULL,'sinceMs',1,'lastActivityMs',1))`,
		bound.Session.Runtime.PID, bound.Session.Runtime.StartIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		t.Fatalf("recorded activity rows = %d, %v", changed, err)
	}
}

// recordIndependentSession commits what an independently started Claude
// leaves after it exited: the first-key admission and the Started commit of
// a process that is now gone. end ends a process that still runs.
func recordIndependentSession(t *testing.T, ctx context.Context, root home.Root, session, mode string) (pid int, end func()) {
	t.Helper()
	var incarnation core.ProcessIncarnation
	end = func() {}
	if mode == "unknown" {
		// A PID no process observation can read: neither live nor gone.
		incarnation = core.ProcessIncarnation{PID: 1 << 31, StartIdentity: "ps-v1:unobservable"}
	} else {
		child := exec.Command("/bin/sleep", "60")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, child.Process.Pid)
		if err != nil || observed.State != runtime.Alive {
			_ = child.Process.Kill()
			_ = child.Wait()
			t.Fatalf("observe runtime = %+v, %v", observed, err)
		}
		incarnation = core.ProcessIncarnation{PID: uint64(observed.Incarnation.PID), StartIdentity: observed.Incarnation.Start}
		pid = child.Process.Pid
		end = sync.OnceFunc(func() {
			_ = child.Process.Kill()
			_ = child.Wait()
		})
		if mode == "gone" || mode == "unbound gone" {
			end()
		}
		t.Cleanup(end)
	}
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
	return pid, end
}

// recordedRuntime reads the Direct binding's recorded process and state.
// exitedLaunchRow is the binding a finished launch leaves: state, last
// transition, whether the runtime is a new child, the provider session
// (old, other or none), launch owner presence and plain program.
func exitedLaunchRow(t *testing.T, ctx context.Context, root home.Root, oldSession string) string {
	t.Helper()
	return exitedLaunchRowOf(t, ctx, root, "direct", oldSession)
}

// exitedLaunchRowOf is exitedLaunchRow for the member with this canonical name.
func exitedLaunchRowOf(t *testing.T, ctx context.Context, root home.Root, name, oldSession string) string {
	t.Helper()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	row := "none"
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName(name)
		if err != nil || identity == nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		if err != nil || binding == nil {
			return err
		}
		state := binding.Session
		last, session, plain := "none", "none", "none"
		if state.LastTransition != nil {
			last = *state.LastTransition
		}
		if state.ProviderSessionID != nil {
			session = map[bool]string{true: "old", false: "other"}[*state.ProviderSessionID == oldSession]
		}
		if state.PlainProgram != nil {
			plain = *state.PlainProgram
		}
		row = state.RuntimeState + "/" + last + "/runtime=" + strconv.FormatBool(state.Runtime != nil) +
			"/session=" + session + "/owner=" + strconv.FormatBool(state.LaunchOwner != nil) + "/plain=" + plain
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return row
}

func recordedRuntime(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var recorded string
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName("direct")
		if err != nil || identity == nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		if err != nil || binding == nil {
			return err
		}
		recorded = binding.Session.RuntimeState
		if runtime := binding.Session.Runtime; runtime != nil {
			recorded += "," + strconv.FormatUint(runtime.PID, 10)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return recorded
}
