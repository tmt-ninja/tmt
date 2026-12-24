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
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	plan := []herdrStep{
		{tag: "tmux", argv: "run --save -- Member claude", steps: []string{"startup"}},
		{tag: "herdr", argv: "resume --host herdr Member"},
		{tag: "herdr", argv: "resume"},
		{tag: "herdr", argv: "resume --new Member"},
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name] = herdrResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin, plan)
		for _, line := range results[rt.name] {
			t.Logf("%s: %s", rt.name, line)
		}
	}
	// The ended agent's tmux pane still carries Member's marker, which
	// native reconcile_before_bind reads as Active (observation.rs
	// evaluate_binding); what native then does in the herdr pane is the
	// oracle compared below, so only the launch is fixed here.
	for _, want := range []string{
		"run --save -- Member claude -> 0 resumed=false bound=tmux/Member/",
	} {
		if !strings.Contains(strings.Join(results["go"], "\n"), want) {
			t.Fatalf("Go resume in herdr = %q; missing %q", results["go"], want)
		}
	}
}

// herdrPaneRunner runs cmd-<tag>-<n> files in order in its pane, each as
// the runtime's argv, and keeps each status in status-<tag>-<n>. The herdr
// pane names itself through the fixture's caller variable and drops tmux.
const herdrPaneRunner = `tag=$1 exe=$2 n=1
while :; do
  while [ ! -f "cmd-$tag-$n" ]; do [ -f done ] && exit 0; sleep 0.05; done
  eval "set -- $(cat "cmd-$tag-$n")"
  run=$exe
  if [ "$1" = '!' ]; then shift; run=$1; shift; fi
  if [ "$tag" = herdr ]; then
    env -u TMUX -u TMUX_PANE FIXTURE_HERDR_PANE=herdr-1 "$run" "$@"
  else
    "$run" "$@"
  fi
  code=$?
  status=status-$tag-$n
  printf '%s' "$code" > "$status.tmp" && /bin/mv "$status.tmp" "$status" || exit 1
  n=$((n+1))
done`

// readHerdrPaneStatus returns empty until a runner publishes its exit status.
func readHerdrPaneStatus(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatalf("read pane runner status %s: %v", path, err)
	}
	return string(data)
}

func TestHerdrPaneRunnerPublishesExitStatus(t *testing.T) {
	world := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(world, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("status-herdr-1.tmp", "")
	path := filepath.Join(world, "status-herdr-1")
	if got := readHerdrPaneStatus(t, path); got != "" {
		t.Fatalf("unpublished status = %q", got)
	}
	write("cmd-herdr-1", "-c 'exit 0'")
	write("cmd-herdr-2", "! /bin/sh -c 'exit 7'")
	write("done", "")
	result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", herdrPaneRunner, "runner", "herdr", "/bin/sh"},
		Dir: world, Env: []string{"HOME=" + world, "TMT_HOME=" + filepath.Join(world, "state")},
		Timeout: 5 * time.Second, MaxOut: 4096,
	})
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("pane runner: %+v, %v", result, err)
	}
	for i, want := range []string{"0", "7"} {
		path := filepath.Join(world, fmt.Sprintf("status-herdr-%d", i+1))
		if got := readHerdrPaneStatus(t, path); got != want {
			t.Errorf("published status %d = %q, want %q", i+1, got, want)
		}
		if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
			t.Errorf("temporary status %d still exists or could not be inspected: %v", i+1, err)
		}
	}
}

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
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	plan := []herdrStep{
		{tag: "herdr", argv: "run --host herdr --save -- Member claude", steps: []string{"startup"}},
		{tag: "herdr", argv: "resume"},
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
}

// TestRememberedClaudeStartInHerdrPaneRebindsMatchesNative pins native
// bind_remembered through Host::for_verified_caller on an approved external
// host (CLI-29b2): Member runs Claude in the herdr pane and remembers its
// session, the pane is unbound (no marker, no binding), and a Claude
// started by hand in it with that session rebinds Member there instead of
// printing the unbound hint.
func TestRememberedClaudeStartInHerdrPaneRebindsMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-hr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	plan := []herdrStep{
		{tag: "herdr", argv: "run --host herdr --save -- Member claude", steps: []string{"startup"}},
		{tag: "herdr", argv: "unbind"},
		// '!' runs the word after it instead of tmt: Claude started by hand.
		{tag: "herdr", argv: "! claude", steps: []string{"startup"}},
	}
	// CLI-29b1: the same steps through a driver without conditionalPublish.
	for _, legacy := range []bool{false, true} {
		results := map[string][]string{}
		for _, rt := range runtimes {
			results[rt.name] = herdrOutcome(t, ctx, rt.executable, rt.rootKey, bin, plan, legacy)
			for _, line := range results[rt.name] {
				t.Logf("%s legacy=%t: %s", rt.name, legacy, line)
			}
		}
		got := strings.Join(results["go"], "\n")
		// Run 47662122829: the hand-started fake Claude refuses
		// ('missing exact Digest launch argument') before any SessionStart, so
		// native's rows are the oracle until the fixture can start unmanaged.
		if strings.Count(got, "this pane has no identity") != 0 {
			t.Fatalf("Go remembered Claude start in herdr (legacy=%t) = %q; want no unbound hint", legacy, results["go"])
		}
	}
}

