//go:build darwin || linux

package cli

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// GO1-15 step 5a: native run.rs resume --move with move_session::move_binding.
// Worker's fake Claude runs in pane A; resume --move from pane B stops it with
// one TERM through the verified stop, moves the binding and resumes the same
// session in B. The refusals: the identity's own pane, a destination with an
// ownership marker, an old agent that is the pane process (nothing is
// signalled), an old binding whose recorded session is stale, and an old
// pane carrying another identity's marker (never cleared). Go and
// native report the same status, stderr and binding.
func TestResumeMoveMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "codex"), "../../test/fixtures/fakeprovider")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	modes := []string{"move", "same", "marker", "pane-process", "stale", "other-session", "foreign", "switch", "handoff-changed", "handoff-reported", "talk-blank", "talk-approval",
		"move-driver", "move-unbound", "move-driver-same", "starting", "starting-plain"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			option := tmux.AgentOption
			// Each mode is its own subtest, so its private tmux server and
			// panes end with the mode instead of piling up until the test ends.
			t.Run(rt.name+"/"+mode, func(t *testing.T) {
				results[rt.name][mode] = resumeMoveOutcome(t, ctx, rt.executable, rt.rootKey, option, bin, claudeFake, mode)
				t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
			})
		}
	}
	want := map[string][]string{
		"move": {"move=0 ", "pane=B resumed=true", "markerA=none", "replied=false"},
		// GO1-15 5b: a switch from another pane asks the old agent once to
		// save its notes (it answers through the runtime under test), then
		// moves and launches the selected driver here.
		"switch": {"move=0 ", "pane=B resumed=false", "markerA=none", "replied=true", "codex=launched"},
		// --driver always moves (native parser.rs move_running): with --move
		// it is the same switch.
		"move-driver": {"move=0 ", "pane=B resumed=false", "markerA=none", "replied=true", "codex=launched"},
		// CLI-29b2: native move_binding returns None and run.rs:518-523 binds
		// through bind_existing_identity. With no current binding
		// (move_session.rs:114-115) the move is an ordinary resume here.
		"move-unbound": {"move=0 ", "pane=B resumed=true"},
		// A same-pane switch (move_session.rs:127-140): check_process, then
		// the ordinary bind with the handoff; nothing is stopped.
		"move-driver-same": {"move=0 ", "pane=A", "codex=launched"},
		// Native host send reads no screen: a talk reaches a fake Claude whose
		// screen is blank or shows an approval prompt, which answers it.
		"talk-blank":    {"move=0 ", "pane=A", "replied=true", "codex=none"},
		"talk-approval": {"move=0 ", "pane=A", "replied=true", "codex=none"},
		// The old attachment changed while the handoff waited: no stop.
		"handoff-changed": {"move=5 ", "The old attachment changed during handoff; no stop was requested. No new agent was launched",
			"pane=A", "markerA=owned", "replied=true", "codex=none"},
		// What the agent reported while the handoff waited is no change.
		"handoff-reported": {"move=0 ", "pane=B resumed=false", "markerA=none", "replied=true", "codex=launched"},
		// Another identity's marker in the old pane: the pane is no longer
		// Worker's, and the marker is never cleared.
		"foreign": {"move=5 ", "recorded for Worker, now carries the mark of another member, 'Worker', so no agent was stopped there. No new agent was launched",
			"Clear the old record with: <tmt> ls; then run: <tmt> resume -- Worker", "pane=A", "paneA=alive", "markerA=foreign"},
		// The member is here already, so there is nothing to move: it resumes.
		"same":   {"move=0 ", "pane=A resumed=true", "markerA=owned"},
		"marker": {"move=5 ", "This pane already belongs to another member. Nothing was changed. Run the command in another pane. No new agent was launched", "pane=A"},
		// Another command starts Worker again in pane A and its agent is not
		// recorded yet: a second start would open the session twice.
		"starting":       {"move=5 ", "Another command is starting Worker in tmux pane ", "<paneA>. No new agent was launched hint: If no agent comes up there, press Ctrl-C in that pane and run this command again. Go to it with: <tmt> focus -- Worker pane=A", "markerA=owned"},
		"starting-plain": {"move=5 ", "Another command is starting Worker in tmux pane ", "<paneA>. No new agent was launched hint: If no agent comes up there, press Ctrl-C in that pane and run this command again. Go to it with: <tmt> focus -- Worker pane=A", "markerA=owned"},
		"pane-process": {"move=5 ", "Worker's agent is the only process of pane ", "It was not stopped. Exit it there. No new agent was launched",
			"pane=A", "paneA=alive"},
		// The old binding names another session than the remembered one. That
		// refuses a stop, but an agent that has ended needs none.
		"stale":         {"move=0 ", "pane=B resumed=true", "markerA=none"},
		"other-session": {"move=5 ", "Worker is already running in tmux pane ", "runs another session than the one that TMT remembers, so it was not stopped", "pane=A", "markerA=owned"},
	}
	for mode, parts := range want {
		got := results["go"][mode]
		for _, part := range parts {
			if !strings.Contains(got, part) {
				t.Fatalf("Go resume --move %s = %s; missing %q", mode, got, part)
			}
		}
		// move-unbound falls through to the ordinary bind, which resumes here
		// (native move_session.rs:114-115 then bind_existing_identity).
		if mode != "move" && mode != "move-unbound" && mode != "same" && mode != "stale" && strings.Contains(got, "resumed=true") {
			t.Fatalf("Go resume --move %s launched: %s", mode, got)
		}
	}
}

