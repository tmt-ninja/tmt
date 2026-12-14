//go:build darwin || linux

package cli

import (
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

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Clear ends the old conversation before the next SessionStart. Only Go
// learns the new session from the verified caller after that end.
func TestClaudeClearInRunMatchesNative(t *testing.T) {
	pairClaudeSwitchInRun(t, "clear")
}

// On resume the pinned CLI remembers the next session but holds the old
// binding. Go also binds the new session to the verified running process.
func TestClaudeResumeToAnotherConversationInRunMatchesNative(t *testing.T) {
	pairClaudeSwitchInRun(t, "resume-other")
}

// pairClaudeSwitchInRun drives one fakeclaude switch step after a started
// `tmt run` Claude, in Go and, when paired, in native.
func pairClaudeSwitchInRun(t *testing.T, step string) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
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
	const first = "55555555-5555-4555-8555-555555555555"
	const next = "66666666-6666-4666-8666-666666666666"
	state := func(runtime, last, bound, remembered string) string {
		return "state=" + runtime + " last=" + last + " bound=" + bound + " refusal=none remembered=" + remembered
	}
	started := state("running", "started", first, first)
	startContext := claudeIdentityID.ReplaceAllString(wantWorkerStartContext(t, first, false), "<identity>")
	for _, rt := range runtimes {
		before, output, after := "", startContext, state("running", "started", next, next)
		if step == "clear" {
			before = `SessionEnd status=0 output=""; `
			after = state("running", "cleared", next, next)
			if rt.name == "native" {
				output = "<tmt>: lifecycle context unavailable; continuing without context.\n"
				after = state("unknown", "cleared", first, first)
			}
		} else if rt.name == "native" {
			after = state("unknown", "resumed", first, next)
		}
		want := fmt.Sprintf("started: %s | callbacks: %sSessionStart status=0 output=%q | cleared: %s", started, before, output, after)
		got := claudeSwitchOutcome(t, ctx, rt.executable, rt.rootKey, bin, step)
		t.Logf("%s: %s", rt.name, got)
		if got != want {
			t.Errorf("%s Claude %s\n got: %s\nwant: %s", rt.name, step, got, want)
		}
	}
}

var claudeIdentityID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

func claudeSwitchOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, step string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir := filepath.Join(world, "claude-fixture")
	if err := os.Mkdir(claudeDir, 0o700); err != nil {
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
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "claude-clear", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
/bin/stty -echo || exit
"$1" run --save Worker claude; printf '%s\n' "$?" > "$2.run.tmp" && /bin/mv "$2.run.tmp" "$2.run"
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
	t.Cleanup(func() { waitPrivateLaunchSettled(t, steps+".run", root) })
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatalf("%s: %s: %v", filepath.Base(executable), what, ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	exists := func(path string) func() bool {
		return func() bool { _, err := os.Stat(path); return err == nil }
	}
	send := func(text string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", text)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	read := func() string {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var state, transition, bound, remembered sql.NullString
		var refused bool
		_ = db.QueryRowContext(ctx, `SELECT b.runtime_state, b.last_transition, b.observed_provider_session_id,
			b.runtime_start_refusal IS NOT NULL FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE i.canonical_name = 'worker'`).Scan(&state, &transition, &bound, &refused)
		_ = db.QueryRowContext(ctx, `SELECT p.provider_session_id FROM identity_session_preferences p
			JOIN identities i ON i.id = p.identity_id WHERE i.canonical_name = 'worker'`).Scan(&remembered)
		return "state=" + state.String + " last=" + transition.String + " bound=" + bound.String +
			" refusal=" + map[bool]string{true: "set", false: "none"}[refused] + " remembered=" + remembered.String
	}
	poll("claude ready", exists(filepath.Join(claudeDir, "ready")))
	poll("claude admitted", func() bool { return claudeWorkerRunning(t, ctx, root) })
	send("startup")
	poll("claude startup", exists(filepath.Join(claudeDir, "startup")))
	started := read()
	send(step)
	poll("claude "+step, exists(filepath.Join(claudeDir, step)))
	callbacks, err := os.ReadFile(filepath.Join(claudeDir, step))
	if err != nil {
		t.Fatal(err)
	}
	cleared := read()
	send("exit")
	poll("claude run exit", exists(steps+".run"))
	// The context names the run's own identity id; only its shape is paired.
	text := claudeIdentityID.ReplaceAllString(string(callbacks), "<identity>")
	text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
	return "started: " + started + " | callbacks: " + strings.ReplaceAll(strings.TrimSpace(text), "\n", "; ") +
		" | cleared: " + cleared
}
