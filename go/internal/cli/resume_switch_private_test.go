//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// GO1-15: native run.rs resume --driver in the identity's own pane. Worker
// runs Claude, then Codex (which retains the Claude record), then
// resume --driver claude restores the Claude record: both runtimes launch
// the Claude session with the handoff text as its initial message, make
// Claude the preferred driver and keep the Codex record. In the fresh case
// Worker only ran Codex, so Claude has no record and native select_command
// (resume.rs:261-271) relaunches bare Claude with the handoff.
func TestResumeDriverSwitchMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), privateFixtureTimeoutScale*120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
	claudeFake, codexFake := filepath.Join(bin, "claude"), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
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
	modes := []string{"restore", "alive", "fresh", "provider-file", "channel", "foreign"}
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{}
		for _, mode := range modes {
			option := tmux.AgentOption
			if rt.name == "native" {
				option = "@tmt.agent"
			}
			results[rt.name][mode] = resumeSwitchOutcome(t, ctx, rt.executable, rt.rootKey, option, bin, claudeFake, codexFake, mode)
			t.Logf("%s %s: %s", rt.name, mode, results[rt.name][mode])
		}
	}
	const presetWarning = "warning: <tmt>: no launch preset is associated with this session; using its registered driver command "
	if got := results["go"]["restore"]; got != "status=0 "+presetWarning+"resumed=claude handoff=true preferred=claude retained=codex options=--resume,--settings" {
		t.Fatalf("Go resume --driver claude = %s", got)
	}
	// move_session.rs:131-140: a same-pane switch refuses while the recorded
	// runtime is alive (check_process), whichever session it recorded.
	if got := results["go"]["alive"]; !strings.HasPrefix(got, "status=5 "+presetWarning) ||
		!strings.Contains(got, "The recorded agent is still attached to pane") || !strings.Contains(got, "resume --move -- Worker") ||
		!strings.HasSuffix(got, " resumed=none handoff=false preferred=codex retained=claude") {
		t.Fatalf("Go resume --driver over a live runtime = %s", got)
	}
	// resume.rs:261-271: no remembered Claude record relaunches bare Claude,
	// with no preset warning, the handoff, and Claude preferred.
	if got := results["go"]["provider-file"]; !strings.HasPrefix(got, "status=0 resumed=none handoff=true preferred=claude retained=codex options=--settings handoffText=Continue identity Worker (UUID <id>).") {
		t.Fatalf("Go unrecorded resume --driver with provider file = %s", got)
	}
	if got := results["go"]["fresh"]; got != "status=0 resumed=none handoff=true preferred=claude retained=codex options=--settings" {
		t.Fatalf("Go fresh resume --driver claude = %s", got)
	}
	// run.rs:400-406: the restored Claude record remembers a channel, so the
	// flagless switch preflights it; the fake refuses --version, and the
	// failure suggests the same switch without the channel. Nothing launches
	// and the rows stay as Codex left them.
	if got := results["go"]["channel"]; !strings.HasPrefix(got, "status=1 "+presetWarning+"error: ") ||
		!strings.Contains(got, "hint: Retry without the channel: <tmt> resume --driver claude --no-channel -- Worker resumed=none") ||
		!strings.HasSuffix(got, " handoff=false preferred=codex retained=claude") {
		t.Fatalf("Go resume --driver over a remembered channel = %s", got)
	}
	if native, ok := results["native"]; ok {
		for _, mode := range modes {
			if native[mode] != results["go"][mode] {
				t.Fatalf("resume --driver %s\nGo:     %s\nnative: %s", mode, results["go"][mode], native[mode])
			}
		}
	}
}

