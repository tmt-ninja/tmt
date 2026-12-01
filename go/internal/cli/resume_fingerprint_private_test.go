//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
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

// GO2-23: a Codex resume of thread 1 whose SessionStart(resume) hook names
// thread 2. Go and native must end with the same remembered thread and the
// same binding session.
func TestCodexResumeHookForAnotherThreadMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	codexFake := filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, codexFake, "../../test/fixtures/fakeprovider")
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
		results[rt.name] = codexForeignResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin, codexFake)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Codex resume hook for another thread\nGo:     %s\nnative: %s", results["go"], native)
	}
}

func codexForeignResumeOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, codexFake string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	codexDir, codexHome := filepath.Join(world, "codex-fixture"), filepath.Join(world, "codex-home")
	for _, dir := range []string{codexDir, codexHome} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	installPrivateCodexStop(t, codexHome, executable)
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"CODEX_HOME="+codexHome, "TMT_GO_CODEX_HOOK_FIXTURE="+codexDir)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "codex-foreign", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v codex)" = "$2" ] || { printf '97\n' > "$3.final"; exit 97; }
/bin/stty -echo || exit
"$1" run --save Worker "$2"; printf '%s\n' "$?" > "$3.run.tmp" && /bin/mv "$3.run.tmp" "$3.run"
until [ -e "$3.go-resume" ]; do /bin/sleep 0.02; done
"$1" resume -- Worker 2> "$3.err"; printf '%s\n' "$?" > "$3.final.tmp" && /bin/mv "$3.final.tmp" "$3.final"
printf '0\n' > "$3.settled.tmp" && /bin/mv "$3.settled.tmp" "$3.settled"
IFS= read -r keep
`, "fixture", executable, codexFake, steps, panePath},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	t.Cleanup(func() { waitPrivateLaunchSettled(t, steps+".settled", root) })
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(steps + ".err")
				t.Fatalf("%s: %s: %v; resume stderr %q", filepath.Base(executable), what, ctx.Err(), stderr)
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
		var remembered, bound sql.NullString
		var pending, stale sql.NullInt64
		_ = db.QueryRowContext(ctx, `SELECT p.provider_session_id, p.resume_pending_at_ms, p.stale_at_ms
			FROM identity_session_preferences p
			JOIN identities i ON i.id = p.identity_id WHERE i.canonical_name = 'worker'`).Scan(&remembered, &pending, &stale)
		_ = db.QueryRowContext(ctx, `SELECT b.observed_provider_session_id FROM bindings b
			JOIN identities i ON i.id = b.identity_id WHERE i.canonical_name = 'worker'`).Scan(&bound)
		return "remembered=" + remembered.String + " bound=" + bound.String +
			" pending=" + map[bool]string{true: "set", false: "clear"}[pending.Valid] +
			" stale=" + map[bool]string{true: "set", false: "clear"}[stale.Valid]
	}
	// Thread 1 is started and remembered by a fresh Codex run.
	poll("codex ready", exists(filepath.Join(codexDir, "provider-ready")))
	poll("codex admitted", func() bool { return resumedWorkerRunning(t, ctx, root) })
	send("start")
	poll("codex start", exists(filepath.Join(codexDir, "start")))
	send("quit")
	poll("codex run exit", exists(steps+".run"))
	poll("codex remembered", func() bool { return rememberedDriverSession(t, ctx, root, "codex") })
	for _, name := range []string{"provider-ready", "start"} {
		_ = os.Remove(filepath.Join(codexDir, name))
	}
	// Resume thread 1; its hook reports thread 2.
	if err := os.WriteFile(steps+".go-resume", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	poll("resumed codex ready", exists(filepath.Join(codexDir, "provider-ready")))
	// GO2-24: a hook whose captured binding is overtaken by the admission is
	// refused in both runtimes, so the step follows the visible admission.
	poll("resumed codex admitted", func() bool { return resumedWorkerRunning(t, ctx, root) })
	send("resume")
	poll("foreign resume hook", exists(filepath.Join(codexDir, "resume")))
	during := read()
	send("quit")
	poll("resume exit", exists(steps+".final"))
	status, _ := os.ReadFile(steps + ".final")
	stderr, _ := os.ReadFile(steps + ".err")
	var lines []string
	for line := range strings.Lines(string(stderr)) {
		if !strings.Contains(line, "pane borders are off") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	text := strings.ReplaceAll(strings.Join(lines, " "), filepath.Base(executable)+":", "<tmt>:")
	return "during: " + during + " | status=" + strings.TrimSpace(string(status)) + " stderr=" + text + " | after: " + read()
}

// GO2-23 (5): a Claude resume of session S whose startup hook names another
// session. Go and native must end with the same remembered session and the
// same binding session.
func TestClaudeResumeStartupForAnotherSessionMatchesNative(t *testing.T) {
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
		results[rt.name] = claudeForeignResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin, claudeFake)
		t.Logf("%s: %s", rt.name, results[rt.name])
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("Claude resume startup for another session\nGo:     %s\nnative: %s", results["go"], native)
	}
}

func claudeForeignResumeOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, claudeFake string) string {
	t.Helper()
	const other = "77777777-7777-4777-8777-777777777777"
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
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "claude-foreign", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v claude)" = "$2" ] || { printf '97\n' > "$3.final"; exit 97; }
/bin/stty -echo || exit
"$1" run --save Worker claude; printf '%s\n' "$?" > "$3.run.tmp" && /bin/mv "$3.run.tmp" "$3.run"
until [ -e "$3.go-resume" ]; do /bin/sleep 0.02; done
# Only the resumed fake reports the other session.
TMT_FAKE_CLAUDE_SESSION="$5" "$1" resume -- Worker 2> "$3.err"; printf '%s\n' "$?" > "$3.final.tmp" && /bin/mv "$3.final.tmp" "$3.final"
printf '0\n' > "$3.settled.tmp" && /bin/mv "$3.settled.tmp" "$3.settled"
IFS= read -r keep
`, "fixture", executable, claudeFake, steps, panePath, other},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	t.Cleanup(func() { waitPrivateLaunchSettled(t, steps+".settled", root) })
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(steps + ".err")
				t.Fatalf("%s: %s: %v; resume stderr %q", filepath.Base(executable), what, ctx.Err(), stderr)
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
		var remembered, bound sql.NullString
		var pending, stale sql.NullInt64
		_ = db.QueryRowContext(ctx, `SELECT p.provider_session_id, p.resume_pending_at_ms, p.stale_at_ms
			FROM identity_session_preferences p
			JOIN identities i ON i.id = p.identity_id WHERE i.canonical_name = 'worker'`).Scan(&remembered, &pending, &stale)
		_ = db.QueryRowContext(ctx, `SELECT b.observed_provider_session_id FROM bindings b
			JOIN identities i ON i.id = b.identity_id WHERE i.canonical_name = 'worker'`).Scan(&bound)
		return "remembered=" + remembered.String + " bound=" + bound.String +
			" pending=" + map[bool]string{true: "set", false: "clear"}[pending.Valid] +
			" stale=" + map[bool]string{true: "set", false: "clear"}[stale.Valid]
	}
	// Session S is started and remembered by a fresh Claude run.
	poll("claude ready", exists(filepath.Join(claudeDir, "ready")))
	poll("claude admitted", func() bool { return claudeWorkerRunning(t, ctx, root) })
	send("startup")
	poll("claude startup", exists(filepath.Join(claudeDir, "startup")))
	send("exit")
	poll("claude run exit", exists(steps+".run"))
	poll("claude remembered", func() bool { return rememberedDriverSession(t, ctx, root, "claude") })
	for _, name := range []string{"ready", "argv", "startup"} {
		_ = os.Remove(filepath.Join(claudeDir, name))
	}
	// Resume S; after the visible admission (GO2-24) its startup names another session.
	if err := os.WriteFile(steps+".go-resume", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	poll("resumed claude ready", exists(filepath.Join(claudeDir, "ready")))
	poll("resumed claude admitted", func() bool { return resumedWorkerRunning(t, ctx, root) })
	if got, err := os.ReadFile(filepath.Join(claudeDir, "session")); err != nil || string(got) != other {
		t.Fatalf("the resumed fake does not report the other session: %q, %v", got, err)
	}
	send("startup")
	poll("foreign startup hook", exists(filepath.Join(claudeDir, "startup")))
	during := read()
	send("exit")
	poll("resume exit", exists(steps+".final"))
	status, _ := os.ReadFile(steps + ".final")
	return "during: " + during + " | status=" + strings.TrimSpace(string(status)) + " | after: " + read()
}