// TestResumeMoveIntoMemberMatchesNative runs the resume a built-in member
// re-enters (run_command/pty.rs) with the member as the move's destination:
// --move and --driver each stop the old agent in a tmux pane and bind and
// launch in the member.
func TestResumeMoveIntoMemberMatchesNative(t *testing.T) {
	// Every fixture lives under /tmp, so the member's socket path stays
	// short and the provider guard still treats the fixtures as private.
	t.Setenv("TMPDIR", "/tmp")
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "codex"), "../../test/fixtures/fakeprovider")
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tmuxPath, filepath.Join(bin, "tmux")); err != nil {
		t.Fatal(err)
	}
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	modes := []string{"member-move", "member-switch", "pty-refused-move", "pty-refused-switch"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			option := tmux.AgentOption
			// Each mode is its own subtest, so its private tmux server and
			// panes end with the mode instead of piling up until the test ends.
			t.Run(rt.name+"/"+mode, func(t *testing.T) {
				results[rt.name][mode] = resumeMoveOutcome(t, ctx, rt.executable, rt.rootKey, option, bin, claudeFake, mode)
				t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
			})
		}
	}
	want := map[string][]string{
		"member-move":   {"launch=bound ", "pane=member transport=pty resumed=true", "markerA=none", "replied=false", "codex=none"},
		"member-switch": {"launch=bound ", "pane=member transport=pty resumed=false", "markerA=none", "replied=true", "codex=launched"},
		// A refused member startup reports the move's effect and remedy
		// (run_command.rs launch_failure); the old agent keeps running.
		"pty-refused-move": {"move=1 ", "No member was launched: built-in host startup failed. No new agent was launched",
			"After resolving this refusal, run the same command again", "pane=A", "markerA=owned"},
		"pty-refused-switch": {"move=1 ", "No member was launched: built-in host startup failed. No new agent was launched",
			"Inspect the old and caller panes before retrying: <tmt> resume --driver codex -- Worker", "pane=A", "markerA=owned"},
	}
	for mode, parts := range want {
		for _, part := range parts {
			if !strings.Contains(results["go"][mode], part) {
				t.Fatalf("Go resume in a member %s = %s; missing %q", mode, results["go"][mode], part)
			}
		}
	}
}

