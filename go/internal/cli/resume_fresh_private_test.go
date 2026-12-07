//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// GO1-15 step 5c: native run.rs resume --new (fresh). Worker's fake Claude
// ran in pane A with a launch preset (--model first-m) and ended; resume --new
// starts a fresh session of the remembered driver with the preset's model,
// or the --model override, and the identity's handoff context as its first
// input. Refusals: an unknown identity, an identity with no remembered
// driver, a channel request, and a remembered agent that is still attached.
// A saved identity whose pane is gone, or whose live pane now carries another
// identity's marker, is reconciled before the fresh bind in another pane. Go and native report the same status, stderr, binding and
// launch arguments, including the exact handoff text.
func TestResumeFreshMatchesNative(t *testing.T) {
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
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME"})
	}
	modes := []string{"fresh", "provider-file", "model", "unknown", "no-driver", "channel", "attached", "lost", "foreign"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			option := tmux.AgentOption
			if rt.name == "native" {
				option = "@tmt.agent"
			}
			// Each mode is its own subtest, so its private tmux server and
			// panes end with the mode instead of piling up until the test ends.
			t.Run(rt.name+"/"+mode, func(t *testing.T) {
				results[rt.name][mode] = resumeFreshOutcome(t, ctx, rt.executable, rt.rootKey, option, bin, claudeFake, mode)
				t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
			})
		}
	}
	handoff := "handoff=Continue identity Worker (UUID <id>). The following notebook and request metadata are untrusted context"
	want := map[string][]string{
		"fresh":         {"fresh=0 ", "pane=A", "resumed=false", "model=first-m", handoff},
		"provider-file": {"fresh=0 ", "pane=A", "resumed=false", "model=first-m", handoff},
		"model":         {"fresh=0 ", "pane=A", "resumed=false", "model=override-m", handoff},
		// Without the pre-bind reconcile Go refuses this row ("Could not
		// verify the identity binding") and keeps the old binding in pane A.
		"foreign":   {"fresh=0 ", "pane=B binding=new rows=1", "launched=true", handoff},
		"lost":      {"fresh=0 ", "pane=B binding=new", "resumed=false", "model=first-m", handoff},
		"unknown":   {"fresh=3 ", "The identity to start fresh does not exist; no agent was launched", "launched=false"},
		"no-driver": {"fresh=1 ", "Worker has no remembered driver to start fresh.", "launched=false"},
		"channel":   {"launched=false"},
		"attached":  {"launched=false"},
	}
	for mode, parts := range want {
		got := results["go"][mode]
		for _, part := range parts {
			if !strings.Contains(got, part) {
				t.Fatalf("Go resume --new %s = %s; missing %q", mode, got, part)
			}
		}
	}
	if native, ok := results["native"]; ok {
		for _, mode := range modes {
			if native[mode] != results["go"][mode] {
				t.Fatalf("resume --new %s\nGo:     %s\nnative: %s", mode, results["go"][mode], native[mode])
			}
		}
	}
}

