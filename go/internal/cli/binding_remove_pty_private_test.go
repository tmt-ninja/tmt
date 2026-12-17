package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var removePane = regexp.MustCompile(`pty_[0-9a-f]{32}`)

// TestRemoveKeptBuiltinMemberMatchesNative pins native verified_stop
// identity removal for a built-in member: rm --force observes the member
// through its supervisor (Host::for_server), removes an ended member and
// closes its kept terminal (close_kept_terminal), and refuses a running one
// with its identity, binding and terminal intact. Plain and fake-Claude
// members, each ended and running.
func TestRemoveKeptBuiltinMemberMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-rb-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	modes := []string{"plain-ended", "claude-ended", "plain-running", "claude-running"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			results[rt.name][mode] = removeBuiltinOutcome(t, ctx, rt.executable, rt.rootKey, bin, mode)
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
		}
	}
	removed := "rm=0 ✓ Removed identity 'Member'; exchanges are retained identities=0 bindings=0 socket=gone"
	refused := "rm=5 error: Member's agent is still running"
	want := map[string]string{"plain-ended": removed, "claude-ended": removed,
		"plain-running": refused, "claude-running": refused}
	for _, mode := range modes {
		part := want[mode]
		if !strings.Contains(results["go"][mode], part) {
			t.Fatalf("Go rm --force %s = %s; missing %q", mode, results["go"][mode], part)
		}
		if strings.HasSuffix(mode, "-running") && !strings.HasSuffix(results["go"][mode], "identities=1 bindings=1 socket=kept") {
			t.Fatalf("Go rm --force %s changed the running member: %s", mode, results["go"][mode])
		}
	}
	if native, ok := results["native"]; ok {
		for _, mode := range modes {
			if native[mode] != results["go"][mode] {
				t.Fatalf("rm --force %s\nGo:     %s\nnative: %s", mode, results["go"][mode], native[mode])
			}
		}
	}
}

// TestRemoveBuiltinMemberRightAfterItsProgramExitsMatchesNative: ops.e2e G3
// (go-tui5/board-parity) ends a built-in member's program by TERM and runs
// rm --force as soon as the program's process is gone. Native removes the
// member and closes its kept terminal there; Go refused with AGENT_RUNNING
// "host could not be observed" (TUI parity run 48363157615). The same order
// repeats on fresh members so one lucky interleaving does not decide.
func TestRemoveBuiltinMemberRightAfterItsProgramExitsMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g3-rx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	const repeats = 5
	removed := "rm=0 ✓ Removed identity 'Member'; exchanges are retained identities=0 bindings=0 socket=gone"
	var failures []string
	for _, rt := range runtimes {
		for i := range repeats {
			got := removeBuiltinOutcome(t, ctx, rt.executable, rt.rootKey, bin, "plain-exit-now")
			t.Logf("%s #%d: %s", rt.name, i+1, got)
			if got != removed {
				failures = append(failures, fmt.Sprintf("%s #%d: %s", rt.name, i+1, got))
			}
		}
	}
	if len(failures) > 0 {
		t.Fatalf("rm --force right after the program exited, want %q on every attempt:\n%s", removed, strings.Join(failures, "\n"))
	}
}

func removeBuiltinOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, mode string) string {
	t.Helper()
	return removeBuiltinOutcomeVia(t, ctx, executable, rootKey, bin, mode, removeByRm)
}

// builtinRemoval removes the member once the fixture is ready and returns its
// label, exit status and output. runInput runs the runtime with stdin.
type builtinRemoval func(ctx context.Context, root home.Root, runInput func(context.Context, []byte, ...string) (int, string)) (string, int, string)

func removeByRm(ctx context.Context, _ home.Root, runInput func(context.Context, []byte, ...string) (int, string)) (string, int, string) {
	status, out := runInput(ctx, nil, "rm", "Member", "--force")
	return "rm", status, out
}

