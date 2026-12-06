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

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// automaticRunName is native identity::automatic_name: the harness and 12
// lowercase hex digits of a fresh UUID.
var automaticRunName = regexp.MustCompile(`\bclaude-[0-9a-f]{12}\b`)

// TestRunCommandSelectionMatchesNative pins native run.rs naming and
// select_command (CLI-26) in a private tmux pane: a bare registered provider
// runs under an automatic name, a name alone relaunches the identity's
// preferred harness, and the refusals.
func TestRunCommandSelectionMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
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
	modes := []string{"bare", "bare-save", "remembered", "none", "collision", "dash", "bare-add", "reserved-name"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			results[rt.name][mode] = runSelectOutcome(t, ctx, rt.executable, rt.rootKey, bin, mode)
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
		}
	}
	want := map[string][]string{
		// The automatic name is reported after the pane-border hint, just
		// before the spawn (native run.rs:688-695).
		"bare": {"run=0 ", "pane-border-status top <tmt>: Temporary name: claude-<auto>; name this agent with <tmt> this <name>",
			"identities=claude-<auto>", "pane=A", "launched=true"},
		"bare-save": {"run=0 ", "pane-border-status top <tmt>: Saved name: claude-<auto>; name this agent with <tmt> this <name>",
			"identities=claude-<auto>", "pane=A", "launched=true"},
		"remembered": {"run=0 ", "identities=worker", "pane=A", "launched=true"},
		"none":       {"run=1 ", "Specify a command, e.g. <tmt> run opus claude; no usable harness is remembered", "launched=false"},
		"collision": {"run=5 ", "'claude' is both an identity and a registered command. Use `<tmt> run claude claude` to launch that identity",
			"launched=false"},
		"reserved-name": {"run=1 error: " + strings.TrimSuffix(core.ErrNamePaneTarget.Error(), ".") + " identities= pane=none launched=false"},
		"dash":          {"run=1 ", "The command must not start with '-'. TMT options go before the name", "launched=false"},
		// GO1-03: native Bind renames an automatic identity only without a
		// pane selector (binding_command.rs:584-590), so an explicit add of
		// the running automatic member's pane refuses.
		"bare-add": {"run=0 ", "identities=claude-<auto>,renamed pane=A", "launched=true", `add={"error":{"code":"PANE_ALREADY_BOUND"`},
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

func runSelectOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, mode string) string {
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
	if mode == "reserved-name" {
		driver := writeAdmittedGrammarFixture(t, world)
		cmd := exec.CommandContext(ctx, executable, "driver", "install", driver, "--yes", "--json")
		cmd.Dir, cmd.Env = world, clitest.RequireEnvironment(t, env)
		if out, err := clitest.CombinedOutput(cmd); err != nil {
			t.Fatalf("install private grammar: %v, %s", err, out)
		}
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "run", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
/bin/stty -echo || exit
case "$4" in
remembered)
  "$1" run --save Worker claude 2> "$2.pre.err"; printf '%s\n' "$?" > "$2.pre"
  until [ -e "$2.go" ]; do /bin/sleep 0.02; done
  "$1" run Worker 2> "$2.err" ;;
collision) "$1" identity create claude > /dev/null 2> "$2.pre.err"; "$1" run claude 2> "$2.err" ;;
bare|bare-add) "$1" run claude 2> "$2.err" ;;
bare-save) "$1" run --save claude 2> "$2.err" ;;
none) "$1" run Worker 2> "$2.err" ;;
dash) "$1" run Worker -x 2> "$2.err" ;;
reserved-name) "$1" run fx1 claude 2> "$2.err" ;;
esac
printf '%s\n' "$?" > "$2.tmp" && /bin/mv "$2.tmp" "$2.out"
IFS= read -r keep
`, "fixture", executable, steps, panePath, mode},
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
				pre, _ := os.ReadFile(steps + ".pre.err")
				t.Fatalf("%s %s: %s: %v; stderr %q pre %q", filepath.Base(executable), mode, what, ctx.Err(), stderr, pre)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	send := func(text string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", text)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	// A launched fake Claude: admitted, started, then ended by its pane.
	finish := func() {
		poll("claude ready", func() bool { return exists(filepath.Join(claudeDir, "ready")) })
		send("startup")
		poll("claude startup", func() bool { return exists(filepath.Join(claudeDir, "startup")) })
		send("exit")
	}
	launched := false
	if mode == "remembered" {
		finish()
		poll("first run exit", func() bool { return exists(steps + ".pre") })
		for _, name := range []string{"ready", "startup"} {
			if err := os.Remove(filepath.Join(claudeDir, name)); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(steps+".go", nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	poll("run ready or exit", func() bool { return exists(filepath.Join(claudeDir, "ready")) || exists(steps+".out") })
	added := ""
	if exists(filepath.Join(claudeDir, "ready")) {
		launched = true
		if mode == "bare-add" {
			// Native grammar/presence.rs:69-73: --socket requires --expect (the
			// guarded form), so a plain add names the pane on the caller's
			// server, the asserted private one, through its TMUX claim.
			claim := server.Socket + "," + strings.TrimSpace(server.Run("display-message", "-p", "#{pid}")) + ",0"
			cmd := exec.CommandContext(ctx, executable, "add", pane.PaneID, "Renamed", "--json")
			cmd.Dir, cmd.Env = world, clitest.RequireEnvironment(t, append(env, "TMUX="+claim, "TMUX_PANE="+pane.PaneID))
			out, _ := clitest.CombinedOutput(cmd)
			added = " add=" + regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`).
				ReplaceAllString(strings.ReplaceAll(strings.TrimSpace(string(out)), pane.PaneID, "<pane>"), "<id>")
		}
		finish()
	}
	poll("run exit", func() bool { return exists(steps + ".out") })
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	rows, err := db.QueryContext(ctx, `SELECT canonical_name FROM identities ORDER BY canonical_name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if automaticRunName.MatchString(name) && automaticRunName.FindString(name) == name {
			name = "claude-<auto>"
		}
		names = append(names, name)
	}
	_ = rows.Close()
	var bound string
	err = db.QueryRowContext(ctx, `SELECT pane_id FROM bindings`).Scan(&bound)
	_ = db.Close()
	paneName := "none"
	if err == nil {
		paneName = map[bool]string{true: "A", false: "other"}[bound == pane.PaneID]
	}
	status, _ := os.ReadFile(steps + ".out")
	stderr, _ := os.ReadFile(steps + ".err")
	text := strings.Join(strings.Fields(string(stderr)), " ")
	text = strings.ReplaceAll(text, filepath.Base(executable)+" ", "<tmt> ")
	text = strings.ReplaceAll(text, filepath.Base(executable)+":", "<tmt>:")
	text = automaticRunName.ReplaceAllString(text, "claude-<auto>")
	text = strings.ReplaceAll(text, server.Socket, "<socket>")
	return "run=" + strings.TrimSpace(string(status)) + " " + text + " identities=" + strings.Join(names, ",") +
		" pane=" + paneName + " launched=" + map[bool]string{true: "true", false: "false"}[launched] + added
}
