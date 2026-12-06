package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestResumeInHerdrPaneMatchesNative pins native resume through
// Host::for_caller in an approved herdr pane (CLI-25 R3). A member records
// its Claude session in an ordinary tmux pane of a private server, then a
// fake herdr pane on the same server resumes it: by name with --host
// herdr, with no name and no host (the herdr pane's own identity, after
// native resume_command.rs prepare), and --new for a fresh start. Only the
// launch's --resume argument, the exit statuses and the bound pane are
// compared.
func TestResumeInHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-hr-")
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
	plan := []herdrStep{
		{"tmux", "run --save -- Member claude", []string{"startup"}},
		{"herdr", "resume --host herdr Member", nil},
		{"herdr", "resume", nil},
		{"herdr", "resume --new Member", nil},
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name] = herdrResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin, plan)
		for _, line := range results[rt.name] {
			t.Logf("%s: %s", rt.name, line)
		}
	}
	for _, want := range []string{
		"run --save -- Member claude -> 0 resumed=false bound=tmux/Member/",
		"resume --host herdr Member -> 0 resumed=true bound=herdr/Member/",
		"resume -> 0 resumed=true bound=herdr/Member/",
		"resume --new Member -> 0 resumed=false bound=herdr/Member/",
	} {
		if !strings.Contains(strings.Join(results["go"], "\n"), want) {
			t.Fatalf("Go resume in herdr = %q; missing %q", results["go"], want)
		}
	}
	if native, ok := results["native"]; ok && strings.Join(native, "\n") != strings.Join(results["go"], "\n") {
		t.Fatalf("resume in herdr\nGo:     %q\nnative: %q", results["go"], native)
	}
}

// herdrPaneRunner runs cmd-<tag>-<n> files in order in its pane, each as
// the runtime's argv, and keeps each status in status-<tag>-<n>. The herdr
// pane names itself through the fixture's caller variable and drops tmux.
const herdrPaneRunner = `tag=$1 exe=$2 n=1
while :; do
  while [ ! -f "cmd-$tag-$n" ]; do [ -f done ] && exit 0; sleep 0.05; done
  eval "set -- $(cat "cmd-$tag-$n")"
  if [ "$tag" = herdr ]; then
    env -u TMUX -u TMUX_PANE FIXTURE_HERDR_PANE=herdr-1 "$exe" "$@"
  else
    "$exe" "$@"
  fi
  printf '%s' "$?" > "status-$tag-$n"
  n=$((n+1))
done`

// TestClaudeCallbacksInHerdrPaneMatchNative pins native for_verified_caller
// for Claude callbacks in an approved external pane: the startup callback
// of a Claude run in the herdr pane reaches its binding through the herdr
// caller, so its session is remembered there, and a resume with no name in
// the same pane resumes it.
func TestClaudeCallbacksInHerdrPaneMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-hc-")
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
	plan := []herdrStep{
		{"herdr", "run --host herdr --save -- Member claude", []string{"startup"}},
		{"herdr", "resume", nil},
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name] = herdrResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin, plan)
		for _, line := range results[rt.name] {
			t.Logf("%s: %s", rt.name, line)
		}
	}
	got := strings.Join(results["go"], "\n")
	for _, want := range []string{"startup: {\"hookSpecificOutput\"", "resume -> 0 resumed=true bound=herdr/Member/"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Go Claude callbacks in herdr = %q; missing %q", results["go"], want)
		}
	}
	if native, ok := results["native"]; ok && strings.Join(native, "\n") != got {
		t.Fatalf("Claude callbacks in herdr\nGo:     %q\nnative: %q", results["go"], native)
	}
}

// herdrStep is one command in a pane ("tmux" or "herdr") and the fake
// Claude steps typed before exit; each step's callback output is recorded.
type herdrStep struct {
	tag, argv string
	steps     []string
}