func removeBuiltinOutcomeVia(t *testing.T, ctx context.Context, executable, rootKey, bin, mode string, remove builtinRemoval) string {
	t.Helper()
	world, err := os.MkdirTemp("/tmp", "g2-rm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
	if err := os.WriteFile(filepath.Join(world, "waiter"), []byte(plainWaiter), 0o700); err != nil {
		t.Fatal(err)
	}
	claudeDir := filepath.Join(world, "claude-fixture")
	if err := os.Mkdir(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := home.Resolve(func(key string) (string, bool) {
		if key == flavor.EnvHome {
			return filepath.Join(world, "state"), true
		}
		return "", false
	}, filepath.Join(world, "home"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), []string{
		"HOME=" + filepath.Join(world, "home"), rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
		"PATH=" + bin + ":" + clitest.ToolPath, "TMT_PTY_PANE=", "TMT_PTY_SOCKET=", "TMT_EXECUTABLE=" + executable,
		"TMT_FAKE_CLAUDE=" + claudeDir, "CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude-config"),
	}))
	runInput := func(ctx context.Context, stdin []byte, args ...string) (int, string) {
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir, cmd.Env = world, env
		if stdin != nil {
			cmd.Stdin = strings.NewReader(string(stdin))
		}
		out, err := clitest.CombinedOutput(cmd)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		} else if err != nil {
			t.Fatal(err)
		}
		return 0, string(out)
	}
	run := func(ctx context.Context, args ...string) (int, string) { return runInput(ctx, nil, args...) }
	socketGone := func() bool {
		entries, _ := os.ReadDir(filepath.Join(root.Dir, "pty"))
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".sock") {
				return false
			}
		}
		return true
	}
	signal := filepath.Join(world, "p")
	claude := strings.HasPrefix(mode, "claude-")
	// Ends the member's program: the waiter by its file, fake Claude by an
	// exit line typed into its terminal.
	release := func(ctx context.Context) {
		_ = os.WriteFile(signal+".go", nil, 0o600)
		if !claude {
			return
		}
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			return
		}
		var paneID string
		err = db.QueryRowContext(ctx, `SELECT pane_id FROM bindings`).Scan(&paneID)
		_ = db.Close()
		if err != nil {
			return
		}
		if pane, err := pty.ObservePane(ctx, root, paneID); err == nil {
			_, _ = pty.DeliverPane(ctx, root, pane, "exit", 50*time.Millisecond)
		}
	}
	waitEnded := func(ctx context.Context) bool {
		for ctx.Err() == nil {
			if strings.HasPrefix(plainSessionRow(t, ctx, root), "ended/") {
				return true
			}
			select {
			case <-ctx.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		return false
	}
	// A failed row still ends its program and removes its member on its own
	// bounded context, then requires the socket and the supervisor gone; a
	// leak fails the test with the supervisor PID.
	supervisor := 0
	// The recorded member, so cleanup can close it through its supervisor
	// once rm has already removed the identity (native close_removed).
	var recorded *core.Binding
	markerCleared := false
	supervisorGone := func(ctx context.Context) bool {
		if supervisor <= 0 {
			return true
		}
		observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, supervisor)
		return err == nil && observed.State == runtime.Gone
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		if markerCleared {
			cleanupMarkerClearedMember(t, cleanup, root, *recorded)
			return
		}
		for (!socketGone() || !supervisorGone(cleanup)) && cleanup.Err() == nil {
			if !socketGone() {
				release(cleanup)
				if removeTestExists(root.Database) && waitEnded(cleanup) {
					_, _ = run(cleanup, "rm", "Member", "--force")
				}
				if recorded != nil && !socketGone() {
					_ = pty.CloseRemovedMember(cleanup, root, *recorded)
				}
			}
			select {
			case <-cleanup.Done():
			case <-time.After(50 * time.Millisecond):
			}
		}
		if !socketGone() || !supervisorGone(context.WithoutCancel(ctx)) {
			t.Errorf("%s %s: LEAK: member supervisor pid %d (socket gone %v) in %s", filepath.Base(executable), mode,
				supervisor, socketGone(), root.Dir)
		}
	})
	program := []string{filepath.Join(world, "waiter"), signal}
	if claude {
		program = []string{"claude"}
	}
	status, out := run(ctx, append([]string{"run", "--host", "pty", "--save", "--", "Member"}, program...)...)
	t.Logf("%s %s run: %d %s", filepath.Base(executable), mode, status, out)
	if db, err := sql.Open("sqlite", piSnapshotDSN(root)); err == nil {
		var row core.Binding
		row.Server.Host = "pty"
		if db.QueryRowContext(ctx, `SELECT pane_id, socket_path, server_pid, server_start_time FROM bindings`).Scan(
			&row.PaneID, &row.Server.Socket, &row.Server.PID, &row.Server.StartTime) == nil {
			supervisor, recorded = int(row.Server.PID), &row
		}
		_ = db.Close()
	}
	ready, stop := context.WithTimeout(ctx, 15*time.Second)
	readyFile := signal + ".ready"
	if claude {
		readyFile = filepath.Join(claudeDir, "ready")
	}
	for !removeTestExists(readyFile) && ready.Err() == nil {
		select {
		case <-ready.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	stop()
	if !removeTestExists(readyFile) {
		t.Fatalf("%s %s: the member's program never ran", filepath.Base(executable), mode)
	}
	// "-exit-now": the program is ended by TERM, as ops.e2e G3 ends it, and
	// rm runs as soon as its process is gone, with no wait for the session row
	// or the host to report the end.
	var programExit string
	if strings.HasSuffix(mode, "-exit-now") && recorded != nil {
		pane, err := pty.ObservePane(ctx, root, recorded.PaneID)
		if err != nil || !pane.Running || pane.Pane.PID == 0 {
			t.Fatalf("%s %s: the running member's pane = %+v (%v)", filepath.Base(executable), mode, pane, err)
		}
		program := pane.Pane
		term := exec.CommandContext(ctx, "/bin/kill", "-TERM", strconv.FormatUint(program.PID, 10))
		term.Dir, term.Env = world, env
		if out, err := clitest.CombinedOutput(term); err != nil {
			t.Fatalf("%s %s: TERM the member's program: %v %s", filepath.Base(executable), mode, err, out)
		}
		gone, stop := context.WithTimeout(ctx, 10*time.Second)
		observer := runtime.Observer{Process: process.Runner{}}
		for {
			observed, err := observer.Observe(gone, int(program.PID))
			if err == nil && observed.Match(runtime.Incarnation{PID: int(program.PID), Start: program.StartIdentity}) == runtime.Gone {
				break
			}
			if gone.Err() != nil {
				stop()
				t.Fatalf("%s %s: the member's program %d never ended", filepath.Base(executable), mode, program.PID)
			}
			time.Sleep(10 * time.Millisecond)
		}
		stop()
		programExit = "exited"
	}
	// "-session-": fake Claude reports its session, as a resumable member does.
	if strings.Contains(mode, "-session-") {
		pane, err := pty.ObservePane(ctx, root, recorded.PaneID)
		if err == nil {
			_, err = pty.DeliverPane(ctx, root, pane, "startup", 50*time.Millisecond)
		}
		if err != nil {
			t.Fatalf("%s %s: report the session: %v", filepath.Base(executable), mode, err)
		}
		reported, stop := context.WithTimeout(ctx, 10*time.Second)
		for !removeTestExists(filepath.Join(claudeDir, "startup")) && reported.Err() == nil {
			select {
			case <-reported.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		stop()
		if !removeTestExists(filepath.Join(claudeDir, "startup")) {
			t.Fatalf("%s %s: the session was never reported", filepath.Base(executable), mode)
		}
	}
	if strings.HasSuffix(mode, "-ended") {
		release(ctx)
		ended, stop := context.WithTimeout(ctx, 15*time.Second)
		ok := waitEnded(ended)
		stop()
		if !ok {
			t.Fatalf("%s %s: the released program's session did not end: %s", filepath.Base(executable), mode, plainSessionRow(t, ctx, root))
		}
	}
	if strings.HasSuffix(mode, "-ended") && recorded != nil {
		// The session row can end before the supervisor records its
		// program's exit; until then it reports a running pane that is no
		// longer its child, which both runtimes observe as unknown (native
		// snapshot_from verify_pair). Wait for the host to report the end.
		host, stop := context.WithTimeout(ctx, 15*time.Second)
		var last string
		for {
			pane, err := pty.ObservePane(host, root, recorded.PaneID)
			if err == nil && !pane.Running {
				break
			}
			last = fmt.Sprintf("running %t, %v", pane.Running, err)
			if host.Err() != nil {
				stop()
				t.Fatalf("%s %s: the host never reported the ended member: %s", filepath.Base(executable), mode, last)
			}
			select {
			case <-host.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		stop()
	}
	if mode == "claude-marker-cleared-ended" {
		if recorded == nil {
			t.Fatal("no durable binding for marker-clear case")
		}
		markerCleared = true
		clearKeptMemberMarker(t, ctx, root, *recorded)
	}
	label, status, out := remove(ctx, root, runInput)
	if programExit != "" && status != 0 && recorded != nil {
		// What the host answered right after the refusal: which probe step
		// found the member unobservable.
		pane, err := pty.ObservePane(ctx, root, recorded.PaneID)
		t.Logf("%s %s: host after the refusal: running=%t ended-pane-pid=%d err=%v", filepath.Base(executable), mode,
			pane.Running, pane.ReportedPanePID, err)
	}
	if markerCleared && status == 0 {
		requireKeptMemberWithoutMarker(t, ctx, root, *recorded)
	}
	if (strings.HasSuffix(mode, "-ended") || strings.HasSuffix(mode, "-exit-now") && status == 0) && !markerCleared {
		gone, stop := context.WithTimeout(ctx, 5*time.Second)
		for !socketGone() && gone.Err() == nil {
			select {
			case <-gone.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		stop()
	}
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	var identities, bindings int
	defer db.Close()
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM identities WHERE retired_at_ms IS NULL`).Scan(&identities); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM bindings`).Scan(&bindings); err != nil {
		t.Fatal(err)
	}
	socket := "kept"
	if socketGone() {
		socket = "gone"
	}
	text := strings.Join(strings.Fields(out), " ")
	text = strings.ReplaceAll(text, filepath.Base(executable)+" ", "<tmt> ")
	text = removePane.ReplaceAllString(text, "<pane>")
	return label + "=" + strconv.Itoa(status) + " " + text + " identities=" + strconv.Itoa(identities) +
		" bindings=" + strconv.Itoa(bindings) + " socket=" + socket
}

// clearKeptMemberMarker changes only the private supervisor's marker. The
// exact binding must still be durable and its ended terminal reachable.
func clearKeptMemberMarker(t *testing.T, ctx context.Context, root home.Root, binding core.Binding) {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	readKey := func() (core.BindingID, core.IdentityID, string, uint64) {
		t.Helper()
		var id core.BindingID
		var identity core.IdentityID
		var serverID string
		var panePID uint64
		err := db.QueryRowContext(ctx, `SELECT id, identity_id, server_id, pane_pid FROM bindings
			WHERE pane_id = ? AND socket_path = ? AND server_pid = ? AND server_start_time = ?`,
			binding.PaneID, binding.Server.Socket, binding.Server.PID, binding.Server.StartTime,
		).Scan(&id, &identity, &serverID, &panePID)
		if err != nil {
			t.Fatalf("read recorded kept PTY binding: %v", err)
		}
		return id, identity, serverID, panePID
	}
	binding.ID, binding.IdentityID, binding.Server.ID, binding.PanePID = readKey()
	if applied, err := pty.ClearMemberBinding(ctx, root, core.Identity{ID: binding.IdentityID}, binding); err != nil || !applied {
		t.Fatalf("clear exact kept PTY marker: applied=%t, error=%v", applied, err)
	}
	requireKeptMemberWithoutMarker(t, ctx, root, binding)
	if id, identity, server, pid := readKey(); id != binding.ID || identity != binding.IdentityID ||
		server != binding.Server.ID || pid != binding.PanePID {
		t.Fatal("marker clear changed the recorded binding")
	}
}

func requireKeptMemberWithoutMarker(t *testing.T, ctx context.Context, root home.Root, binding core.Binding) {
	t.Helper()
	pane, err := pty.ObservePane(ctx, root, binding.PaneID)
	if err != nil || pane.Running || pane.Marker != nil || pane.Socket != binding.Server.Socket ||
		pane.Supervisor != (core.ProcessIncarnation{PID: binding.Server.PID, StartIdentity: binding.Server.StartTime}) {
		t.Fatalf("expected the same ended supervisor without a marker: %+v, %v", pane, err)
	}
}

// cleanupMarkerClearedMember runs after the pair observes the outcome. The
// markerless terminal belongs to this fixture, so teardown may end only the
// supervisor recorded before the marker was cleared.
func cleanupMarkerClearedMember(t *testing.T, ctx context.Context, root home.Root, binding core.Binding) {
	t.Helper()
	pid := int(binding.Server.PID)
	socket := binding.Server.Socket
	if pid <= 1 || socket != filepath.Join(root.Dir, "pty", binding.PaneID+".sock") {
		t.Fatal("fixture lacks a private recorded supervisor")
	}
	supervisor, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer supervisor.Release()
	observer := runtime.Observer{Process: process.Runner{}}
	incarnation := runtime.Incarnation{PID: pid, Start: binding.Server.StartTime}
	observed, err := observer.Observe(ctx, pid)
	if err != nil || observed.Match(incarnation) == runtime.Unknown {
		t.Fatalf("cannot verify fixture supervisor %d for cleanup: %v", pid, err)
	}
	if observed.Match(incarnation) == runtime.Alive {
		// Prefer the private supervisor's normal close. If it cannot confirm,
		// reprove its exact incarnation before signaling its pinned handle.
		if err := pty.CloseRemovedMember(ctx, root, binding); err != nil {
			observed, err = observer.Observe(ctx, pid)
			if err != nil || observed.Match(incarnation) == runtime.Unknown {
				t.Fatalf("cannot reverify fixture supervisor %d for cleanup: %v", pid, err)
			}
			if observed.Match(incarnation) == runtime.Alive {
				if err := supervisor.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
					t.Fatalf("terminate fixture supervisor %d: %v", pid, err)
				}
			}
		}
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		observed, err := observer.Observe(ctx, pid)
		if err == nil && observed.Match(incarnation) == runtime.Gone {
			// A signal can leave a stale socket in this private world.
			if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("remove fixture socket after supervisor exit: %v", err)
			}
			if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("fixture socket still present or unobservable after cleanup: %v", err)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("fixture supervisor %d did not exit: %v", pid, err)
		case <-ticker.C:
		}
	}
}

func removeTestExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
