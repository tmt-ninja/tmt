package cli

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

var builtinHookMask = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|pty_[0-9a-f]{32}`)

// TestClaudeBuiltinHooksMatchNative pins native host/external/caller.rs for a
// Claude callback inside a built-in member: with TMT_PTY_PANE and
// TMT_PTY_SOCKET set, the caller is the member (host::pty::caller), so
// SessionStart admits the provider session and a Stop reaches the digest
// hook on the member's binding, as on tmux.
func TestClaudeBuiltinHooksMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-hb-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = builtinClaudeHooksOutcome(t, ctx, rt.name, rt.executable, rt.rootKey, bin, true)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	if !strings.Contains(results["go"], "session=<id>") {
		t.Fatalf("Go admitted no provider session inside the built-in member: %s", results["go"])
	}
	// A member whose first hook never arrived is named by tmt ls, and its next
	// turn records the session (#8844).
	late := builtinClaudeHooksOutcome(t, ctx, "go", launcher, flavor.EnvHome, bin, false)
	if !strings.Contains(late, "session=none") || !strings.Contains(late, "later=<id>") ||
		!strings.Contains(late, "The session is not recorded yet.") {
		t.Fatalf("a member without its first hook: %s", late)
	}
}

func builtinClaudeHooksOutcome(t *testing.T, ctx context.Context, runtimeName, executable, rootKey, bin string, started bool) string {
	t.Helper()
	world, err := os.MkdirTemp("/tmp", "g2-hc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(world) })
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
	socketGone := func() bool {
		entries, _ := os.ReadDir(filepath.Join(root.Dir, "pty"))
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".sock") {
				return false
			}
		}
		return true
	}
	query := func(ctx context.Context, sqlText string, dest ...any) {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			return
		}
		defer db.Close()
		_ = db.QueryRowContext(ctx, sqlText).Scan(dest...)
	}
	send := func(ctx context.Context, text string) {
		var paneID string
		query(ctx, `SELECT pane_id FROM bindings`, &paneID)
		if pane, err := pty.ObservePane(ctx, root, paneID); err == nil {
			_, _ = pty.DeliverPane(ctx, root, pane, text, 50*time.Millisecond, false)
		}
	}
	ended := func(ctx context.Context) bool {
		for ctx.Err() == nil {
			var state string
			query(ctx, `SELECT runtime_state FROM bindings`, &state)
			if state == "ended" {
				return true
			}
			select {
			case <-ctx.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		return false
	}
	// The member is closed after its program ends: native through rm
	// --force, Go through the API stop's verified close of the ended binding
	// until Go's rm closes a kept built-in terminal (PORTING: "tmt rm NAME
	// --force on an ended built-in member"); then both use rm --force. Not a
	// compared row. Leaks fail with the PID.
	closeMember := func(ctx context.Context) {
		if runtimeName != "go" {
			cmd := exec.CommandContext(ctx, executable, "rm", "Member", "--force")
			cmd.Dir, cmd.Env = world, env
			_, _ = clitest.CombinedOutput(cmd)
			return
		}
		store, err := storage.Open(ctx, root)
		if err != nil {
			return
		}
		defer store.Close()
		entry := readPrivatePTYEntry(t, ctx, store)
		if entry.identity != nil && entry.binding != nil {
			_ = pty.CloseVerifiedMember(ctx, root, *entry.identity, endedCloseBinding(*entry.binding))
		}
	}
	supervisor := 0
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		gone := func() bool {
			if supervisor <= 0 {
				return true
			}
			observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(cleanup, supervisor)
			return err == nil && observed.State == runtime.Gone
		}
		for (!socketGone() || !gone()) && cleanup.Err() == nil {
			if !socketGone() {
				send(cleanup, "exit")
				if ended(cleanup) {
					closeMember(cleanup)
				}
			}
			select {
			case <-cleanup.Done():
			case <-time.After(50 * time.Millisecond):
			}
		}
		if !socketGone() || !gone() {
			t.Errorf("%s: LEAK: member supervisor pid %d (socket gone %v) in %s", runtimeName, supervisor, socketGone(), root.Dir)
		}
	})
	cmd := exec.CommandContext(ctx, executable, "run", "--host", "pty", "--save", "--", "Member", "claude")
	cmd.Dir, cmd.Env = world, env
	out, err := clitest.CombinedOutput(cmd)
	t.Logf("%s run: %v %s", runtimeName, err, out)
	query(ctx, `SELECT server_pid FROM bindings`, &supervisor)
	wait := func(name string) []byte {
		t.Helper()
		path := filepath.Join(claudeDir, name)
		deadline, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		for deadline.Err() == nil {
			if data, err := os.ReadFile(path); err == nil {
				return data
			}
			select {
			case <-deadline.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		t.Fatalf("%s: fake Claude never reported %s", runtimeName, name)
		return nil
	}
	wait("ready")
	var startup []byte
	if started {
		send(ctx, "startup")
		startup = wait("startup")
	} else {
		listing := exec.CommandContext(ctx, executable, "ls", "Member")
		listing.Dir, listing.Env = world, env
		startup, err = clitest.CombinedOutput(listing)
		if err != nil {
			t.Fatalf("tmt ls: %v %s", err, startup)
		}
	}
	var session, later sql.NullString
	query(ctx, `SELECT observed_provider_session_id FROM bindings`, &session)
	send(ctx, "digest")
	digest := wait("digest")
	query(ctx, `SELECT observed_provider_session_id FROM bindings`, &later)
	send(ctx, "exit")
	endedCtx, stop := context.WithTimeout(ctx, 15*time.Second)
	isEnded := ended(endedCtx)
	stop()
	mask := func(data []byte) string {
		text := strings.Join(strings.Fields(string(data)), " ")
		text = strings.ReplaceAll(text, world, "<world>")
		return builtinHookMask.ReplaceAllString(text, "<id>")
	}
	sessionText := "none"
	if session.Valid {
		sessionText = builtinHookMask.ReplaceAllString(session.String, "<id>")
	}
	return "startup=[" + mask(startup) + "] session=" + sessionText + " later=" + mask([]byte(later.String)) + " digest=[" + mask(digest) + "] ended=" +
		map[bool]string{true: "yes", false: "no"}[isEnded]
}