var herdrOpaque = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|\d{10,}`)

func herdrResumeOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin string, plan []herdrStep) []string {
	t.Helper()
	world, err := os.MkdirTemp("/tmp", "g2-hw-")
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
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(world, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	diagnose := func() string { return "" }
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		wait, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		for !ok() {
			select {
			case <-wait.Done():
				t.Fatalf("%s %s never happened\n%s", filepath.Base(executable), what, diagnose())
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	paneEnv := []string{"PATH=" + bin + ":" + clitest.ToolPath, "HOME=" + filepath.Join(world, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(world, "config"), rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
		"TMT_EXECUTABLE=" + executable, "TMT_FAKE_CLAUDE=" + claudeDir, "CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude-config")}
	env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), append(slices.Clone(paneEnv),
		"TMT_PTY_PANE=", "TMT_PTY_SOCKET=", "HERDR_PANE_ID=", "HERDR_SOCKET_PATH=", "HERDR_ENV=")))
	driver := filepath.Join(world, "tmt-driver-herdr")
	if err := os.WriteFile(driver, []byte(herdrFixtureDriver), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile("capabilities", `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`)
	writeFile("marker", "null")
	installed, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Args: []string{"driver", "install", driver, "--yes"},
		Env: env, Dir: world, Timeout: 10 * time.Second, MaxOut: 4096})
	if err != nil || installed.ExitCode != 0 {
		t.Fatalf("install private herdr driver: %+v, %v", installed, err)
	}

	// Both panes keep tmux's own TMUX and TMUX_PANE through a clean
	// environment; the herdr runner drops them for its launches.
	server := tmuxtest.Start(t)
	keep := `exec env -i TMUX="$TMUX" TMUX_PANE="$TMUX_PANE" "$@"`
	pane := func(tag string) string {
		args := []string{"new-window", "-d", "-t", "=t:", "-c", world, "-P", "-F", "#{pane_id}", "/bin/sh", "-c", keep, "keep"}
		args = append(slices.Concat(args, paneEnv), "/bin/sh", "-c", herdrPaneRunner, "runner", tag, executable)
		return strings.TrimSpace(server.Run(args...))
	}
	tmuxPane, herdrPane := pane("tmux"), pane("herdr")
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(world, "done"), nil, 0o600) })
	var shellPID int
	if _, err := fmt.Sscan(strings.TrimSpace(server.Run("display-message", "-p", "-t", herdrPane, "#{pane_pid}")), &shellPID); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(world, "herdr.sock")
	writeFile("caller", fmt.Sprintf(`{"ok":{"pane":{"id":"herdr-1","socket":%q,"shellPid":%d}}}`, socket, shellPID))
	writeFile("server", fmt.Sprintf(`{"ok":{"server":{"socket":%q,"pid":%d,"startTime":"opaque"}}}`, socket, os.Getpid()))
	writeFile("snapshot", fmt.Sprintf(`{"ok":{"panes":[{"id":"herdr-1","panePid":%d,"command":"sh","target":"h1","cwd":null,"agentName":null,"suggestedName":null,"marker":__MARKER__}]}}`, shellPID))
	diagnose = func() string {
		var b strings.Builder
		for _, p := range []string{tmuxPane, herdrPane} {
			b.WriteString("pane " + p + ":\n" + server.Run("capture-pane", "-p", "-J", "-t", p, "-S", "-60") + "\n")
		}
		for _, name := range []string{"calls", "marker"} {
			data, err := os.ReadFile(filepath.Join(world, name))
			fmt.Fprintf(&b, "%s: %q %v\n", name, data, err)
		}
		fmt.Fprintf(&b, "binding: %s", herdrActiveBinding(t, ctx, root))
		return b.String()
	}
	typeLine := func(pane, line string) {
		server.Run("send-keys", "-t", pane, "-l", line)
		server.Run("send-keys", "-t", pane, "Enter")
	}
	// launch runs one command in a pane and drives the fake Claude through
	// the given steps, then exit, and reports what the launch resumed.
	counts := map[string]int{}
	var got []string
	launch := func(tag, pane, argv string, steps ...string) (status, resumed string) {
		for _, name := range []string{"ready", "argv"} {
			_ = os.Remove(filepath.Join(claudeDir, name))
		}
		counts[tag]++
		n := counts[tag]
		writeFile(fmt.Sprintf("cmd-%s-%d", tag, n), argv)
		waitFor(argv+" start", func() bool { return exists(filepath.Join(claudeDir, "ready")) })
		for _, step := range steps {
			_ = os.Remove(filepath.Join(claudeDir, step))
			typeLine(pane, step)
			waitFor(argv+" "+step, func() bool { return exists(filepath.Join(claudeDir, step)) })
			output, _ := os.ReadFile(filepath.Join(claudeDir, step))
			got = append(got, step+": "+herdrOpaque.ReplaceAllString(strings.TrimSpace(string(output)), "<id>"))
		}
		args, _ := os.ReadFile(filepath.Join(claudeDir, "argv"))
		resumed = fmt.Sprint(strings.Contains(string(args), "--resume\x00"))
		typeLine(pane, "exit")
		statusFile := filepath.Join(world, fmt.Sprintf("status-%s-%d", tag, n))
		waitFor(argv+" exit", func() bool { return exists(statusFile) })
		data, _ := os.ReadFile(statusFile)
		return string(data), resumed
	}
	for _, step := range plan {
		pane := map[string]string{"tmux": tmuxPane, "herdr": herdrPane}[step.tag]
		status, resumed := launch(step.tag, pane, step.argv, step.steps...)
		got = append(got, fmt.Sprintf("%s -> %s resumed=%s bound=%s", step.argv, status, resumed, herdrActiveBinding(t, ctx, root)))
	}
	return got
}

// herdrActiveBinding is the one active binding's host, identity name and
// runtime state.
func herdrActiveBinding(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT b.transport, i.name, b.runtime_state FROM bindings b
		JOIN identities i ON i.id = b.identity_id WHERE i.retired_at_ms IS NULL`)
	if err != nil {
		return "error"
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var transport, name string
		var state sql.NullString
		if rows.Scan(&transport, &name, &state) != nil {
			return "error"
		}
		found = append(found, transport+"/"+name+"/"+state.String)
	}
	if len(found) != 1 {
		return fmt.Sprint(found)
	}
	return found[0]
}
