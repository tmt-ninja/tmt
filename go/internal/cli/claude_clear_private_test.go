//go:build darwin || linux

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

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// CLI-34: /clear in a `tmt run` Claude sends the current conversation's
// SessionEnd(clear), then the next one's SessionStart(clear). The end
// commits; the start finds the binding no longer running, so native
// Learning::defer (session_learning.rs 637-755) only stages it on the launch
// row, which is already admitted, and the hook fails. Go and native must
// report the same callback outcomes and leave the same binding.
func TestClaudeClearInRunMatchesNative(t *testing.T) {
	pairClaudeSwitchInRun(t, "clear")
}

// CLI-34: a resume of another conversation that reaches the running exact
// process before any end. Native ClaudeObservation::propose holds it through
// hold_switch (the key stays, input waits for the next session) and
// remembers the next conversation.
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
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	results := map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = claudeSwitchOutcome(t, ctx, rt.executable, rt.rootKey, bin, step)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Claude %s in a tmt run\nGo:     %s\nnative: %s", step, results["go"], native)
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
