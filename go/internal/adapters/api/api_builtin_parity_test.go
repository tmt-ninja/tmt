//go:build darwin || linux

package api

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// builtinAPIWorld is CLI-30 batch 2's built-in host: each runtime's own
// `__pty-serve` supervisor runs `run --host pty --save Member` with a
// fixture program that ends when the test creates its gate file. There is
// no tmux at all: TMUX and TMUX_PANE are cleared and PATH is private.
// Readiness is the supervisor's ready line; cleanup ends the exact
// supervisor and requires every recorded process gone.
type builtinAPIWorld struct {
	t        *testing.T
	ctx      context.Context
	rt       apiRuntime
	root     string
	sandbox  string
	env      []string
	gate     string
	memberID string
	pane     string
	tracked  map[int]sys.ProcessStart
}

var builtinPane = regexp.MustCompile(`pty_[0-9a-f]{32}`)

func forEachBuiltinAPIRuntime(t *testing.T, test func(t *testing.T, w *builtinAPIWorld)) {
	t.Helper()
	forEachLiveAPIRuntimeBinaries(t, func(t *testing.T, rt apiRuntime) {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		t.Cleanup(cancel)
		// Supervisor sockets sit under <root>/pty, so the sandbox is short.
		short, err := os.MkdirTemp("", "tmtapi-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(short) })
		sandbox, err := filepath.EvalSymlinks(short)
		if err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(sandbox, "state")
		for _, dir := range []string{filepath.Join(sandbox, "home"), filepath.Join(root, "pty")} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(sandbox, "home"),
			"XDG_CONFIG_HOME="+filepath.Join(sandbox, "config"), rt.homeKey+"="+root, "PATH="+clitest.ToolPath,
			"SHELL=/bin/sh", "TMT_EXECUTABLE="+rt.executable, "TMUX=", "TMUX_PANE=", "TMT_PTY_PANE=", "TMT_PTY_SOCKET=")
		w := &builtinAPIWorld{t: t, ctx: ctx, rt: rt, root: root, sandbox: sandbox, env: env,
			gate: filepath.Join(sandbox, "end-program"), pane: "pty_" + strings.Repeat("ab", 16),
			tracked: map[int]sys.ProcessStart{}}
		w.start()
		test(t, w)
	})
}

// start launches the supervisor and waits for its ready line, then for the
// member's running binding (bounded polling of durable state).
func (w *builtinAPIWorld) start() {
	t := w.t
	program := `until [ -e "$1" ]; do /bin/sleep 0.05; done`
	args := []string{"__pty-serve", filepath.Join(w.root, "pty"), w.pane, "80", "24",
		w.rt.executable, "run", "--host", "pty", "--no-channel", "--save", "--", "Member", "/bin/sh", "-c", program,
		"fixture", w.gate}
	supervisor := exec.CommandContext(context.WithoutCancel(w.ctx), w.rt.executable, args...)
	supervisor.Dir = w.sandbox
	supervisor.Env = w.env
	stdout, err := supervisor.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostics strings.Builder
	supervisor.Stderr = &diagnostics
	if err := clitest.Start(supervisor); err != nil {
		t.Fatal(err)
	}
	w.track(supervisor.Process.Pid)
	t.Cleanup(func() { w.stop(supervisor) })
	ready := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		ready <- line
	}()
	var launcher int
	select {
	case line := <-ready:
		if _, err := fmt.Sscanf(line, "ready %d", &launcher); err != nil || launcher <= 0 {
			t.Fatalf("%s supervisor readiness %q: %v; stderr=%s", w.rt.name, line, err, diagnostics.String())
		}
	case <-w.ctx.Done():
		t.Fatalf("%s supervisor never became ready; stderr=%s", w.rt.name, diagnostics.String())
	}
	w.track(launcher)
	// The supervisor holds the launch until a client confirms it, as native
	// pty::start_member's await_launch and Go's run do; the shared protocol
	// client is the test's, so both runtimes' supervisors take the same one.
	result, err := pty.AwaitMemberLaunch(w.ctx, home.Root{Dir: w.root}, w.pane, uint64(supervisor.Process.Pid))
	if err != nil || result.Exited != nil || result.Marker == "" {
		t.Fatalf("%s member launch: %+v, %v; stderr=%s", w.rt.name, result, err, diagnostics.String())
	}
	w.waitFor("the member's running built-in binding", func() bool {
		id, state := w.binding()
		w.memberID = id
		return id != "" && state == "running"
	})
}