func resumeMoveOutcome(t *testing.T, ctx context.Context, executable, rootKey, option, bin, claudeFake, mode string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	if strings.HasPrefix(mode, "member-") {
		// A member's socket path must stay short (pty.rs, 100 bytes); the
		// member test sets TMPDIR=/tmp before its fixtures.
		short, err := os.MkdirTemp("/tmp", "g2-mv-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(short) })
		world = short
	}
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir := filepath.Join(world, "claude-fixture")
	codexDir, codexHome := filepath.Join(world, "codex-fixture"), filepath.Join(world, "codex-home")
	for _, dir := range []string{claudeDir, codexDir, codexHome} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	installPrivateCodexStop(t, codexHome, executable)
	env := append(tmuxtest.GuardEnv(), "CODEX_HOME="+codexHome, "TMT_GO_CODEX_HOOK_FIXTURE="+codexDir, "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"), "TMT_FAKE_CLAUDE="+claudeDir)
	switch mode {
	case "switch", "move-driver", "member-switch", "pty-refused-switch":
		// The old fake answers the handoff request (opt-in).
		env = append(env, "TMT_FAKE_CLAUDE_REPLY=1")
	case "handoff-changed", "handoff-reported":
		env = append(env, "TMT_FAKE_CLAUDE_REPLY=hold")
	case "talk-blank", "talk-approval":
		env = append(env, "TMT_FAKE_CLAUDE_REPLY=1", "TMT_FAKE_CLAUDE_SCREEN="+strings.TrimPrefix(mode, "talk-"))
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	// Pane A runs Worker, then (mode "same") moves it into its own pane.
	paneA, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "move-a", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$5"; export PATH
# Every provider lookup must find the fake, never a real CLI.
[ "$(command -v claude)" = "$2" ] || { printf '97\n' > "$4.a"; exit 97; }
/bin/stty -echo || exit
"$1" run --save Worker claude 2> "$4.a.err"; printf '%s\n' "$?" > "$4.a.tmp" && /bin/mv "$4.a.tmp" "$4.a"
if [ "$6" = move-unbound ]; then
  "$1" unbind > /dev/null 2> "$4.unbind.err"; printf '%s\n' "$?" > "$4.unbound.tmp" && /bin/mv "$4.unbound.tmp" "$4.unbound"
fi
until [ -e "$4.go-same" ]; do /bin/sleep 0.02; done
mode=--move
[ "$6" = move-driver-same ] && mode="--move --driver codex"
# $mode is split on purpose.
"$1" resume $mode -- Worker 2> "$4.move.err"; printf '%s\n' "$?" > "$4.move.tmp" && /bin/mv "$4.move.tmp" "$4.move"
IFS= read -r keep
`, "fixture", executable, claudeFake, "", steps, panePath, mode},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	// Pane B is the destination; mode "marker" first binds it to Other.
	paneB, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "move-b", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$5"; export PATH
/bin/stty -echo || exit
until [ -e "$4.go-b" ]; do /bin/sleep 0.02; done
if [ "$6" = marker ]; then "$1" name Other > /dev/null 2> "$4.name.err" || { printf 'name\n' > "$4.move"; exit 1; }; fi
mode=--move
case "$6" in
switch|handoff-changed|handoff-reported) mode="--driver codex" ;;
move-driver) mode="--move --driver codex" ;;
starting-plain) mode= ;;
pty-refused-move) mode="--host pty --move" ;;
pty-refused-switch) mode="--host pty --driver codex" ;;
esac
# $mode is split on purpose: --move, or --driver codex.
case "$6" in
talk-*) "$1" talk Worker "Reply when you read this." --timeout 20 > /dev/null 2> "$4.move.err" ;;
*) "$1" resume $mode -- Worker 2> "$4.move.err" ;;
esac
printf '%s\n' "$?" > "$4.move.tmp" && /bin/mv "$4.move.tmp" "$4.move"
IFS= read -r keep
`, "fixture", executable, claudeFake, "", steps, panePath, mode},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", paneA.PaneID))
			t.Log(server.Run("capture-pane", "-p", "-t", paneB.PaneID))
		}
	})
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(steps + ".move.err")
				aStatus, _ := os.ReadFile(steps + ".a")
				aErr, _ := os.ReadFile(steps + ".a.err")
				t.Fatalf("%s %s: %s: %v; move stderr %q; pane A status %q stderr %q", filepath.Base(executable), mode, what, ctx.Err(),
					stderr, aStatus, aErr)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	exists := func(path string) func() bool {
		return func() bool { _, err := os.Stat(path); return err == nil }
	}
	send := func(pane, text string) {
		server.Run("send-keys", "-t", pane, "-l", text)
		server.Run("send-keys", "-t", pane, "Enter")
	}
	release := func(name string) {
		if err := os.WriteFile(steps+".go-"+name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(statement string) {
		db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if result, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		} else if changed, _ := result.RowsAffected(); changed != 1 {
			t.Fatalf("%s fixture changed %d rows", mode, changed)
		}
	}
	// Worker's Claude in pane A: admitted, started, its session remembered.
	poll("claude ready", exists(filepath.Join(claudeDir, "ready")))
	poll("claude admitted", func() bool { return claudeWorkerRunning(t, ctx, root) })
	send(paneA.PaneID, "startup")
	poll("claude startup", exists(filepath.Join(claudeDir, "startup")))
	poll("claude remembered", func() bool { return rememberedDriverSession(t, ctx, root, "claude") })
	for _, name := range []string{"ready", "argv", "startup"} {
		if err := os.Remove(filepath.Join(claudeDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	var workerID string
	{
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, "SELECT id FROM identities WHERE canonical_name = 'worker'").Scan(&workerID); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
	}
	movedFile := steps + ".move"
	switch mode {
	case "move", "marker", "switch", "talk-blank", "talk-approval", "move-driver":
		release("b")
	case "other-session":
		edit(`UPDATE bindings SET observed_provider_session_id = '66666666-6666-4666-8666-666666666666'`)
		release("b")
	case "pty-refused-move", "pty-refused-switch":
		// The member host cannot start: its socket directory is a file.
		if err := os.WriteFile(filepath.Join(root.Dir, "pty"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		release("b")
	case "member-move", "member-switch":
		return memberMoveOutcome(t, ctx, executable, root, env, world, claudeDir, codexDir, steps, mode, func() string {
			markerA := "none"
			if marker := strings.TrimSpace(server.Run("show-options", "-q", "-p", "-t", paneA.PaneID, "-v", option)); strings.Contains(marker, workerID) {
				markerA = "owned"
			}
			paneAState := "alive"
			if strings.TrimSpace(server.Run("display-message", "-p", "-t", paneA.PaneID, "#{pane_dead}")) != "0" {
				paneAState = "dead"
			}
			return " paneA=" + paneAState + " markerA=" + markerA
		}, func() { send(paneA.PaneID, "exit") })
	case "handoff-changed", "handoff-reported":
		release("b")
		poll("handoff request", exists(filepath.Join(claudeDir, "request")))
		if mode == "handoff-changed" {
			edit(`UPDATE bindings SET launch_owner_pid = launch_owner_pid + 1`)
		} else {
			edit(`UPDATE identity_session_preferences SET driver_state = driver_state || ' '`)
		}
		if err := os.WriteFile(filepath.Join(claudeDir, "go-reply"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	case "same", "move-driver-same":
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
		release("same")
	case "move-unbound":
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
		poll("pane A unbind", exists(steps+".unbound"))
		if status, _ := os.ReadFile(steps + ".unbound"); strings.TrimSpace(string(status)) != "0" {
			stderr, _ := os.ReadFile(steps + ".unbind.err")
			t.Fatalf("%s unbind in pane A = %s %s", mode, status, stderr)
		}
		release("b")
	case "pane-process", "stale", "foreign", "starting", "starting-plain":
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
		switch mode {
		case "pane-process":
			// The recorded agent is pane A's own live shell.
			edit(`UPDATE bindings SET runtime_pid = pane_pid, runtime_start_identity = pane_incarnation`)
		case "starting", "starting-plain":
			startElsewhere(t, ctx, root)
		case "foreign":
			// Pane A's marker now names another identity (private server only).
			marker := strings.TrimSpace(server.Run("show-options", "-q", "-p", "-t", paneA.PaneID, "-v", option))
			if workerID == "" || !strings.Contains(marker, workerID) {
				t.Fatalf("pane A marker %q does not name Worker %s", marker, workerID)
			}
			server.Run("set-option", "-p", "-t", paneA.PaneID, option,
				strings.ReplaceAll(marker, workerID, "77777777-7777-4777-8777-777777777777"))
		default:
			// The old binding's recorded session is not the remembered one.
			edit(`UPDATE bindings SET observed_provider_session_id = '66666666-6666-4666-8666-666666666666'`)
		}
		release("b")
	}
	launched := filepath.Join(claudeDir, "ready")
	switching := mode == "switch" || mode == "handoff-reported" || mode == "move-driver" || mode == "member-switch" || mode == "move-driver-same"
	if switching {
		launched = filepath.Join(codexDir, "provider-ready")
	}
	poll("move ready or exit", func() bool {
		return exists(launched)() || exists(movedFile)()
	})
	codex := map[bool]string{true: "launched", false: "none"}[exists(filepath.Join(codexDir, "provider-ready"))()]
	replied, _ := os.ReadFile(filepath.Join(claudeDir, "replied"))
	argv, _ := os.ReadFile(filepath.Join(claudeDir, "argv"))
	resumed := strings.Contains(string(argv), "--resume\x0055555555-5555-4555-8555-555555555555")
	if exists(launched)() {
		// The old agent got its TERM: pane A's launcher has exited.
		poll("pane A launcher exit after the stop", exists(steps+".a"))
		if mode == "same" {
			send(paneA.PaneID, "exit")
		} else if mode == "move-driver-same" {
			send(paneA.PaneID, "quit")
		} else if switching {
			send(paneB.PaneID, "quit")
		} else {
			send(paneB.PaneID, "exit")
		}
	}
	poll("move exit", exists(movedFile))
	paneAState := "alive"
	if strings.TrimSpace(server.Run("display-message", "-p", "-t", paneA.PaneID, "#{pane_dead}")) != "0" {
		paneAState = "dead"
	}
	var pane string
	{
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		var id string
		if err := db.QueryRowContext(ctx, `SELECT b.pane_id FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE i.canonical_name = 'worker'`).Scan(&id); err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		_ = db.Close()
		pane = map[string]string{paneA.PaneID: "A", paneB.PaneID: "B"}[id]
		if pane == "" && id != "" {
			// A built-in member's pane, not a tmux one.
			pane = "member"
		}
	}
	if mode == "marker" || mode == "handoff-changed" || strings.HasPrefix(mode, "talk-") || strings.HasPrefix(mode, "pty-refused-") {
		// Leave pane A's agent as found, then end it.
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
	}
	status, _ := os.ReadFile(movedFile)
	stderr, _ := os.ReadFile(steps + ".move.err")
	var lines []string
	for line := range strings.Lines(string(stderr)) {
		if !strings.Contains(line, "pane borders are off") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	text := strings.Join(lines, " ")
	text = strings.ReplaceAll(text, filepath.Base(executable)+" ", "<tmt> ")
	text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
	text = strings.ReplaceAll(text, paneA.PaneID, "<paneA>")
	markerA := "none"
	if marker := strings.TrimSpace(server.Run("show-options", "-q", "-p", "-t", paneA.PaneID, "-v", option)); strings.Contains(marker, workerID) {
		markerA = "owned"
	} else if strings.Contains(marker, "globalIdentity") && !strings.Contains(marker, `"globalIdentity":null`) {
		markerA = "foreign"
	}
	return "move=" + strings.TrimSpace(string(status)) + " " + text + " pane=" + pane +
		" resumed=" + map[bool]string{true: "true", false: "false"}[resumed] + " paneA=" + paneAState + " markerA=" + markerA +
		" replied=" + map[bool]string{true: "true", false: "false"}[strings.HasPrefix(string(replied), "req_")] + " codex=" + codex
}

// memberMoveOutcome runs the resume a built-in member re-enters (native
// run_command/pty.rs arguments: resume --host pty --move [--driver D] --
// NAME) as the program of a private supervisor this test owns: the member is
// the move's destination, and the old agent in tmux pane A gets the
// verified stop of its exact incarnation.
func memberMoveOutcome(t *testing.T, ctx context.Context, executable string, root home.Root, env []string,
	world, claudeDir, codexDir, steps, mode string, paneA func() string, endA func(),
) string {
	t.Helper()
	reentry := []string{"resume", "--host", "pty", "--move"}
	launched := filepath.Join(claudeDir, "ready")
	if mode == "member-switch" {
		reentry = append(reentry, "--driver", "codex")
		launched = filepath.Join(codexDir, "provider-ready")
	}
	reentry = append(reentry, "--", "Worker")
	const id = "pty_0123456789abcdef0123456789abcdef"
	args := append([]string{"__pty-serve", filepath.Join(root.Dir, "pty"), id, "80", "24", executable}, reentry...)
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = world
	cmd.Env = invoke.OverlayEnv(clitest.RequireEnvironment(t, env), []string{"TMT_PTY_PANE=", "TMT_PTY_SOCKET="})
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	stopped := false
	// The member program runs in its own pty session and survives its
	// supervisor's death as an orphan, so the whole supervised tree is ended
	// by exact PID first, and nothing of it may outlive the test.
	stop := func() {
		if !stopped {
			stopped = true
			cleanup := context.WithoutCancel(ctx)
			tree := supervisedTree(cleanup, cmd.Process.Pid)
			for _, pid := range tree {
				if member, err := os.FindProcess(pid); err == nil {
					_ = member.Signal(os.Kill)
				}
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if left := survivors(cleanup, tree, 10*time.Second); len(left) > 0 {
				t.Errorf("%s: LEAK: supervised processes %v outlived the supervisor %d", mode, left, cmd.Process.Pid)
			}
		}
	}
	defer stop()
	if ready, err := bufio.NewReader(out).ReadString('\n'); err != nil || !strings.HasPrefix(ready, "ready ") {
		t.Fatalf("%s supervisor readiness %q: %v %s", mode, ready, err, &diagnostic)
	}
	result, err := pty.AwaitMemberLaunch(ctx, root, id, uint64(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("%s launch: %v %s", mode, err, &diagnostic)
	}
	outcome := "launch=exited"
	if result.Exited == nil {
		outcome = "launch=bound"
		for {
			if _, err := os.Stat(launched); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: the moved agent never started: %s", mode, &diagnostic)
			case <-time.After(25 * time.Millisecond):
			}
		}
		// The old agent got its TERM: pane A's launcher has exited.
		for {
			if _, err := os.Stat(steps + ".a"); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: pane A's launcher never exited after the stop", mode)
			case <-time.After(25 * time.Millisecond):
			}
		}
	} else {
		outcome += " " + strings.Join(strings.Fields(strings.ReplaceAll(result.Output, filepath.Base(executable)+" ", "<tmt> ")), " ")
	}
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	var pane, host string
	err = db.QueryRowContext(ctx, `SELECT b.pane_id, b.transport FROM bindings b JOIN identities i ON i.id = b.identity_id
		WHERE i.canonical_name = 'worker'`).Scan(&pane, &host)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}
	if pane == id {
		pane = "member"
	}
	argv, _ := os.ReadFile(filepath.Join(claudeDir, "argv"))
	replied, _ := os.ReadFile(filepath.Join(claudeDir, "replied"))
	_, codexErr := os.Stat(filepath.Join(codexDir, "provider-ready"))
	text := outcome + " pane=" + pane + " transport=" + host +
		" resumed=" + strconv.FormatBool(strings.Contains(string(argv), "--resume\x0055555555-5555-4555-8555-555555555555")) +
		paneA() + " replied=" + strconv.FormatBool(strings.HasPrefix(string(replied), "req_")) +
		" codex=" + map[bool]string{true: "launched", false: "none"}[codexErr == nil]
	stop()
	if result.Exited != nil {
		endA()
	}
	return text
}

// supervisedTree lists every live descendant of a supervisor this test
// started from one process table read through the product process runner.
func supervisedTree(ctx context.Context, supervisor int) []int {
	result, err := process.Runner{}.Run(ctx, ports.ProcessSpec{Path: "/bin/ps",
		Args: []string{"-A", "-o", "pid=,ppid="}, Timeout: 5 * time.Second, MaxOut: 1 << 20})
	if err != nil || result.ExitCode != 0 {
		return nil
	}
	children := map[int][]int{}
	for _, line := range strings.Split(string(result.Stdout), "\n") {
		var pid, ppid int
		if n, _ := fmt.Sscan(line, &pid, &ppid); n == 2 {
			children[ppid] = append(children[ppid], pid)
		}
	}
	var tree []int
	for queue := children[supervisor]; len(queue) > 0; queue = queue[1:] {
		tree = append(tree, queue[0])
		queue = append(queue, children[queue[0]]...)
	}
	return tree
}

// survivors waits, bounded, for the given processes to be gone and returns
// any still alive. A dead orphan its new parent has not reaped yet is not a
// leak.
func survivors(ctx context.Context, pids []int, within time.Duration) []int {
	observer := runtime.Observer{Process: process.Runner{}}
	deadline := time.Now().Add(within)
	for {
		var left []int
		for _, pid := range pids {
			observed, err := observer.Observe(ctx, pid)
			if err != nil || observed.State != runtime.Gone && observed.State != runtime.UnreapedZombie {
				left = append(left, pid)
			}
		}
		if len(left) == 0 || time.Now().After(deadline) {
			return left
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// startElsewhere records what a resume in Worker's own pane leaves before its
// new agent is recorded: a launch whose launcher, this test, runs.
func startElsewhere(t *testing.T, ctx context.Context, root home.Root) {
	t.Helper()
	self, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName("worker")
		if err != nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		if err != nil {
			return err
		}
		now := uint64(time.Now().UnixMilli())
		created, err := tx.Bindings().CreateLaunchIntent(ports.LaunchIntent{Expected: *binding, Driver: core.DriverClaude,
			Owner:       core.ProcessIncarnation{PID: uint64(self.Incarnation.PID), StartIdentity: self.Incarnation.Start},
			CreatedAtMs: now, ExpiresAtMs: now + 60_000})
		if err == nil && !created {
			t.Error("the launch was not recorded")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