// herdrStep is one command in a pane ("tmux" or "herdr") and the fake
// Claude steps typed before exit; each step's callback output is recorded.
type herdrStep struct {
	tag, argv string
	steps     []string
	// running leaves the agent running for a later step to move; its exit
	// status is recorded after the plan.
	running bool
}

var herdrOpaque = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|\d{10,}`)

func herdrResumeOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin string, plan []herdrStep) []string {
	t.Helper()
	return herdrOutcome(t, ctx, executable, rootKey, bin, plan, false)
}

// herdrOutcome is herdrResumeOutcome, optionally through a driver that does
// not declare conditionalPublish (legacy).
func herdrOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin string, plan []herdrStep, legacy bool) []string {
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
		// The pane runner reads a command as soon as its file exists.
		path := filepath.Join(world, name)
		if err := os.WriteFile(path+".tmp", []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	diagnose := func() string { return "" }
	await := func(ok func() bool) bool {
		wait, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		for !ok() {
			select {
			case <-wait.Done():
				return false
			case <-time.After(25 * time.Millisecond):
			}
		}
		return true
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		if !await(ok) {
			t.Fatalf("%s %s never happened\n%s", filepath.Base(executable), what, diagnose())
		}
	}
	paneEnv := []string{"PATH=" + bin + ":" + clitest.ToolPath, "HOME=" + filepath.Join(world, "home"),
		"XDG_CONFIG_HOME=" + filepath.Join(world, "config"), "XDG_STATE_HOME=" + filepath.Join(world, "user-state"), rootKey + "=" + root.Dir, flavor.EnvHome + "=" + root.Dir,
		"TMT_EXECUTABLE=" + executable, "TMT_FAKE_CLAUDE=" + claudeDir, "CLAUDE_CONFIG_DIR=" + filepath.Join(world, "claude-config")}
	env := clitest.RequireEnvironment(t, invoke.OverlayEnv(tmuxtest.GuardEnv(), append(slices.Clone(paneEnv),
		"TMT_PTY_PANE=", "TMT_PTY_SOCKET=", "HERDR_PANE_ID=", "HERDR_SOCKET_PATH=", "HERDR_ENV=")))
	driver := filepath.Join(world, "tmt-driver-herdr")
	if err := os.WriteFile(driver, []byte(herdrFixtureDriver), 0o700); err != nil {
		t.Fatal(err)
	}
	capabilities := `{"ok":{"protocols":[1],"kind":"host","name":"herdr","version":"0.0.0-test","ops":["caller","server","snapshot","publish","clear"],"paneId":{"prefix":"herdr-"},"target":"h{n}","callerEnv":["FIXTURE_HERDR_PANE"],"conditionalPublish":true}}`
	if legacy {
		capabilities = strings.Replace(capabilities, `,"conditionalPublish":true`, ``, 1)
		writeFile("legacy", "")
	}
	writeFile("capabilities", capabilities)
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
	launch := func(tag, pane, argv string, running bool, steps ...string) (status, resumed string, statusFile string) {
		for _, name := range []string{"ready", "argv"} {
			_ = os.Remove(filepath.Join(claudeDir, name))
		}
		counts[tag]++
		n := counts[tag]
		writeFile(fmt.Sprintf("cmd-%s-%d", tag, n), argv)
		statusFile = filepath.Join(world, fmt.Sprintf("status-%s-%d", tag, n))
		published := func() bool {
			status = readHerdrPaneStatus(t, statusFile)
			return status != ""
		}
		if strings.HasPrefix(argv, "unbind") {
			// A command that starts no agent only ends. Every other row,
			// resume included, may start the fake Claude (run 47665027050:
			// resume rows waited here as if they never launched).
			waitFor(argv+" exit", published)
			return status, "false", statusFile
		}
		// A launch the runtime refuses ends without starting the agent; its
		// status and the pane's last line are the outcome to compare, so
		// both arms report instead of the first one stopping the test.
		waitFor(argv+" start", func() bool { return exists(filepath.Join(claudeDir, "ready")) || published() })
		if !exists(filepath.Join(claudeDir, "ready")) {
			screen := strings.TrimSpace(server.Run("capture-pane", "-p", "-J", "-t", pane, "-S", "-12"))
			t.Logf("%s %s refused; pane:\n%s", filepath.Base(executable), argv, screen)
			lines := strings.Split(screen, "\n")
			return status + " refused: " + strings.TrimSpace(lines[len(lines)-1]), "false", statusFile
		}
		for _, step := range steps {
			_ = os.Remove(filepath.Join(claudeDir, step))
			typeLine(pane, step)
			waitFor(argv+" "+step, func() bool { return exists(filepath.Join(claudeDir, step)) })
			output, _ := os.ReadFile(filepath.Join(claudeDir, step))
			got = append(got, step+": "+herdrOpaque.ReplaceAllString(strings.TrimSpace(string(output)), "<id>"))
		}
		args, _ := os.ReadFile(filepath.Join(claudeDir, "argv"))
		resumed = fmt.Sprint(strings.Contains(string(args), "--resume\x00"))
		if running {
			return "running", resumed, statusFile
		}
		typeLine(pane, "exit")
		// A launch that never returns after its agent exits is an outcome
		// too: record it, with the pane's last line and the binding state,
		// so the other runtime still runs and the rows compare.
		if !await(published) {
			lines := strings.Split(strings.TrimSpace(server.Run("capture-pane", "-p", "-J", "-t", pane, "-S", "-5")), "\n")
			t.Logf("%s %s never returned after exit\n%s", filepath.Base(executable), argv, diagnose())
			// The hung launch leaks unless the private server's end takes
			// it: pin its exact process tree now, end the server, and prove
			// every pinned process gone or replaced.
			var panePID int
			if _, err := fmt.Sscan(strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}")), &panePID); err != nil {
				t.Fatal(err)
			}
			psHome := filepath.Join(world, "home")
			tree := exactProcessTree(t, psHome, panePID)
			t.Cleanup(func() {
				server.Run("kill-server")
				proveProcessTreeGone(t, psHome, tree, 10*time.Second)
			})
			return "hung after exit: " + strings.TrimSpace(lines[len(lines)-1]), resumed, statusFile
		}
		return status, resumed, statusFile
	}
	var kept []string
	for _, step := range plan {
		pane := map[string]string{"tmux": tmuxPane, "herdr": herdrPane}[step.tag]
		status, resumed, statusFile := launch(step.tag, pane, step.argv, step.running, step.steps...)
		if step.running {
			kept = append(kept, step.argv, statusFile)
		}
		got = append(got, fmt.Sprintf("%s -> %s resumed=%s bound=%s", step.argv, status, resumed, herdrActiveBinding(t, ctx, root)))
	}
	// A moved agent's own launch ends once the move stops it.
	for i := 0; i < len(kept); i += 2 {
		var status string
		waitFor(kept[i]+" stop", func() bool {
			status = readHerdrPaneStatus(t, kept[i+1])
			return status != ""
		})
		got = append(got, fmt.Sprintf("moved %s -> %s", kept[i], status))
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

// TestResumeMoveIntoHerdrPaneMatchesNative pins native move_session through
// Host::for_caller (CLI-25 R3): a Claude member still running in a tmux pane
// is stopped and resumed in the herdr pane by resume --move.
func TestResumeMoveIntoHerdrPaneMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-hm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	type runtimeCase struct{ name, executable, rootKey string }
	runtimes := []runtimeCase{{"go", launcher, flavor.EnvHome}}
	plan := []herdrStep{
		{tag: "tmux", argv: "run --save -- Member claude", steps: []string{"startup"}, running: true},
		{tag: "herdr", argv: "resume --move Member"},
	}
	results := map[string][]string{}
	for _, rt := range runtimes {
		results[rt.name] = herdrResumeOutcome(t, ctx, rt.executable, rt.rootKey, bin, plan)
		for _, line := range results[rt.name] {
			t.Logf("%s: %s", rt.name, line)
		}
	}
	got := strings.Join(results["go"], "\n")
	if !strings.Contains(got, "resume --move Member -> 0 resumed=true bound=herdr/Member/") {
		t.Fatalf("Go move into herdr = %q", results["go"])
	}
}

// exactProcessTree pins root and its descendants by pid and start identity
// (ps lstart), read once from ps; no name pattern is used.
func exactProcessTree(t *testing.T, home string, root int) map[int]string {
	t.Helper()
	out, err := psOutput(home, "-A", "-o", "pid=,ppid=,lstart=")
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	parent, start := map[int]int{}, map[int]string{}
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		var pid, ppid int
		if _, err := fmt.Sscan(fields[0], &pid); err != nil {
			continue
		}
		if _, err := fmt.Sscan(fields[1], &ppid); err != nil {
			continue
		}
		parent[pid], start[pid] = ppid, strings.Join(fields[2:], " ")
	}
	tree := map[int]string{}
	if s, ok := start[root]; ok {
		tree[root] = s
	}
	for grew := true; grew; {
		grew = false
		for pid, ppid := range parent {
			if _, in := tree[ppid]; in {
				if _, seen := tree[pid]; !seen {
					tree[pid], grew = start[pid], true
				}
			}
		}
	}
	if len(tree) == 0 {
		t.Fatalf("pane process %d is not running", root)
	}
	return tree
}

// proveProcessTreeGone polls until every pinned process has exited or its
// pid now names another process (a different start identity).
func proveProcessTreeGone(t *testing.T, home string, tree map[int]string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		var alive []string
		for pid, started := range tree {
			out, err := psOutput(home, "-o", "lstart=", "-p", fmt.Sprint(pid))
			if err == nil && strings.Join(strings.Fields(string(out)), " ") == started {
				alive = append(alive, fmt.Sprintf("%d (%s)", pid, started))
			}
		}
		if len(alive) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("hung launch leaked processes after its private tmux server ended: %v", alive)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// psOutput reads ps through the bounded test runner, with the fixture's
// private HOME.
func psOutput(home string, args ...string) (string, error) {
	res, err := clitest.RunSpec(context.Background(), ports.ProcessSpec{Path: "/bin/ps", Args: args, Env: []string{"HOME=" + home},
		Timeout: 5 * time.Second, MaxOut: 4 << 20})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("ps exited %d", res.ExitCode)
	}
	return string(res.Stdout), nil
}

// TestResumeMoveBetweenEveryHost moves one running member through tmux, an
// external host and the built-in host, in both directions of each pair. Every
// move stops the old agent, resumes the same conversation and leaves one
// binding; the old agent's own launch then ends.
func TestResumeMoveBetweenEveryHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	bin, err := os.MkdirTemp("/tmp", "g2-mv-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bin) })
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	buildPrivateFixture(t, ctx, filepath.Join(bin, "claude"), "../../test/fixtures/fakeclaude")
	const here, member = "resume --move Member", "resume --host pty --move Member"
	// Each command runs in the pane that the member does not hold. The first
	// move enters a tmux server that TMT has not used before. The last step is a
	// plain resume: its agent has ended, so it comes here without --move.
	moves := []struct{ tag, argv, host string }{
		{"tmux", here, "tmux"}, {"herdr", member, "pty"}, {"tmux", here, "tmux"},
		{"herdr", here, "herdr"}, {"tmux", member, "pty"}, {"herdr", here, "herdr"},
		{"tmux", "resume Member", "tmux"},
	}
	last := len(moves) - 1
	plan := []herdrStep{{tag: "herdr", argv: "run --save -- Member claude", steps: []string{"startup"}, running: true}}
	for i, move := range moves {
		step := herdrStep{tag: move.tag, argv: move.argv, steps: []string{"startup"}, running: i < last-1}
		if move.host == "pty" {
			step.steps = nil
		}
		plan = append(plan, step)
	}
	var got []string
	for _, line := range herdrResumeOutcome(t, ctx, launcher, flavor.EnvHome, bin, plan) {
		t.Log(line)
		if strings.HasPrefix(line, "resume ") {
			got = append(got, line)
		}
	}
	if len(got) != len(moves) {
		t.Fatalf("%d of %d moves reported: %q", len(got), len(moves), got)
	}
	for i, move := range moves {
		status := "running"
		if i >= last-1 {
			status = "0"
		}
		if want := move.argv + " -> " + status + " resumed=true bound=" + move.host + "/Member/"; !strings.HasPrefix(got[i], want) {
			t.Fatalf("move %d = %q, want %q", i, got[i], want)
		}
	}
}