func (w *builtinAPIWorld) track(pid int) {
	w.t.Helper()
	starts, ok := sys.ReadProcessStarts(w.ctx, []int{pid})
	if !ok || len(starts) != 1 {
		w.t.Fatalf("cannot observe owned process %d", pid)
	}
	w.tracked[pid] = starts[0]
}

// binding reads the member's identity id and runtime state from the store.
func (w *builtinAPIWorld) binding() (string, string) {
	db, err := sql.Open("sqlite", readOnlyOracleDSN(filepath.Join(w.root, w.rt.database)))
	if err != nil {
		return "", ""
	}
	defer db.Close()
	var id, state string
	_ = db.QueryRowContext(w.ctx, `SELECT b.identity_id, b.runtime_state FROM bindings b
		JOIN identities i ON i.id = b.identity_id WHERE i.canonical_name = 'member'`).Scan(&id, &state)
	return id, state
}

func (w *builtinAPIWorld) waitFor(label string, ready func() bool) {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(w.ctx, 20*time.Second)
	defer cancel()
	for !ready() {
		select {
		case <-ctx.Done():
			entries, _ := os.ReadDir(filepath.Join(w.root, "pty"))
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
				if strings.HasSuffix(entry.Name(), ".log") {
					if data, err := os.ReadFile(filepath.Join(w.root, "pty", entry.Name())); err == nil {
						w.t.Logf("%s: %s", entry.Name(), data)
					}
				}
			}
			id, state := w.binding()
			w.t.Fatalf("%s: timed out waiting for %s (binding %q %q, pty dir %v)", w.rt.name, label, id, state, names)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// stop ends the fixture program through its gate, then this world's exact
// supervisor, and requires every process the world recorded, or found under
// its supervisor, to be gone: a leak fails the test.
func (w *builtinAPIWorld) stop(supervisor *exec.Cmd) {
	t := w.t
	_ = os.WriteFile(w.gate, nil, 0o600)
	trackDescendants(t, w.env, w.tracked)
	if starts, ok := sys.ReadProcessStarts(context.Background(), []int{supervisor.Process.Pid}); ok && len(starts) == 1 &&
		starts[0].Seconds == w.tracked[supervisor.Process.Pid].Seconds {
		_ = sys.TerminateProcess(supervisor.Process)
	}
	done := make(chan struct{})
	go func() { _ = supervisor.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = supervisor.Process.Kill()
		<-done
		t.Errorf("%s supervisor %d did not end on SIGTERM", w.rt.name, supervisor.Process.Pid)
	}
	endOwnedProcesses(t, w.rt.name, w.tracked)
}

func processLiveAt(pid int, start sys.ProcessStart) bool {
	live, _ := processStateAt(pid, start)
	return live
}

// An unreadable process is neither proof of exit nor permission to signal.
func processStateAt(pid int, start sys.ProcessStart) (live, gone bool) {
	current, ok := sys.ReadProcessStarts(context.Background(), []int{pid})
	if !ok || len(current) != 1 {
		return false, false
	}
	now := current[0]
	gone = !now.SameStart(start) || now.State == 'X' || now.State == 'Z' && !now.Exiting
	return !gone, gone
}

// trackDescendants adds to tracked every live process whose parent chain
// reaches a tracked one, through one bounded ps. It runs before the tree's
// root is signalled: a process whose parent has ended is re-parented and can
// no longer be found from it.
//
// env is the world's own private environment: clitest refuses a command
// without one, which is how the walk this replaces listed nothing.
func trackDescendants(t *testing.T, env []string, tracked map[int]sys.ProcessStart) {
	t.Helper()
	res, err := clitest.RunSpec(context.Background(), ports.ProcessSpec{Path: "/bin/ps", Args: []string{"-A", "-o", "pid=,ppid="},
		Env: env, Timeout: 10 * time.Second, MaxOut: 4 << 20})
	if err != nil || res.ExitCode != 0 || res.Truncated {
		t.Errorf("the process table could not be read, so descendants are not tracked: %+v (%v)", res, err)
		return
	}
	children := map[int][]int{}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		var child, parent int
		if _, err := fmt.Sscanf(strings.TrimSpace(line), "%d %d", &child, &parent); err == nil {
			children[parent] = append(children[parent], child)
		}
	}
	queue := make([]int, 0, len(tracked))
	for pid := range tracked {
		queue = append(queue, pid)
	}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if len(children[pid]) == 0 || !processLiveAt(pid, tracked[pid]) {
			continue
		}
		for _, child := range children[pid] {
			if _, seen := tracked[child]; seen {
				continue
			}
			starts, ok := sys.ReadProcessStarts(context.Background(), []int{child})
			if !ok || len(starts) != 1 {
				t.Errorf("cannot inspect descendant %d of %d", child, pid)
				continue
			}
			if starts[0].Parent != pid {
				continue
			}
			tracked[child] = starts[0]
			queue = append(queue, child)
		}
	}
}