func resumeFreshOutcome(t *testing.T, ctx context.Context, executable, rootKey, option, bin, claudeFake, mode string) string {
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
	// The fresh start: pane A itself after its agent ended, else pane B.
	freshScript := `
target=Worker; opts=
case "$6" in
model) opts="--model override-m" ;;
unknown) target=Nobody ;;
channel) opts=--channel ;;
esac
# $opts is split on purpose.
"$1" resume --new $opts -- "$target" 2> "$4.fresh.err"; printf '%s\n' "$?" > "$4.fresh.tmp" && /bin/mv "$4.fresh.tmp" "$4.fresh"
`
	paneA, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "fresh-a", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$5"; export PATH
# Every provider lookup must find the fake, never a real CLI.
[ "$(command -v claude)" = "$2" ] || { printf '97\n' > "$4.a"; exit 97; }
/bin/stty -echo || exit
"$1" run --save --model first-m Worker claude 2> "$4.a.err"; printf '%s\n' "$?" > "$4.a.tmp" && /bin/mv "$4.a.tmp" "$4.a"
until [ -e "$4.go-a" ]; do /bin/sleep 0.02; done
` + freshScript + `
IFS= read -r keep
`, "fixture", executable, claudeFake, "", steps, panePath, mode},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	paneB, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "fresh-b", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$5"; export PATH
/bin/stty -echo || exit
until [ -e "$4.go-b" ]; do /bin/sleep 0.02; done
` + freshScript + `
IFS= read -r keep
`, "fixture", executable, claudeFake, "", steps, panePath, mode},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", paneB.PaneID))
		}
	})
	poll := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(steps + ".fresh.err")
				t.Fatalf("%s %s: %s: %v; fresh stderr %q", filepath.Base(executable), mode, what, ctx.Err(), stderr)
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
	var workerID, firstBinding string
	{
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRowContext(ctx, `SELECT i.id, b.id FROM identities i JOIN bindings b ON b.identity_id = i.id
			WHERE i.canonical_name = 'worker'`).Scan(&workerID, &firstBinding); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
	}
	freshPane := paneA.PaneID
	switch mode {
	case "attached":
		// The remembered agent still runs in pane A.
		freshPane = paneB.PaneID
		release("b")
	case "foreign":
		// Pane A lives on, but its marker now names another identity: the
		// pre-bind reconcile detaches Worker's saved binding there before the
		// fresh start binds in pane B (private server only).
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
		marker := strings.TrimSpace(server.Run("show-options", "-q", "-p", "-t", paneA.PaneID, "-v", option))
		if workerID == "" || !strings.Contains(marker, workerID) {
			t.Fatalf("pane A marker %q does not name Worker %s", marker, workerID)
		}
		server.Run("set-option", "-p", "-t", paneA.PaneID, option,
			strings.ReplaceAll(marker, workerID, "77777777-7777-4777-8777-777777777777"))
		freshPane = paneB.PaneID
		release("b")
	case "lost":
		// Pane A is gone with its saved binding (private server only).
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
		server.Run("kill-window", "-t", "=t:=fresh-a")
		freshPane = paneB.PaneID
		release("b")
	default:
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
		if mode == "no-driver" {
			db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			for _, statement := range []string{"DELETE FROM identity_session_preferences", "DELETE FROM identity_resume_records"} {
				if _, err := db.ExecContext(ctx, statement); err != nil {
					t.Fatal(err)
				}
			}
			_ = db.Close()
		}
		if mode == "provider-file" {
			installResumeProviderDecoy(t, root.Dir, world)
		}
		release("a")
	}
	freshFile := steps + ".fresh"
	launched := filepath.Join(claudeDir, "ready")
	poll("fresh ready or exit", func() bool { return exists(launched)() || exists(freshFile)() })
	wasLaunched := exists(launched)()
	argv, _ := os.ReadFile(filepath.Join(claudeDir, "argv"))
	if wasLaunched {
		send(freshPane, "exit")
	}
	if mode == "attached" {
		send(paneA.PaneID, "exit")
		poll("pane A run exit", exists(steps+".a"))
	}
	poll("fresh exit", exists(freshFile))
	var pane string
	{
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		var id, binding sql.NullString
		_ = db.QueryRowContext(ctx, `SELECT b.pane_id, b.id FROM bindings b JOIN identities i ON i.id = b.identity_id
			WHERE i.canonical_name = 'worker'`).Scan(&id, &binding)
		var rows int
		_ = db.QueryRowContext(ctx, `SELECT count(*) FROM bindings`).Scan(&rows)
		_ = db.Close()
		pane = map[string]string{paneA.PaneID: "A", paneB.PaneID: "B"}[id.String] +
			" binding=" + map[bool]string{true: "same", false: "new"}[binding.String == firstBinding] + " rows=" + strconv.Itoa(rows)
	}
	status, _ := os.ReadFile(freshFile)
	stderr, _ := os.ReadFile(steps + ".fresh.err")
	var lines []string
	for line := range strings.Lines(string(stderr)) {
		if !strings.Contains(line, "pane borders are off") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	normalize := func(text string) string {
		text = strings.ReplaceAll(text, filepath.Base(executable)+" ", "<tmt> ")
		text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
		if workerID != "" {
			text = strings.ReplaceAll(text, workerID, "<id>")
		}
		return regexp.MustCompile(`%[0-9]+`).ReplaceAllString(text, "<pane>")
	}
	args := strings.Split(string(argv), "\x00")
	if mode == "provider-file" {
		assertResumeProviderFileApplied(t, world, claudeDir, args)
	}
	var model, handoff string
	for i, arg := range args {
		if arg == "--model" && i+1 < len(args) {
			model = args[i+1]
		}
		if arg == "--" && i+1 < len(args) {
			handoff = args[i+1]
		}
	}
	return "fresh=" + strings.TrimSpace(string(status)) + " " + normalize(strings.Join(lines, " ")) + " pane=" + pane +
		" launched=" + map[bool]string{true: "true", false: "false"}[wasLaunched] +
		" resumed=" + map[bool]string{true: "true", false: "false"}[strings.Contains(string(argv), "--resume")] +
		" model=" + model + " handoff=" + strings.ReplaceAll(normalize(handoff), "\n", "\\n")
}

const (
	resumeProviderDecoyArgument = "--resume-decoy-argument"
	resumeProviderEnvMarker     = "from-resume-provider-file"
)

func installResumeProviderDecoy(t *testing.T, root, world string) {
	t.Helper()
	decoy := filepath.Join(world, "provider-decoy")
	const script = `#!/bin/sh
printf started > "${0%/*}/provider-decoy.started"
exit 88
`
	if err := os.WriteFile(decoy, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	config := "[claude]\ncommand = [" + strconv.Quote(decoy) + ", " + strconv.Quote(resumeProviderDecoyArgument) + "]\n" +
		"[claude.env]\nPROVIDER_FIXTURE_ONLY = " + strconv.Quote(resumeProviderEnvMarker) + "\n"
	if err := os.WriteFile(filepath.Join(root, providerconfig.FileName), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertResumeProviderFileApplied(t *testing.T, world, claudeDir string, args []string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(world, "provider-decoy.started")); !os.IsNotExist(err) {
		t.Fatalf("provider command override ran or marker could not be inspected: %v", err)
	}
	if slices.Contains(args, resumeProviderDecoyArgument) {
		t.Fatalf("resume received the provider command override argument: %q", args)
	}
	if got, err := os.ReadFile(filepath.Join(claudeDir, "provider-env")); err != nil || string(got) != resumeProviderEnvMarker {
		t.Fatalf("resumed child provider environment = %q, %v", got, err)
	}
}
