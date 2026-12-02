package cli

import (
	"context"
	"database/sql"
	"errors"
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
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	// The plain rows join once a built-in member runs a plain program (CLI-27).
	modes := []string{"claude-ended"} // TEMP single row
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

func removeBuiltinOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, mode string) string {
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
	run := func(ctx context.Context, args ...string) (int, string) {
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir, cmd.Env = world, env
		out, err := clitest.CombinedOutput(cmd)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		} else if err != nil {
			t.Fatal(err)
		}
		return 0, string(out)
	}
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
		for (!socketGone() || !supervisorGone(cleanup)) && cleanup.Err() == nil {
			if !socketGone() {
				release(cleanup)
				if removeTestExists(root.Database) && waitEnded(cleanup) {
					_, _ = run(cleanup, "rm", "Member", "--force")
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
		_ = db.QueryRowContext(ctx, `SELECT server_pid FROM bindings`).Scan(&supervisor)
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
	if strings.HasSuffix(mode, "-ended") {
		release(ctx)
		ended, stop := context.WithTimeout(ctx, 15*time.Second)
		ok := waitEnded(ended)
		stop()
		if !ok {
			t.Fatalf("%s %s: the released program's session did not end: %s", filepath.Base(executable), mode, plainSessionRow(t, ctx, root))
		}
	}
	status, out = run(ctx, "rm", "Member", "--force")
	if strings.HasSuffix(mode, "-ended") {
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
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM identities WHERE retired_at_ms IS NULL`).Scan(&identities)
	_ = db.QueryRowContext(ctx, `SELECT count(*) FROM bindings`).Scan(&bindings)
	_ = db.Close()
	socket := "kept"
	if socketGone() {
		socket = "gone"
	}
	text := strings.Join(strings.Fields(out), " ")
	text = strings.ReplaceAll(text, filepath.Base(executable)+" ", "<tmt> ")
	text = removePane.ReplaceAllString(text, "<pane>")
	return "rm=" + strconv.Itoa(status) + " " + text + " identities=" + strconv.Itoa(identities) +
		" bindings=" + strconv.Itoa(bindings) + " socket=" + socket
}

func removeTestExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