// endOwnedProcesses requires every tracked process to be gone within five
// seconds. One that is not is a leak and fails the test; it is then killed,
// by its exact PID and only while its start identity is still the recorded
// one, so that no process of the test outlives the test binary.
func endOwnedProcesses(t *testing.T, runtime string, tracked map[int]sys.ProcessStart) {
	t.Helper()
	endOwnedProcessesUntil(t, runtime, tracked, time.Now().Add(5*time.Second))
}

func endOwnedProcessesUntil(t *testing.T, runtime string, tracked map[int]sys.ProcessStart, deadline time.Time) {
	t.Helper()
	for pid, start := range tracked {
		gone := func() bool {
			_, ended := processStateAt(pid, start)
			return ended
		}
		for !gone() {
			if time.Now().Before(deadline) {
				time.Sleep(25 * time.Millisecond)
				continue
			}
			t.Errorf("%s leaked process %d", runtime, pid)
			if process, err := os.FindProcess(pid); err != nil {
				t.Errorf("find leaked process %d: %v", pid, err)
			} else if processLiveAt(pid, start) {
				if err := process.Kill(); err != nil {
					t.Errorf("kill leaked process %d: %v", pid, err)
				}
			}
			killed := time.Now().Add(2 * time.Second)
			for !gone() && time.Now().Before(killed) {
				time.Sleep(25 * time.Millisecond)
			}
			if !gone() {
				t.Errorf("%s process %d exit unconfirmed after cleanup", runtime, pid)
			}
			break
		}
	}
}

func (w *builtinAPIWorld) api(operation, input string) (int, string) {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.rt.executable, Args: []string{"api"}, Dir: w.sandbox,
		Env: w.env, Stdin: []byte(`{"version":1,"operation":"` + operation + `","input":` + input + `}`),
		Timeout: 20 * time.Second, MaxOut: 4 << 20})
	if err != nil {
		w.t.Fatalf("%s: %v", operation, err)
	}
	return res.ExitCode, strings.TrimSpace(string(res.Stdout)) + "|" + string(res.Stderr)
}

