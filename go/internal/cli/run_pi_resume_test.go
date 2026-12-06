//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// GO2-21: native PiRuntime::resume and PiLifecycle::resume_settings. After a
// managed Pi launch reports its model and exits, `resume` relaunches Pi with
// `--session <id>` and the concrete model only; a placeholder model is
// omitted. Go and native pass the resumed Pi the same arguments. Without the
// transcript Pi keeps for that session (drivers/pi.rs session_presence), both
// refuse the resume before launching anything (resume.rs unrecoverable).
func TestPiResumeProjectsTheConcreteModelLikeNative(t *testing.T) {
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")
	fakePi := filepath.Join(world, "bin", "pi")
	if err := os.Mkdir(filepath.Dir(fakePi), 0700); err != nil {
		t.Fatal(err)
	}
	buildPrivateFixture(t, ctx, fakePi, "../../test/fixtures/fakepi")
	type runtimeCase struct{ name, executable, rootKey, scope string }
	runtimes := []runtimeCase{{"go", goBinary, flavor.EnvHome, hookLaunchEnv}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, runtimeCase{"native", native, "TMT_HOME", "TMT_LAUNCH_OBSERVATION"})
	}
	argv := map[string]map[string]string{}
	for _, rt := range runtimes {
		argv[rt.name] = map[string]string{}
		for _, model := range []string{"fixture/model", "auto", "missing", "channel-saved", "no-channel", "stale"} {
			argv[rt.name][model] = resumedPiArgs(t, ctx, world, rt.name, rt.executable, rt.rootKey, rt.scope, fakePi, model)
			t.Logf("%s %s resume argv: %s", rt.name, model, argv[rt.name][model])
		}
	}
	if got := argv["go"]["fixture/model"]; !strings.Contains(got, `"--session","11111111-1111-4111-8111-111111111111"`) ||
		!strings.Contains(got, `"--model","fixture/model"`) {
		t.Fatalf("Go resume argv with a concrete model = %s", got)
	}
	if got := argv["go"]["auto"]; !strings.Contains(got, `"--session"`) || strings.Contains(got, "--model") {
		t.Fatalf("Go resume argv with a placeholder model = %s", got)
	}
	if got := argv["go"]["missing"]; !strings.HasPrefix(got, "refused 1: ") || !strings.Contains(got, "session is gone or expired") {
		t.Fatalf("Go resume without a transcript = %s", got)
	}
	// Native run.rs remember_channel: a flagless resume never writes the choice.
	if got := argv["go"]["fixture/model"]; !strings.HasSuffix(got, " channel=NULL") {
		t.Fatalf("Go flagless resume wrote the channel choice: %s", got)
	}
	// Native resume_mode requires the remembered channel; its failed preflight
	// suggests resuming without it (channel_preflight_failure).
	if got := argv["go"]["channel-saved"]; !strings.HasPrefix(got, "refused 1: ") ||
		!strings.Contains(got, "resume without it: "+flavor.Binary+" resume --no-channel -- Member") {
		t.Fatalf("Go flagless resume of a saved channel = %s", got)
	}
	// An explicit --no-channel overrides it and records the choice.
	if got := argv["go"]["no-channel"]; strings.Contains(got, "channel-v1.mjs") || !strings.HasSuffix(got, " channel=0") {
		t.Fatalf("Go explicit --no-channel resume = %s", got)
	}
	// A stale running row whose recorded Pi is gone resumes like a settled
	// one: native can_admit proves the process gone (run_command/run.rs
	// :548-566) and admit_foreground fences only the exact row.
	argvOnly := func(got string) string { argvPart, _, _ := strings.Cut(got, " channel="); return argvPart }
	if got, want := argvOnly(argv["go"]["stale"]), argvOnly(argv["go"]["fixture/model"]); got != want {
		t.Fatalf("Go resume over a stale running row = %s, want %s", got, want)
	}
	if native, ok := argv["native"]; ok {
		for model, got := range argv["go"] {
			if native[model] != got {
				t.Fatalf("%s resume argv\nGo:     %s\nnative: %s", model, got, native[model])
			}
		}
	}
}