// mode "alive" points the binding's recorded runtime at the pane's own live
// shell before the switch, so the old agent looks still attached; "fresh"
// skips the first Claude run; "channel" makes the retained Claude record
// remember a channel and enables experimental.channel through the runtime's
// own config command in its private root. "foreign" leaves the pane alive but
// points its marker at another identity: native's same-pane switch returns
// from move_binding without moving and binds through bind_existing_identity,
// whose reconcile_before_bind probes the prior binding first (CLI-29b2), so
// the row is pinned by the native arm.
func resumeSwitchOutcome(t *testing.T, ctx context.Context, executable, rootKey, option, bin, claudeFake, codexFake, mode string) string {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir, codexDir := filepath.Join(world, "claude-fixture"), filepath.Join(world, "codex-fixture")
	codexHome := filepath.Join(world, "codex-home")
	for _, dir := range []string{claudeDir, codexDir, codexHome} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	installPrivateCodexStop(t, codexHome, executable)
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"), "TMT_FAKE_CLAUDE="+claudeDir,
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
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "resume-switch", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$5"; export PATH
# Every provider lookup must find a fake, never a real CLI.
[ "$(command -v claude)" = "$2" ] && [ "$(command -v codex)" = "$3" ] || { printf '97\n' > "$4.final"; exit 97; }
/bin/stty -echo || exit
steps="$4"
# Inside a function $1.. are its own arguments; the step prefix is a variable.
settle() {
	printf '0\n' > "$steps.settled.tmp" && /bin/mv "$steps.settled.tmp" "$steps.settled"
	IFS= read -r keep
	exit
}
gate() {
	until [ -e "$steps.go-$1" ]; do
		[ ! -e "$steps.abort" ] || settle
		/bin/sleep 0.02
	done
}
save=--save
if [ "$6" != fresh ] && [ "$6" != provider-file ]; then
	"$1" run --save Worker "$2"; printf '%s\n' "$?" > "$4.claude.tmp" && /bin/mv "$4.claude.tmp" "$4.claude"
	save=
fi
gate codex
"$1" run $save Worker "$3"; printf '%s\n' "$?" > "$4.codex.tmp" && /bin/mv "$4.codex.tmp" "$4.codex"
gate switch
"$1" resume --driver claude -- Worker 2> "$4.err"; printf '%s\n' "$?" > "$4.final.tmp" && /bin/mv "$4.final.tmp" "$4.final"
settle
`, "fixture", executable, claudeFake, codexFake, steps, panePath, mode},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
			ps := exec.Command("/bin/ps", "-ax", "-o", "pid,ppid,stat,args")
			ps.Env = clitest.RequireEnvironment(t, env)
			out, _ := clitest.Output(ps)
			for line := range strings.Lines(string(out)) {
				if strings.Contains(line, world) || strings.Contains(line, bin) {
					t.Log(strings.TrimSpace(line))
				}
			}
		}
	})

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
	// A failed assertion can leave the pane waiting for input or for a
	// gate that will never open. Stop the current fake and let the shell
	// acknowledge its foreground launcher's return without starting another.
	stop := "exit"
	defer waitPrivateLaunchSettled(t, steps+".settled", root)
	defer func() {
		if !exists(steps + ".final")() {
			if err := os.WriteFile(steps+".abort", nil, 0o600); err != nil {
				t.Error(err)
			}
			if stop != "" {
				send(stop)
			}
		}
	}()
	release := func(name string) {
		if err := os.WriteFile(steps+".go-"+name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The fake can report ready as soon as it starts. Worker is reused
	// across launches, so require admission of this child and its owner
	// before asking for the one SessionStart.
	runSession := func(driver, dir, ready, start, session string) {
		t.Helper()
		path := filepath.Join(dir, ready)
		poll(driver+" ready", exists(path))
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var child, owner int
		if _, err := fmt.Sscan(string(data), &child, &owner); err != nil || child <= 0 || owner <= 0 {
			t.Fatalf("%s readiness %q: %v", driver, data, err)
		}
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		const worker = ` FROM identities i JOIN bindings b ON b.identity_id = i.id
			JOIN launch_observations l ON l.binding_id = b.id AND l.owner_pid = b.launch_owner_pid
				AND l.owner_start = b.launch_owner_start_identity
			LEFT JOIN identity_session_preferences p ON p.identity_id = i.id
			WHERE i.canonical_name = 'worker' AND b.runtime_state = 'running'
				AND b.runtime_pid = ?1 AND b.launch_owner_pid = ?2 AND l.driver = ?3`
		// Native leaves a live launch at intent until learning the key
		// (admission.rs). The running process pair proves admission.
		poll(driver+" admitted", func() bool {
			var admitted bool
			err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1"+worker+
				" AND l.status IN ('intent','admitted') AND b.observed_provider_session_id IS NULL)", child, owner, driver).Scan(&admitted)
			if err != nil && ctx.Err() == nil {
				t.Fatal(err)
			}
			return admitted
		})
		send(start)
		poll(driver+" callback returned", exists(filepath.Join(dir, start)))
		// A fail-open callback can still publish the marker. Check its
		// durable effect before allowing the provider to exit.
		var observed, remembered, harness, step, reason sql.NullString
		err = db.QueryRowContext(ctx, `SELECT b.observed_provider_session_id, p.provider_session_id,
			p.remembered_harness, l.step, l.reason`+worker, child, owner, driver).
			Scan(&observed, &remembered, &harness, &step, &reason)
		if err != nil || observed.String != session || remembered.String != session || harness.String != driver {
			t.Fatalf("%s SessionStart: observed %q, remembered %q/%q, diagnostic %q/%q, err %v",
				driver, observed.String, harness.String, remembered.String, step.String, reason.String, err)
		}
		send(stop)
		stop = ""
		path = steps + "." + driver
		poll(driver+" run exit", exists(path))
		if status, err := os.ReadFile(path); err != nil || string(status) != "0\n" {
			t.Fatalf("%s run exit %q: %v", driver, status, err)
		}
		if !rememberedDriverSession(t, ctx, root, driver) {
			t.Fatalf("%s session lost on launcher exit", driver)
		}
	}
	// Claude first: admitted, started, exited, its session remembered.
	if mode != "fresh" && mode != "provider-file" {
		runSession("claude", claudeDir, "ready", "startup", "55555555-5555-4555-8555-555555555555")
		for _, name := range []string{"ready", "argv", "startup"} {
			if err := os.Remove(filepath.Join(claudeDir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Codex next, which retains the Claude record.
	stop = "quit"
	release("codex")
	runSession("codex", codexDir, "provider-ready", "start", "60000000-0000-4000-8000-000000000001")
	if update := map[string]string{
		"alive":   `UPDATE bindings SET runtime_pid = pane_pid, runtime_start_identity = pane_incarnation`,
		"channel": `UPDATE identity_resume_records SET channel = 1 WHERE harness = 'claude'`,
	}[mode]; update != "" {
		db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		if result, err := db.ExecContext(ctx, update); err != nil {
			t.Fatal(err)
		} else if changed, _ := result.RowsAffected(); changed != 1 {
			t.Fatalf("%s fixture changed %d rows", mode, changed)
		}
		_ = db.Close()
	}
	if mode == "foreign" {
		marker := strings.TrimSpace(server.Run("show-options", "-q", "-p", "-t", pane.PaneID, "-v", option))
		workerID := switchWorkerID(t, ctx, root)
		if workerID == "" || !strings.Contains(marker, workerID) {
			t.Fatalf("pane marker %q does not name Worker %s", marker, workerID)
		}
		server.Run("set-option", "-p", "-t", pane.PaneID, option,
			strings.ReplaceAll(marker, workerID, "77777777-7777-4777-8777-777777777777"))
	}
	if mode == "channel" {
		cmd := exec.CommandContext(ctx, executable, "config", "set", "--global", "experimental.channel", "true")
		cmd.Env = clitest.RequireEnvironment(t, env)
		if out, err := clitest.Output(cmd); err != nil {
			t.Fatalf("enable experimental.channel: %v %s", err, out)
		}
	}
	// The switch back to Claude.
	if mode == "provider-file" {
		installResumeProviderDecoy(t, root.Dir, world)
	}
	stop = "exit"
	release("switch")
	poll("switch ready or exit", func() bool {
		return exists(filepath.Join(claudeDir, "ready"))() || exists(steps+".final")()
	})
	argv, _ := os.ReadFile(filepath.Join(claudeDir, "argv"))
	if exists(filepath.Join(claudeDir, "ready"))() {
		send(stop)
		stop = ""
	}
	poll("resume exit", exists(steps+".final"))
	status, _ := os.ReadFile(steps + ".final")
	args := strings.Split(string(argv), "\x00")
	resumed := "none"
	for i, arg := range args {
		if arg == "--resume" && i+1 < len(args) && args[i+1] == "55555555-5555-4555-8555-555555555555" {
			resumed = "claude"
		}
	}
	handoff := len(args) >= 2 && args[len(args)-2] == "--" && strings.HasPrefix(args[len(args)-1], "Continue identity Worker (UUID ")
	// The launch options before the handoff (their values carry private
	// paths, launch ids and native's own JSON layout).
	var words string
	if handoff {
		var options []string
		for _, arg := range args[:len(args)-2] {
			if strings.HasPrefix(arg, "--") {
				options = append(options, arg)
			}
		}
		words = " options=" + strings.Join(options, ",")
	}
	if mode == "provider-file" {
		assertResumeProviderFileApplied(t, world, claudeDir, args)
		if handoff {
			words += " handoffText=" + strings.ReplaceAll(args[len(args)-1], switchWorkerID(t, ctx, root), "<id>")
		}
	}
	preferred, retained := resumeDriverRows(t, ctx, root)
	var refusal string
	{
		stderr, _ := os.ReadFile(steps + ".err")
		for line := range strings.Lines(string(stderr)) {
			if !strings.Contains(line, "pane borders are off") {
				refusal += line
			}
		}
		refusal = strings.ReplaceAll(strings.TrimSpace(refusal), filepath.Base(executable)+" ", "<tmt> ")
		refusal = strings.ReplaceAll(refusal, filepath.Base(executable)+":", "<tmt>:")
		refusal = strings.ReplaceAll(refusal, "\n", " ")
		if refusal != "" {
			refusal += " "
		}
	}
	return "status=" + strings.TrimSpace(string(status)) + " " + refusal + "resumed=" + resumed + " handoff=" + map[bool]string{true: "true", false: "false"}[handoff] +
		" preferred=" + preferred + " retained=" + retained + words
}

// rememberedDriverSession reports a remembered session for driver, the
// current record or a retained one.
func rememberedDriverSession(t *testing.T, ctx context.Context, root home.Root, driver string) bool {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM identity_session_preferences WHERE remembered_harness = ?1 AND provider_session_id IS NOT NULL) +
		(SELECT COUNT(*) FROM identity_resume_records WHERE harness = ?1)`, driver).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count > 0
}

// resumeDriverRows reads the preferred driver and the retained records.
func resumeDriverRows(t *testing.T, ctx context.Context, root home.Root) (string, string) {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var preferred sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT preferred_harness FROM identity_session_preferences").Scan(&preferred); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, "SELECT harness FROM identity_resume_records ORDER BY harness")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var retained []string
	for rows.Next() {
		var harness string
		if err := rows.Scan(&harness); err != nil {
			t.Fatal(err)
		}
		retained = append(retained, harness)
	}
	return preferred.String, strings.Join(retained, ",")
}

// switchWorkerID reads Worker's identity id.
func switchWorkerID(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var id string
	if err := db.QueryRowContext(ctx, "SELECT id FROM identities WHERE canonical_name = 'worker'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