// TestAPIBuiltinMemberResumeAndRelaunchMatchNativeBytes is CLI-30 batch 2's
// built-in slice, live rows: terminal.stream and terminal.resume on a live
// built-in member, terminal.relaunch refused while its program runs, then,
// once the program ended, terminal.relaunch of a shell and a re-read.
func TestAPIBuiltinMemberResumeAndRelaunchMatchNativeBytes(t *testing.T) {
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	answers := map[string][]string{}
	forEachBuiltinAPIRuntime(t, func(t *testing.T, w *builtinAPIWorld) {
		normalize := func(text string) string {
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
			text = builtinPane.ReplaceAllString(text, "<pane>")
			return clock.ReplaceAllString(text, `$1:0`)
		}
		var got []string
		call := func(operation, input string) {
			status, answer := w.api(operation, input)
			got = append(got, fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer)))
		}
		member := `{"identityId":"` + w.memberID + `"}`
		call("terminal.stream", member)
		call("terminal.resume", member)
		call("terminal.relaunch", `{"identityId":"`+w.memberID+`","kind":"shell"}`)
		if err := os.WriteFile(w.gate, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		// Readiness is the supervisor's own report that the program ended:
		// the launcher records the end in the store before it exits, so the
		// binding row alone runs ahead of the supervisor.
		w.waitFor("the supervisor to report the program's end", func() bool {
			_, state := w.binding()
			status, answer := w.api("terminal.stream", member)
			return state != "running" && status == 0 && strings.Contains(answer, `"ended":{`)
		})
		call("terminal.relaunch", `{"identityId":"`+w.memberID+`","kind":"shell"}`)
		call("terminal.stream", member)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	native, ok := answers["native"]
	if !ok {
		return
	}
	for i, goAnswer := range answers["go"] {
		if goAnswer != native[i] {
			t.Errorf("built-in member answer differs\n    go: %s\nnative: %s", goAnswer, native[i])
		}
	}
}

// TestAPIOfflineRelaunchMatchesNativeBytes is the built-in slice's offline
// rows: native relaunch_offline for an identity with no binding. A shell
// needs a kept terminal, and a resume or new session needs the folder the
// built-in capture recorded; with none, nothing starts.
func TestAPIOfflineRelaunchMatchesNativeBytes(t *testing.T) {
	answers := map[string][]string{}
	forEachLiveAPIRuntimeBinaries(t, func(t *testing.T, rt apiRuntime) {
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		sandbox := t.TempDir()
		root := filepath.Join(sandbox, "state")
		env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(sandbox, "home"),
			"XDG_CONFIG_HOME="+filepath.Join(sandbox, "config"), rt.homeKey+"="+root, "PATH="+clitest.ToolPath,
			"SHELL=/bin/sh", "TMT_EXECUTABLE="+rt.executable, "TMUX=", "TMUX_PANE=")
		run := func(stdin string, args ...string) ports.Bounded {
			res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: rt.executable, Args: args, Dir: sandbox, Env: env,
				Stdin: []byte(stdin), Timeout: 20 * time.Second, MaxOut: 4 << 20})
			if err != nil {
				t.Fatalf("%v: %v", args, err)
			}
			return res
		}
		created := run("", "identity", "create", "Offline", "--json")
		id := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`).FindString(string(created.Stdout))
		if created.ExitCode != 0 || id == "" {
			t.Fatalf("identity create = %d %s %s", created.ExitCode, created.Stdout, created.Stderr)
		}
		var got []string
		for _, kind := range []string{"shell", "resume", "new"} {
			input := `{"identityId":"` + id + `","kind":"` + kind + `"}`
			res := run(`{"version":1,"operation":"terminal.relaunch","input":`+input+`}`, "api")
			got = append(got, fmt.Sprintf("relaunch %s -> %d %s|%s", kind, res.ExitCode,
				strings.ReplaceAll(strings.TrimSpace(string(res.Stdout)), id, "<offline>"), res.Stderr))
		}
		if entries, err := os.ReadDir(filepath.Join(root, "pty")); err == nil && len(entries) != 0 {
			t.Errorf("%s: an offline relaunch left pty files %v", rt.name, entries)
		}
		answers[rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("offline relaunch differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

// TestAPIStopRunningAgentMatchesNativeBytes is the batch-2 stop of a running
// agent: a built-in `run --host pty --save -- Agent claude` with the
// fakeclaude fixture (private PATH and CLAUDE_CONFIG_DIR, never a real
// provider), its session remembered by the SessionStart hook, then
// identity.stop. One world keeps the pane (close=false, then a repeat),
// another closes it (close=true). Each row records whether the fake's exact
// pid survived. Cleanup ends the world's exact supervisor; a leak fails.
func TestAPIStopRunningAgentMatchesNativeBytes(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "claude")
	args := []string{"-o", fake}
	if flavor.NativeCompatible {
		args = append(args, "-tags", "nativecompat")
	}
	if body, err := clitest.FixtureBuild(t.Context(), append(args, "../../../test/fixtures/fakeclaude")...).CombinedOutput(); err != nil {
		t.Fatalf("build fakeclaude: %v\n%s", err, body)
	}
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	answers := map[string][]string{}
	forEachLiveAPIRuntimeBinaries(t, func(t *testing.T, rt apiRuntime) {
		var got []string
		for _, closing := range []bool{false, true} {
			got = append(got, stopAgentOutcome(t, rt, filepath.Dir(fake), closing, uuid)...)
		}
		answers[rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if native, ok := answers["native"]; ok {
		for i, goAnswer := range answers["go"] {
			if goAnswer != native[i] {
				t.Errorf("stop of a running agent differs\n    go: %s\nnative: %s", goAnswer, native[i])
			}
		}
	}
}

func stopAgentOutcome(t *testing.T, rt apiRuntime, bin string, closing bool, uuid *regexp.Regexp) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	short, err := os.MkdirTemp("", "tmtapi-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	sandbox, err := filepath.EvalSymlinks(short)
	if err != nil {
		t.Fatal(err)
	}
	root, claudeDir := filepath.Join(sandbox, "state"), filepath.Join(sandbox, "claude-fixture")
	for _, dir := range []string{root, claudeDir, filepath.Join(sandbox, "home")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(sandbox, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(sandbox, "config"), rt.homeKey+"="+root, "PATH="+bin+":"+clitest.ToolPath,
		"SHELL=/bin/sh", "TMT_EXECUTABLE="+rt.executable, "TMUX=", "TMUX_PANE=", "TMT_PTY_PANE=", "TMT_PTY_SOCKET=",
		"TMT_FAKE_CLAUDE="+claudeDir, "CLAUDE_CONFIG_DIR="+filepath.Join(sandbox, "claude-config"))
	run := func(stdin string, args ...string) ports.Bounded {
		res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: rt.executable, Args: args, Dir: sandbox, Env: env,
			Stdin: []byte(stdin), Timeout: 30 * time.Second, MaxOut: 4 << 20})
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return res
	}
	query := func(statement string, dest ...any) bool {
		db, err := sql.Open("sqlite", readOnlyOracleDSN(filepath.Join(root, rt.database)))
		if err != nil {
			return false
		}
		defer db.Close()
		return db.QueryRowContext(ctx, statement).Scan(dest...) == nil
	}
	waitFor := func(label string, ready func() bool) {
		t.Helper()
		bounded, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		for !ready() {
			select {
			case <-bounded.Done():
				t.Fatalf("%s: timed out waiting for %s", rt.name, label)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	tracked := map[int]sys.ProcessStart{}
	track := func(pid int) {
		if starts, ok := sys.ReadProcessStarts(ctx, []int{pid}); ok && len(starts) == 1 {
			tracked[pid] = starts[0]
		}
	}
	var supervisor int
	t.Cleanup(func() {
		trackDescendants(t, env, tracked)
		if start, ok := tracked[supervisor]; ok && processLiveAt(supervisor, start) {
			if process, err := os.FindProcess(supervisor); err == nil {
				_ = sys.TerminateProcess(process)
			}
		}
		endOwnedProcesses(t, rt.name, tracked)
	})
	launched := run("", "run", "--host", "pty", "--save", "--", "Agent", "claude")
	// The supervisor is detached: its recorded PID is the only handle the
	// cleanup has, so it is waited for rather than read once.
	bounded, stopWaiting := context.WithTimeout(ctx, 20*time.Second)
	for !query(`SELECT server_pid FROM bindings`, &supervisor) || supervisor <= 0 {
		select {
		case <-bounded.Done():
			stopWaiting()
			t.Fatalf("%s run = %d %s %s", rt.name, launched.ExitCode, launched.Stdout, launched.Stderr)
		case <-time.After(25 * time.Millisecond):
		}
	}
	stopWaiting()
	track(supervisor)
	trackDescendants(t, env, tracked)
	var pane, id string
	waitFor("the agent's binding", func() bool {
		return query(`SELECT b.pane_id, b.identity_id FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE i.canonical_name = 'agent'`, &pane, &id)
	})
	waitFor("the fake's ready report", func() bool { _, err := os.Stat(filepath.Join(claudeDir, "ready")); return err == nil })
	evidence, err := pty.ObservePane(ctx, home.Root{Dir: root}, pane)
	if err != nil {
		t.Fatalf("%s pane evidence: %v", rt.name, err)
	}
	if _, err := pty.DeliverPane(ctx, home.Root{Dir: root}, evidence, "startup", 50*time.Millisecond, false); err != nil {
		t.Fatalf("%s startup step: %v", rt.name, err)
	}
	var remembered string
	waitFor("the remembered session", func() bool {
		return query(`SELECT provider_session_id FROM identity_session_preferences WHERE provider_session_id IS NOT NULL`, &remembered)
	})
	var fakePID int
	if !query(`SELECT runtime_pid FROM bindings`, &fakePID) || fakePID <= 0 {
		t.Fatalf("%s: no recorded agent process", rt.name)
	}
	track(fakePID)
	fakeStart := tracked[fakePID]
	var got []string
	stop := func() {
		input := fmt.Sprintf(`{"identityId":"%s","expectedName":"Agent","close":%t}`, id, closing)
		res := run(`{"version":1,"operation":"identity.stop","input":`+input+`}`, "api")
		answer := strings.NewReplacer(id, "<agent>", root, "<root>").Replace(strings.TrimSpace(string(res.Stdout)))
		got = append(got, fmt.Sprintf("close=%t stop -> %d %s|%s | fake alive=%t", closing, res.ExitCode,
			uuid.ReplaceAllString(answer, "<id>"), res.Stderr, processLiveAt(fakePID, fakeStart)))
	}
	stop()
	if !closing {
		// The repeat follows the supervisor's own report that the stopped
		// program ended, not the moment the first answer returned.
		waitFor("the supervisor to report the stopped program's end", func() bool {
			res := run(`{"version":1,"operation":"terminal.stream","input":{"identityId":"`+id+`"}}`, "api")
			return res.ExitCode == 0 && strings.Contains(string(res.Stdout), `"ended":{`)
		})
		stop()
	}
	return got
}
