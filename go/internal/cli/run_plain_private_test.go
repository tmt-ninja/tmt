package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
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

// plainWaiter is a plain foreground program: it reports that it runs, waits
// for the test, then exits 3.
const plainWaiter = "#!/bin/sh\n: > \"$1.ready\"\nuntil [ -e \"$1.go\" ]; do /bin/sleep 0.02; done\nexit 3\n"

// plainTrapper is plainWaiter that records its parent, the run process. A
// TERM or HUP it receives is recorded, then it exits 0 once the test allows.
const plainTrapper = "#!/bin/sh\n" +
	"trap ': > \"$1.signal\"; until [ -e \"$1.go\" ]; do /bin/sleep 0.02; done; exit 0' TERM HUP\n" +
	"printf '%s\\n' \"$PPID\" > \"$1.tmp\" && /bin/mv \"$1.tmp\" \"$1.run\"\n" +
	": > \"$1.ready\"\nuntil [ -e \"$1.go\" ]; do /bin/sleep 0.02; done\nexit 3\n"

// TestRunPlainProgramMatchesNative pins native run.rs and admission.rs for a
// command no driver claims (CLI-27) in a private tmux pane: the admitted
// session and plain_program, the basic-driver basename rule, the exited and
// stopped admissions, the preset capture and replacement, the settings
// refusal, and the exit status. A TERM or HUP sent to run reaches only its
// direct child, and run waits for that child's own status (interactive.rs).
func TestRunPlainProgramMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	// A basic driver executable on PATH (native descriptor opencode).
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(plainWaiter), 0o700); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	modes := []string{"plain", "basic-path", "basic-abs", "replace", "exited", "stopped", "model", "recorded-ended", "term", "hup"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			results[rt.name][mode] = runPlainOutcome(t, ctx, rt.executable, rt.rootKey, bin, mode)
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
		}
	}
	running := "during=running/started/plain=%s/owned final=ended/ended/plain=-/owned"
	want := map[string][]string{
		"plain": {"run=3 ", fmt.Sprintf(running, "waiter"),
			`preset={"effort":null,"env":{},"executable":"<world>/waiter","model":null}`},
		"basic-path": {"run=3 ", fmt.Sprintf(running, "-"), `"executable":"opencode"`},
		"basic-abs":  {"run=3 ", fmt.Sprintf(running, "-"), `"executable":"<world>/alt/opencode"`},
		"replace":    {"run=3 ", fmt.Sprintf(running, "waiter"), `"executable":"<world>/waiter"`},
		"exited":     {"run=0 ", "final=ended/ended/"},
		"stopped":    {"run=4 ", "final=ended/ended/"},
		"model": {"run=1 ", "--model and --effort need a known agent whose driver can apply them; pass other flags after the command instead. No agent was launched",
			"final=none"},
		"recorded-ended": {"stop=already_ended"},
		"term":           {"run=0 ", fmt.Sprintf(running, "trapper"), `"executable":"<world>/trapper"`},
		"hup":            {"run=0 ", fmt.Sprintf(running, "trapper"), `"executable":"<world>/trapper"`},
	}
	for mode, parts := range want {
		for _, part := range parts {
			if !strings.Contains(results["go"][mode], part) {
				t.Fatalf("Go run %s = %s; missing %q", mode, results["go"][mode], part)
			}
		}
	}
	if native, ok := results["native"]; ok {
		for _, mode := range modes {
			if native[mode] != results["go"][mode] {
				t.Fatalf("run %s\nGo:     %s\nnative: %s", mode, results["go"][mode], native[mode])
			}
		}
	}
}

func runPlainOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, mode string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir := filepath.Join(world, "claude-fixture")
	for _, dir := range []string{claudeDir, filepath.Join(world, "alt")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{filepath.Join(world, "waiter"), filepath.Join(world, "alt", "opencode")} {
		if err := os.WriteFile(path, []byte(plainWaiter), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(world, "trapper"), []byte(plainTrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"), "TMT_FAKE_CLAUDE="+claudeDir)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	waiter := filepath.Join(world, "step.p")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "run", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
/bin/stty -echo || exit
W="$5"
case "$4" in
plain) "$1" run Worker "$W/waiter" "$2.p" 2> "$2.err" ;;
term|hup) "$1" run Worker "$W/trapper" "$2.p" 2> "$2.err" ;;
basic-path) "$1" run Worker opencode "$2.p" 2> "$2.err" ;;
basic-abs) "$1" run Worker "$W/alt/opencode" "$2.p" 2> "$2.err" ;;
replace)
  "$1" run --save Worker claude 2> "$2.pre.err"; printf '%s\n' "$?" > "$2.pre"
  "$1" run Worker "$W/waiter" "$2.p" 2> "$2.err" ;;
exited) "$1" run Worker /usr/bin/true 2> "$2.err" ;;
recorded-ended) "$1" run --save Worker claude 2> "$2.err" ;;
stopped) "$1" run Worker /bin/sh -c 'kill -STOP $$; exit 4' 2> "$2.err" ;;
model) "$1" run --model m Worker /usr/bin/true 2> "$2.err" ;;
esac
printf '%s\n' "$?" > "$2.tmp" && /bin/mv "$2.tmp" "$2.out"
IFS= read -r keep
`, "fixture", executable, steps, panePath, mode, world},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(steps + ".err")
				t.Fatalf("%s %s: %s: %v; stderr %q", filepath.Base(executable), mode, what, ctx.Err(), stderr)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	if mode == "replace" || mode == "recorded-ended" {
		poll("claude ready", func() bool { return exists(filepath.Join(claudeDir, "ready")) })
		if mode == "recorded-ended" {
			server.Run("send-keys", "-t", pane.PaneID, "-l", "startup")
			server.Run("send-keys", "-t", pane.PaneID, "Enter")
			poll("claude startup completed", func() bool { return exists(filepath.Join(claudeDir, "startup")) })
			if readPlainStopSnapshot(t, ctx, root).resume.Selected == nil {
				t.Fatal("Claude startup did not record the private agent session")
			}
		}
		server.Run("send-keys", "-t", pane.PaneID, "-l", "exit")
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
		if mode == "replace" {
			poll("claude exit", func() bool { return exists(steps + ".pre") })
		}
	}
	run := func(args ...string) ports.Bounded {
		t.Helper()
		out, err := clitest.RunSpec(ctx, ports.ProcessSpec{
			Path: executable, Args: args, Dir: world, Env: env, Timeout: 8 * time.Second, MaxOut: 16 << 10,
		})
		if err != nil || out.Truncated {
			t.Fatalf("%v: exit %d, %q %q (%v)", args, out.ExitCode, out.Stdout, out.Stderr, err)
		}
		return out
	}
	panePID := func() string {
		return strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.PaneID, "#{pane_pid}"))
	}
	during := ""
	switch mode {
	case "plain", "basic-path", "basic-abs", "replace":
		poll("program ready", func() bool { return exists(waiter + ".ready") })
		poll("program admitted", func() bool {
			during = plainSessionRow(t, ctx, root)
			return strings.HasPrefix(during, "running/")
		})
		if mode == "plain" {
			assertPlainStopRefusal(t, ctx, root, "running", run, panePID)
			if out := run("identity", "create", "Detached", "--json"); out.ExitCode != 0 {
				t.Fatalf("create unbound control: %d %q %q", out.ExitCode, out.Stdout, out.Stderr)
			}
			assertPlainStopOutcome(t, run("stop", "Detached", "--close", "--json"), "not_running", "none")
		}
		if err := os.WriteFile(waiter+".go", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	case "term", "hup":
		poll("program ready", func() bool { return exists(waiter+".ready") && exists(waiter+".run") })
		poll("program admitted", func() bool {
			during = plainSessionRow(t, ctx, root)
			return strings.HasPrefix(during, "running/")
		})
		raw, err := os.ReadFile(waiter + ".run")
		if err != nil {
			t.Fatal(err)
		}
		runPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || runPID <= 1 {
			t.Fatalf("run PID %q: %v", raw, err)
		}
		// Signalled from inside the private tmux server, like the stopped case.
		sig := strings.ToUpper(mode)
		server.Run("new-window", "-d", "/bin/kill -"+sig+" "+strconv.Itoa(runPID))
		poll("signal reaches the child or run exits", func() bool { return exists(waiter+".signal") || exists(steps+".out") })
		if !exists(waiter + ".signal") {
			status, _ := os.ReadFile(steps + ".out")
			t.Fatalf("%s %s: run exited %q before forwarding %s to its child", filepath.Base(executable), mode,
				strings.TrimSpace(string(status)), sig)
		}
		if exists(steps + ".out") {
			t.Fatalf("%s %s: run exited before its child", filepath.Base(executable), mode)
		}
		if err := os.WriteFile(waiter+".go", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	case "stopped":
		// The child is continued once it is admitted and has stopped itself.
		var pid int
		poll("stopped admission", func() bool {
			during = plainSessionRow(t, ctx, root)
			pid = plainRuntimePID(t, ctx, root)
			if during == "none" || pid <= 0 {
				return false
			}
			observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
			return err == nil && observed.State == runtime.Suspended
		})
		during = plainSessionRow(t, ctx, root)
		// Continued from inside the private tmux server.
		server.Run("new-window", "-d", "/bin/kill -CONT "+strconv.Itoa(pid))
	}
	poll("run exit", func() bool { return exists(steps + ".out") })
	final := plainSessionRow(t, ctx, root)
	if mode == "exited" {
		assertPlainStopRefusal(t, ctx, root, "ended", run, panePID)
	}
	if mode == "recorded-ended" {
		before := panePID()
		assertPlainStopOutcome(t, run("stop", "Worker", "--json"), "already_ended", "")
		if before == "" || panePID() != before {
			t.Fatal("stopping the recorded ended agent changed its pane")
		}
		return "stop=already_ended"
	}
	status, _ := os.ReadFile(steps + ".out")
	stderr, _ := os.ReadFile(steps + ".err")
	text := strings.Join(strings.Fields(string(stderr)), " ")
	text = strings.ReplaceAll(text, server.Socket, "<socket>")
	text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
	outcome := "run=" + strings.TrimSpace(string(status)) + " " + text
	// The exited and stopped children race their one observation, in native
	// as in Go (both usually see them still running), so only the settled
	// state is compared; storage tests pin the exited and stopped arms.
	if mode == "exited" || mode == "stopped" {
		t.Logf("%s %s: during=%s final=%s", filepath.Base(executable), mode, during, final)
		return outcome + " final=" + strings.Join(strings.Split(final, "/")[:2], "/") + "/"
	}
	if during != "" {
		outcome += " during=" + during
	}
	return outcome + " final=" + final + " preset=" + plainPreset(t, ctx, root, world, bin)
}

type plainStopSnapshot struct {
	resume        *core.ResumeSnapshot
	cursor, usage uint64
}

func readPlainStopSnapshot(t *testing.T, ctx context.Context, root home.Root) plainStopSnapshot {
	t.Helper()
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var snapshot plainStopSnapshot
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := core.ResolveIdentity(tx.Identities(), "Worker")
		if err != nil || identity == nil {
			return err
		}
		snapshot.resume, err = tx.Bindings().ReadResume(identity.ID)
		return err
	})
	if err != nil || snapshot.resume == nil || snapshot.resume.PriorBinding == nil {
		t.Fatalf("read private stop evidence: %+v (%v)", snapshot, err)
	}
	snapshot.cursor, snapshot.usage, err = store.ReadChangeCursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func assertPlainStopRefusal(t *testing.T, ctx context.Context, root home.Root, state string,
	run func(...string) ports.Bounded, panePID func() string) {
	t.Helper()
	const want = "The member has no recorded agent session, so its process cannot be proven; no agent was stopped."
	before := readPlainStopSnapshot(t, ctx, root)
	session := before.resume.PriorBinding.Session
	pane := panePID()
	if before.resume.Selected != nil || session.RuntimeState != state || pane == "" {
		t.Fatalf("private plain stop precondition: state %q, pane %q, selection %+v", session.RuntimeState, pane, before.resume.Selected)
	}
	for _, options := range [][]string{nil, {"--close"}} {
		args := append([]string{"stop", "Worker"}, options...)
		out := run(append(args, "--json")...)
		var report struct {
			Error struct{ Code, Message string }
		}
		if out.ExitCode != 1 || len(out.Stderr) != 0 || json.Unmarshal(out.Stdout, &report) != nil ||
			report.Error.Code != "RESUME_UNAVAILABLE" || report.Error.Message != want {
			t.Fatalf("%v JSON: exit %d, %q %q", args, out.ExitCode, out.Stdout, out.Stderr)
		}
		human := run(args...)
		if human.ExitCode != 1 || len(human.Stdout) != 0 ||
			string(human.Stderr) != "error: "+strings.TrimSuffix(want, ".")+"\n" {
			t.Fatalf("%v human: exit %d, %q %q", args, human.ExitCode, human.Stdout, human.Stderr)
		}
	}
	if after := readPlainStopSnapshot(t, ctx, root); !reflect.DeepEqual(before, after) || panePID() != pane {
		t.Fatal("plain stop refusal changed the stored snapshot, a change cursor, or the pane")
	}
	if state == "running" {
		if session.Runtime == nil {
			t.Fatal("running fixture has no recorded process")
		}
		expected := runtime.Incarnation{PID: int(session.Runtime.PID), Start: session.Runtime.StartIdentity}
		observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, expected.PID)
		if err != nil || observed.Match(expected) != runtime.Alive {
			t.Fatalf("plain stop refusal changed the running process: %+v (%v)", observed, err)
		}
	}
}

func assertPlainStopOutcome(t *testing.T, out ports.Bounded, outcome, pane string) {
	t.Helper()
	var result stopReport
	if out.ExitCode != 0 || len(out.Stderr) != 0 || json.Unmarshal(out.Stdout, &result) != nil ||
		result.Outcome != outcome || result.Pane != pane {
		t.Fatalf("stop control: exit %d, %q %q, want outcome %s pane %q", out.ExitCode, out.Stdout, out.Stderr, outcome, pane)
	}
}

// plainSessionRow is the binding session: state/transition/plain/owned,
// where owned means a launch owner and a distinct runtime are recorded.
func plainSessionRow(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state, transition, plain sql.NullString
	var ownerPID, runtimePID sql.NullInt64
	err = db.QueryRowContext(ctx, `SELECT runtime_state, last_transition, plain_program, launch_owner_pid, runtime_pid
		FROM bindings`).Scan(&state, &transition, &plain, &ownerPID, &runtimePID)
	if err == sql.ErrNoRows || err != nil && strings.Contains(err.Error(), "no such table") {
		return "none"
	}
	if err != nil {
		t.Fatal(err)
	}
	value := func(v sql.NullString) string {
		if !v.Valid {
			return "-"
		}
		return v.String
	}
	owned := "unowned"
	if ownerPID.Valid && runtimePID.Valid && ownerPID.Int64 != runtimePID.Int64 {
		owned = "owned"
	}
	return value(state) + "/" + value(transition) + "/plain=" + value(plain) + "/" + owned
}

func plainRuntimePID(t *testing.T, ctx context.Context, root home.Root) int {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var pid sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT runtime_pid FROM bindings`).Scan(&pid); err != nil || !pid.Valid {
		return 0
	}
	return int(pid.Int64)
}

// plainPreset is the remembered launch preset without its owner and binding
// coordinates, with the private paths masked.
func plainPreset(t *testing.T, ctx context.Context, root home.Root, world, bin string) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var document string
	if err := db.QueryRowContext(ctx, `SELECT value FROM identity_metadata WHERE key = 'resume.launch'`).Scan(&document); err != nil {
		return "none"
	}
	var preset map[string]any
	if err := json.Unmarshal([]byte(document), &preset); err != nil {
		return "invalid"
	}
	kept := map[string]any{}
	for _, key := range []string{"executable", "model", "effort", "env"} {
		kept[key] = preset[key]
	}
	if kept["env"] == nil {
		kept["env"] = map[string]any{}
	}
	encoded, _ := json.Marshal(kept)
	text := strings.ReplaceAll(string(encoded), world, "<world>")
	text = strings.ReplaceAll(text, bin, "<bin>")
	return text
}