// resumedPiArgs runs one managed launch that reports model, lets it exit,
// resumes the member in the same pane and returns the resumed Pi's argv with
// private paths normalized, then the recorded channel choice. For "missing"
// the first Pi keeps no transcript; "channel-saved" remembers a channel and
// resumes flagless; "no-channel" remembers one and resumes with --no-channel.
// A refused resume returns its status and stderr.
func resumedPiArgs(t *testing.T, ctx context.Context, world, name, executable, rootKey, scope, fakePi, model string) string {
	t.Helper()
	private := filepath.Join(world, name+"-resume-"+strings.ReplaceAll(model, "/", "-"))
	first, second := filepath.Join(private, "first"), filepath.Join(private, "second")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	root := storagetest.Seed(t, filepath.Join(private, "state"))
	server := tmuxtest.Start(t)
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "config"), rootKey+"="+root.Dir,
		"PATH="+filepath.Dir(fakePi)+":"+clitest.ToolPath)
	var exports string
	for _, assignment := range []string{"PI_CODING_AGENT_DIR=" + filepath.Join(private, "pi-home"),
		"TMT_PI_FIXTURE_DIR=" + first, "TMT_PI_FIXTURE_SCOPE=" + scope, "TMT_EXECUTABLE=" + executable,
		"TMT_PI_FIXTURE_MODEL=" + model} {
		if model != "auto" {
			assignment = strings.Replace(assignment, "TMT_PI_FIXTURE_MODEL="+model, "TMT_PI_FIXTURE_MODEL=fixture/model", 1)
		}
		exports += "export " + core.CommandWord(assignment) + "; "
	}
	if model != "missing" {
		exports += "export TMT_PI_FIXTURE_TRANSCRIPT=1; "
	}
	word := core.CommandWord
	// Resume finds Pi on PATH, as native does without a launch preset; the
	// pane must resolve it to the fake, never a real Pi (exit 97 otherwise).
	guard := `[ "$(command -v pi)" = ` + word(fakePi) + ` ] || { printf '97\n' > ` + word(filepath.Join(private, "run.status")) + `; exit 97; }; `
	flags := ""
	if model == "no-channel" {
		flags = " --no-channel"
	}
	gate := filepath.Join(private, "gate")
	script := guard + exports + word(executable) + " run --host tmux --no-channel --save -- Member " + word(fakePi) +
		" 2>" + word(filepath.Join(private, "run.err")) + `; printf '%s\n' "$?" > ` + word(filepath.Join(private, "run.status")) +
		"; until [ -e " + word(gate) + " ]; do sleep 0.02; done" +
		"; export TMT_PI_FIXTURE_DIR=" + word(second) + "; " + word(executable) + " resume" + flags + " -- Member >" + word(filepath.Join(private, "resume.out")) + " 2>" +
		word(filepath.Join(private, "resume.err")) + `; printf '%s\n' "$?" > ` + word(filepath.Join(private, "resume.status")) +
		"; IFS= read -r ignored"
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "/bin/sh -c "+word(script))...))
	t.Cleanup(func() {
		if t.Failed() {
			runErr, _ := os.ReadFile(filepath.Join(private, "run.err"))
			resumeErr, _ := os.ReadFile(filepath.Join(private, "resume.err"))
			var files []string
			for _, dir := range []string{first, second} {
				entries, _ := os.ReadDir(dir)
				for _, entry := range entries {
					files = append(files, filepath.Base(dir)+"/"+entry.Name())
				}
			}
			runStatus, _ := os.ReadFile(filepath.Join(private, "run.status"))
			resumeOut, _ := os.ReadFile(filepath.Join(private, "resume.out"))
			resumeStatus, _ := os.ReadFile(filepath.Join(private, "resume.status"))
			t.Logf("resume stdout: %q status: %q", resumeOut, resumeStatus)
			tty := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_tty}"))
			t.Logf("pane processes:\n%s", paneProcesses(ctx, tty))
			t.Logf("%s files %v run.status=%q\npane:\n%s\nrun stderr: %s\nresume stderr: %s", name, files, runStatus,
				server.Run("capture-pane", "-p", "-t", pane), runErr, resumeErr)
		}
	})
	exists := func(path string) func() bool {
		return func() bool { _, err := os.Stat(path); return err == nil }
	}
	trigger := func(dir, step string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, step), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	status := func(file string) func() bool {
		return func() bool {
			data, err := os.ReadFile(filepath.Join(private, file))
			if err == nil && len(data) != 0 && strings.TrimSpace(string(data)) != "0" {
				t.Fatalf("%s %s = %q", name, file, data)
			}
			return err == nil && strings.TrimSpace(string(data)) == "0"
		}
	}
	for _, dir := range []string{first, second} {
		waitForManagedPi(t, ctx, exists(filepath.Join(dir, "ready")))
		for _, step := range []string{"forged", "startup"} {
			trigger(dir, step)
			waitForManagedPi(t, ctx, exists(filepath.Join(dir, step+".done")))
		}
		waitForManagedPi(t, ctx, func() bool {
			id, ok := managedPiSession(t, ctx, root)
			return ok && id == "11111111-1111-4111-8111-111111111111"
		})
		trigger(dir, "stop")
		if dir == first {
			waitForManagedPi(t, ctx, status("run.status"))
			prepareSavedPiChannel(t, ctx, root, env, executable, model)
			if model == "stale" {
				markPiRowRunning(t, ctx, root)
			}
			trigger(private, "gate")
			if model == "missing" || model == "channel-saved" {
				waitForManagedPi(t, ctx, func() bool {
					data, err := os.ReadFile(filepath.Join(private, "resume.status"))
					return err == nil && len(data) != 0
				})
				code, _ := os.ReadFile(filepath.Join(private, "resume.status"))
				stderr, _ := os.ReadFile(filepath.Join(private, "resume.err"))
				if _, err := os.Stat(filepath.Join(second, "ready")); err == nil {
					t.Fatalf("%s %s resume launched Pi", name, model)
				}
				var lines []string
				for line := range strings.Lines(string(stderr)) {
					// The border hint names the private tmux socket of each run.
					if !strings.Contains(line, "pane borders are off") {
						lines = append(lines, line)
					}
				}
				return "refused " + strings.TrimSpace(string(code)) + ": " + strings.Join(lines, "")
			}
		} else {
			waitForManagedPi(t, ctx, status("resume.status"))
		}
	}
	data, err := os.ReadFile(filepath.Join(second, "ready"))
	if err != nil {
		t.Fatal(err)
	}
	var ready struct {
		Argv []string `json:"argv"`
	}
	if err := json.Unmarshal(data, &ready); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(ready.Argv)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(encoded), private, "<private>") + " channel=" + savedPiChannel(t, ctx, root)
}

