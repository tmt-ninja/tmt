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
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// run-harness.e2e.test.ts:416-562: 'run --save Preset <wrapper> --model opus
// --effort high' records the launch preset; the Claude start hook, which can
// race the foreground admission, reports the session with model sonnet. Native
// associate_remembered_preset (run_command/run.rs:941-952, :1331-1376) ties
// the preset to that session with its observed model, and an unnamed 'resume'
// in the same pane relaunches the wrapper with that session, model, effort
// and the recorded environment.
func TestBoundSeatPresetMatchesNative(t *testing.T) {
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
	results := map[string]boundSeatPreset{}
	for _, rt := range runtimes {
		results[rt.name] = boundSeatPresetOutcome(t, ctx, rt.executable, rt.rootKey, bin, claudeFake)
		t.Logf("%s: %+v", rt.name, results[rt.name])
	}
	got := results["go"]
	// run-harness.e2e.test.ts:483-490 and :552-561.
	want := `{"executable":"<wrapper>","model":"sonnet","effort":"high",` +
		`"env":{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE":"55","CLAUDE_MINI_PCT":"60"},"binding":"<binding>",` +
		`"owner_pid":"<owner_pid>","owner_start":"<owner_start>","harness":"claude","session":"` + fakeClaudeSession + `"}`
	if got.Run != "0" || got.Preset != want {
		t.Errorf("Go run=%s preset=%s\nwant preset=%s", got.Run, got.Preset, want)
	}
	if got.Resume != "0" || got.ResumeArgs != "--resume "+fakeClaudeSession+" --model sonnet --effort high" ||
		got.ResumeEnv != "pct=55 mini=60" {
		t.Errorf("Go resume=%s args=%q env=%q", got.Resume, got.ResumeArgs, got.ResumeEnv)
	}
	if native, ok := results["native"]; ok && native != got {
		t.Fatalf("bound-seat preset\nGo:     %+v\nnative: %+v", got, native)
	}
}

const fakeClaudeSession = "55555555-5555-4555-8555-555555555555"

type boundSeatPreset struct {
	Run, Preset, State, Resume, ResumeArgs, ResumeEnv string
}

// presetCoordinates matches the per-run values a launch preset records.
var presetCoordinates = regexp.MustCompile(`("(binding|owner_pid|owner_start)":)("[^"]*"|[0-9]+)`)

func boundSeatPresetOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, claudeFake string) boundSeatPreset {
	t.Helper()
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir := filepath.Join(world, "claude-fixture")
	fakes := filepath.Join(world, "fakes")
	for _, dir := range []string{claudeDir, fakes} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The wrapper records its arguments without the launch hooks' --settings
	// (run-harness userArgsWithLaunchHooks) and the two allowlisted
	// variables, then runs the fake Claude.
	calls := filepath.Join(world, "calls")
	wrapper := filepath.Join(fakes, "claude_mini")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n"+
		"skip=0; for arg do if [ $skip = 1 ]; then skip=0; elif [ \"$arg\" = --settings ]; then skip=1; "+
		"else printf '%s ' \"$arg\"; fi; done >> '"+calls+"'\n"+
		"printf '| pct=%s mini=%s\\n' \"$CLAUDE_AUTOCOMPACT_PCT_OVERRIDE\" \"$CLAUDE_MINI_PCT\" >> '"+calls+"'\n"+
		"exec '"+claudeFake+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable, "TMT_FAKE_CLAUDE_MODEL=sonnet", "TMT_FAKE_CLAUDE_WRAPPED=1",
		"CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"), "TMT_FAKE_CLAUDE="+claudeDir)
	panePath, err := providerblock.Guard(fakes + ":" + bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "preset-seat", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$3"; export PATH
/bin/stty -echo || exit
CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=55 CLAUDE_MINI_PCT=60 ANTHROPIC_API_KEY=fixture-secret \
"$1" run --save Preset "$4" --model opus --effort high 'private prompt' 2> "$2.run.err"
printf '%s\n' "$?" > "$2.run.tmp" && /bin/mv "$2.run.tmp" "$2.run"
until [ -e "$2.go" ]; do /bin/sleep 0.02; done
"$1" resume 2> "$2.resume.err"; printf '%s\n' "$?" > "$2.resume.tmp" && /bin/mv "$2.resume.tmp" "$2.resume"
IFS= read -r keep
`, "fixture", executable, steps, panePath, wrapper},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			runErr, _ := os.ReadFile(steps + ".run.err")
			resumeErr, _ := os.ReadFile(steps + ".resume.err")
			t.Logf("pane:\n%s\nrun stderr: %s\nresume stderr: %s", server.Run("capture-pane", "-p", "-t", pane.PaneID), runErr, resumeErr)
		}
	})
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
	status := func(path string) string {
		data, _ := os.ReadFile(path)
		return strings.TrimSpace(string(data))
	}
	ready := filepath.Join(claudeDir, "ready")
	// The start hook goes out as soon as Claude runs, as a real one does,
	// so it can race the foreground admission.
	poll("claude ready", exists(ready))
	// Which side won the race, and what the start hook answered, explain a
	// failed association.
	pre := presetSeatState(t, ctx, root)
	send("startup")
	poll("claude startup", exists(filepath.Join(claudeDir, "startup")))
	send("exit")
	poll("run exit", exists(steps+".run"))
	var outcome boundSeatPreset
	outcome.Run = status(steps + ".run")
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	var document sql.NullString
	_ = db.QueryRowContext(ctx, `SELECT m.value FROM identity_metadata m JOIN identities i ON i.id = m.identity_id
		WHERE i.canonical_name = 'preset' AND m.key = 'resume.launch'`).Scan(&document)
	// The binding and remembered session the preset associates with, as
	// run-harness.e2e.test.ts:507-531 dumps them on failure.
	var state, transition, observed, remembered, harness sql.NullString
	var owned bool
	_ = db.QueryRowContext(ctx, `SELECT b.runtime_state, b.last_transition, b.observed_provider_session_id,
		b.launch_owner_pid IS NOT NULL FROM bindings b JOIN identities i ON i.id = b.identity_id
		WHERE i.canonical_name = 'preset'`).Scan(&state, &transition, &observed, &owned)
	_ = db.QueryRowContext(ctx, `SELECT p.remembered_harness, p.provider_session_id FROM identity_session_preferences p
		JOIN identities i ON i.id = p.identity_id WHERE i.canonical_name = 'preset'`).Scan(&harness, &remembered)
	_ = db.Close()
	hook, _ := os.ReadFile(filepath.Join(claudeDir, "startup"))
	t.Logf("%s: before startup %s; start hook stdout %d bytes", filepath.Base(executable), pre, len(hook))
	outcome.State = "state=" + state.String + " last=" + transition.String + " observed=" + observed.String +
		" owner=" + map[bool]string{true: "set", false: "none"}[owned] + " remembered=" + harness.String + "/" + remembered.String
	outcome.Preset = document.String
	if document.Valid {
		// The stored document is native serde's compact JSON.
		outcome.Preset = strings.ReplaceAll(outcome.Preset, `"`+wrapper+`"`, `"<wrapper>"`)
		outcome.Preset = presetCoordinates.ReplaceAllString(outcome.Preset, `$1"<$2>"`)
	}
	if err := os.Remove(ready); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(steps+".go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	poll("resume ready", func() bool {
		_, err := os.Stat(ready)
		_, done := os.Stat(steps + ".resume")
		return err == nil || done == nil
	})
	if _, err := os.Stat(ready); err == nil {
		send("exit")
	}
	poll("resume exit", exists(steps+".resume"))
	outcome.Resume = status(steps + ".resume")
	recorded, _ := os.ReadFile(calls)
	lines := strings.Split(strings.TrimSpace(string(recorded)), "\n")
	if len(lines) == 2 {
		args, environment, _ := strings.Cut(lines[1], "| ")
		outcome.ResumeArgs, outcome.ResumeEnv = strings.TrimSpace(args), strings.TrimSpace(environment)
	} else {
		outcome.ResumeArgs = "calls=" + strings.Join(lines, " / ")
	}
	return outcome
}

// presetSeatState is the Preset binding's state, runtime and owner presence.
func presetSeatState(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state, plain sql.NullString
	var runtime, owner bool
	if err := db.QueryRowContext(ctx, `SELECT b.runtime_state, b.runtime_pid IS NOT NULL, b.launch_owner_pid IS NOT NULL,
		b.plain_program FROM bindings b JOIN identities i ON i.id = b.identity_id WHERE i.canonical_name = 'preset'`).
		Scan(&state, &runtime, &owner, &plain); err != nil {
		return "none"
	}
	return fmt.Sprintf("state=%s runtime=%t owner=%t plain=%s", state.String, runtime, owner, plain.String)
}