// managedPiSession reads the Member binding's provider session while it runs.
func managedPiSession(t *testing.T, ctx context.Context, root home.Root) (string, bool) {
	t.Helper()
	pi := &independentPi{t: t, ctx: ctx, root: root}
	session := pi.session()
	if session.RuntimeState != "running" || session.ProviderSessionID == nil {
		return "", false
	}
	return *session.ProviderSessionID, true
}

// prepareSavedPiChannel sets the remembered channel choice in the private
// store between the first run and the resume, and enables
// experimental.channel through the runtime's own config command.
func prepareSavedPiChannel(t *testing.T, ctx context.Context, root home.Root, env []string, executable, scenario string) {
	t.Helper()
	saved := map[string]string{"fixture/model": "NULL", "channel-saved": "1", "no-channel": "1"}[scenario]
	if saved == "" {
		return
	}
	setSavedChannel(t, ctx, root, saved)
	if saved == "1" {
		cmd := exec.CommandContext(ctx, executable, "config", "set", "--global", "experimental.channel", "true")
		cmd.Env = env
		if out, err := clitest.Output(cmd); err != nil {
			t.Fatalf("enable experimental.channel: %v %s", err, out)
		}
	}
}

// savedPiChannel reads the recorded channel choice after the resume.
func savedPiChannel(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var channel sql.NullBool
	if err := db.QueryRowContext(ctx, "SELECT channel FROM identity_session_preferences").Scan(&channel); err != nil {
		t.Fatal(err)
	}
	switch {
	case !channel.Valid:
		return "NULL"
	case channel.Bool:
		return "1"
	}
	return "0"
}

// markPiRowRunning leaves the exited first Pi's row running, as a launch
// whose settle never ran: its recorded process is gone.
func markPiRowRunning(t *testing.T, ctx context.Context, root home.Root) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	result, err := db.ExecContext(ctx, "UPDATE bindings SET runtime_state='running' WHERE runtime_pid IS NOT NULL AND runtime_state<>'running'")
	if err != nil {
		t.Fatal(err)
	}
	if rows, _ := result.RowsAffected(); rows != 1 {
		t.Fatalf("stale running rows = %d", rows)
	}
}

// setSavedChannel writes the single remembered channel choice in a private
// store that no runtime is using.
func setSavedChannel(t *testing.T, ctx context.Context, root home.Root, saved string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if result, err := db.ExecContext(ctx, "UPDATE identity_session_preferences SET channel="+saved); err != nil {
		t.Fatal(err)
	} else if rows, _ := result.RowsAffected(); rows != 1 {
		t.Fatalf("saved channel rows = %d", rows)
	}
}
