//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"errors"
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

// GO1-17: native run.rs resume channel policy for Claude and Codex. A saved
// Claude channel makes a flagless resume require it, so its failed preflight
// refuses with the --no-channel suggestion (channel_preflight_failure); an
// explicit --no-channel resumes a saved Codex channel plainly and records the
// choice at admission (remember_channel, admission.rs:295). Go and native
// report the same status, stderr and recorded choice.
func TestResumeChannelPolicyMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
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
	results := map[string]map[string]string{}
	for _, rt := range runtimes {
		results[rt.name] = map[string]string{
			"claude":              resumeChannelOutcome(t, ctx, rt.executable, rt.rootKey, bin, claudeFake, "", ""),
			"codex":               resumeChannelOutcome(t, ctx, rt.executable, rt.rootKey, bin, codexFake, "--no-channel", ""),
			"codex exited":        resumeChannelOutcome(t, ctx, rt.executable, rt.rootKey, bin, codexFake, "--no-channel", "1"),
			"claude unassociated": resumeChannelOutcome(t, ctx, rt.executable, rt.rootKey, bin, claudeFake, "--no-channel", "forget"),
		}
		t.Logf("%s: %v", rt.name, results[rt.name])
	}
	if got := results["go"]["claude"]; !strings.HasPrefix(got, "status=1 ") ||
		!strings.Contains(got, "resume without it: <tmt> resume --no-channel -- Worker") || !strings.Contains(got, " channel=1 presets=") {
		t.Fatalf("Go flagless resume of a saved Claude channel = %s", got)
	}
	if got := results["go"]["codex"]; !strings.HasPrefix(got, "status=0 ") || !strings.Contains(got, " channel=0 presets=") {
		t.Fatalf("Go --no-channel resume of a saved Codex channel = %s", got)
	}
	// GO1-17b: a resumed provider that exits before admission still records
	// the explicit choice (native admission.rs:173 and :295).
	if got := results["go"]["codex exited"]; !strings.HasPrefix(got, "status=0 ") || !strings.Contains(got, " channel=0 presets=") {
		t.Fatalf("Go --no-channel resume whose provider exits at once = %s", got)
	}
	// GO1-15 step 3: a resumed session with no launch preset launches the
	// registered driver command with native's run.rs:312-319 warning.
	if got := results["go"]["claude unassociated"]; !strings.HasPrefix(got, "status=0 warning: "+flavor.Binary+": no launch preset is associated with this session; using its registered driver command channel=0 presets=") {
		t.Fatalf("Go resume of a Claude session without its launch preset = %s", got)
	}
	// GO1-15 step 3a: native LaunchPreset::capture records the launcher as
	// typed (a bare word resolving to the fake), then associate ties it to the
	// learned session in the starting commit.
	for provider, got := range results["go"] {
		driver := strings.Fields(provider)[0]
		if !strings.Contains(got, `presets=resume.launch={"executable":"`+driver+`","model":null,"effort":null,"env":{},`+
			`"binding":"<binding>","owner_pid":<pid>,"owner_start":"<start>","harness":"`+driver+`","session":"`) {
			t.Fatalf("Go %s launch preset = %s", provider, got)
		}
	}
	if native, ok := results["native"]; ok {
		for provider, got := range results["go"] {
			if native[provider] != got {
				t.Fatalf("%s resume channel policy\nGo:     %s\nnative: %s", provider, got, native[provider])
			}
		}
	}
}

// resumeChannelOutcome launches the fake once so its session is remembered,
// saves a channel choice and enables experimental.channel, then resumes with
// flags and returns the resume status, stderr and recorded choice.
//
// exitAtResume "1" makes the fake exit as soon as it is resumed, so the
// resumed launch ends before admission; "forget" first removes the launch
// preset with the runtime's own resume --forget-launch.
func resumeChannelOutcome(t *testing.T, ctx context.Context, executable, rootKey, bin, fake, flags, exitAtResume string) string {
	t.Helper()
	provider := filepath.Base(fake)
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	env := append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable)
	fixture := filepath.Join(world, "fixture")
	if err := os.Mkdir(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	switch provider {
	case "claude":
		env = append(env, "CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude-config"), "TMT_FAKE_CLAUDE="+fixture)
	case "codex":
		providerHome := filepath.Join(world, "codex-home")
		if err := os.Mkdir(providerHome, 0700); err != nil {
			t.Fatal(err)
		}
		installPrivateCodexStop(t, providerHome, executable)
		env = append(env, "CODEX_HOME="+providerHome, "TMT_GO_CODEX_HOOK_FIXTURE="+fixture)
	}
	gate, resumeExit, resumeErr := filepath.Join(world, "gate"), filepath.Join(world, "resume-exit"), filepath.Join(world, "resume.err")
	// The fake comes first; every real provider later on PATH hits the blocker.
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "resume-channel", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$8"; export PATH
# The resume looks the provider up on PATH: it must be the fake, never a real one.
[ "$(command -v "$9")" = "$2" ] || { printf '97\n' > "$3"; exit 97; }
/bin/stty -echo || exit
# The launcher is typed as a bare word; the preset must record that word.
"$1" run --save Worker "$9"
printf '%s\n' "$?" > "$3.tmp" && /bin/mv "$3.tmp" "$3"
until [ -e "$4" ]; do /bin/sleep 0.02; done
[ "${10}" = 1 ] && { TMT_GO_CODEX_EXIT_ON_RESUME=1; export TMT_GO_CODEX_EXIT_ON_RESUME; }
"$1" resume $7 -- Worker 2> "$6"
printf '%s\n' "$?" > "$5.tmp" && /bin/mv "$5.tmp" "$5"
printf '0\n' > "$5.settled.tmp" && /bin/mv "$5.settled.tmp" "$5.settled"
IFS= read -r keep
`, "fixture", executable, fake, filepath.Join(world, "run-exit"), gate, resumeExit, resumeErr, flags, panePath, provider,
			exitAtResume},
			Env: clitest.RequireEnvironment(t, env)}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	// Registered after TempDir, so it runs before the private root is removed.
	// The resume may be refused by design; its launcher has finished either way.
	t.Cleanup(func() { waitPrivateLaunchSettled(t, resumeExit+".settled", root) })
	wait := func(path string) []byte {
		t.Helper()
		for {
			if data, err := os.ReadFile(path); err == nil {
				return data
			}
			select {
			case <-ctx.Done():
				stderr, _ := os.ReadFile(resumeErr)
				t.Fatalf("%s resume channel fixture %s: %v; resume stderr %q", provider, filepath.Base(path), ctx.Err(), stderr)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	send := func(text string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", text)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	ready := map[string]string{"claude": "ready", "codex": "provider-ready"}[provider]
	wait(filepath.Join(fixture, ready))
	if provider == "claude" {
		for !claudeWorkerRunning(t, ctx, root) {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
		send("startup")
		wait(filepath.Join(fixture, "startup"))
		send("exit")
	} else {
		// Like the Claude case: start only once the foreground is admitted, so
		// the session is learned by an admitted launch, never lost with a
		// provider that quits before its admission.
		for !resumedWorkerRunning(t, ctx, root) {
			select {
			case <-ctx.Done():
				t.Fatalf("%s first run was not admitted: %v", provider, ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
		send("start")
		wait(filepath.Join(fixture, "start"))
		send("quit")
	}
	if status := strings.TrimSpace(string(wait(filepath.Join(world, "run-exit")))); status != "0" {
		t.Fatalf("%s first run exit %s", provider, status)
	}
	// The first run's session is remembered by its hook flush, which can
	// commit after the provider exits; resume only once it is stored.
	for !rememberedResumeSession(t, ctx, root) {
		select {
		case <-ctx.Done():
			var files []string
			entries, _ := os.ReadDir(fixture)
			for _, entry := range entries {
				data, _ := os.ReadFile(filepath.Join(fixture, entry.Name()))
				files = append(files, fmt.Sprintf("%s=%q", entry.Name(), data))
			}
			t.Fatalf("%s %s first run remembered no session: %v; worker running=%t; fixture %v", filepath.Base(executable), provider,
				ctx.Err(), resumedWorkerRunning(t, context.Background(), root), files)
		case <-time.After(25 * time.Millisecond):
		}
	}
	presets := launchPresetRows(t, ctx, root)
	prepareSavedResumeChannel(t, ctx, root, env, executable)
	if exitAtResume == "forget" {
		cmd := exec.CommandContext(ctx, executable, "resume", "--forget-launch", "Worker")
		cmd.Env = clitest.RequireEnvironment(t, env)
		if out, err := clitest.Output(cmd); err != nil {
			t.Fatalf("forget the launch preset: %v %s", err, out)
		}
	}
	if err := os.Remove(filepath.Join(fixture, ready)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if flags != "" && exitAtResume != "1" {
		// The plain resumed provider starts; once its foreground is admitted
		// (where an explicit choice is recorded), end it like the first run.
		wait(filepath.Join(fixture, ready))
		for !resumedWorkerRunning(t, ctx, root) {
			select {
			case <-ctx.Done():
				t.Fatalf("%s resumed provider was not admitted: %v", provider, ctx.Err())
			case <-time.After(25 * time.Millisecond):
			}
		}
		if provider == "claude" {
			send("exit")
		} else {
			send("quit")
		}
	}
	status := strings.TrimSpace(string(wait(resumeExit)))
	stderr, _ := os.ReadFile(resumeErr)
	var lines []string
	for line := range strings.Lines(string(stderr)) {
		// The border hint names the private tmux socket of each run.
		if !strings.Contains(line, "pane borders are off") {
			lines = append(lines, line)
		}
	}
	text := strings.ReplaceAll(strings.Join(lines, ""), filepath.Base(executable)+" ", "<tmt> ")
	return "status=" + status + " " + strings.TrimSpace(text) + " channel=" + savedPiChannel(t, ctx, root) + " presets=" + presets
}

// launchPresetRows waits for the first run's launch preset to be associated
// with its learned session (native associates right after the starting
// commit) and returns the resume.* metadata rows with the launch's binding
// and owner elided.
func launchPresetRows(t *testing.T, ctx context.Context, root home.Root) string {
	t.Helper()
	ids := regexp.MustCompile(`"binding":"[0-9a-f-]{36}","owner_pid":[0-9]+,"owner_start":"[^"]*"`)
	for {
		db, err := sql.Open("sqlite", piSnapshotDSN(root))
		if err != nil {
			t.Fatal(err)
		}
		rows, err := db.QueryContext(ctx, "SELECT key, value FROM identity_metadata WHERE key GLOB 'resume.*' ORDER BY key")
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for rows.Next() {
			var key, value string
			if err := rows.Scan(&key, &value); err != nil {
				t.Fatal(err)
			}
			found = append(found, key+"="+ids.ReplaceAllString(value, `"binding":"<binding>","owner_pid":<pid>,"owner_start":"<start>"`))
		}
		_ = rows.Close()
		_ = db.Close()
		text := strings.Join(found, ";")
		if strings.Contains(text, `"harness":"`) {
			return text
		}
		select {
		case <-ctx.Done():
			t.Fatalf("launch preset never associated: %q", text)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// prepareSavedResumeChannel remembers a channel for the preferred driver and
// enables experimental.channel through the runtime's own config command.
func prepareSavedResumeChannel(t *testing.T, ctx context.Context, root home.Root, env []string, executable string) {
	t.Helper()
	setSavedChannel(t, ctx, root, "1")
	cmd := exec.CommandContext(ctx, executable, "config", "set", "--global", "experimental.channel", "true")
	cmd.Env = env
	if out, err := clitest.Output(cmd); err != nil {
		t.Fatalf("enable experimental.channel: %v %s", err, out)
	}
}

// resumedWorkerRunning reports the resumed foreground's admission: the
// Worker binding is running again after the first run ended.
func resumedWorkerRunning(t *testing.T, ctx context.Context, root home.Root) bool {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state sql.NullString
	err = db.QueryRowContext(ctx, `SELECT bindings.runtime_state FROM bindings
		JOIN identities ON identities.id = bindings.identity_id WHERE identities.canonical_name = 'worker'`).Scan(&state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return state.Valid && state.String == "running"
}

// rememberedResumeSession reports a remembered provider session for the
// preferred driver, which a flagless resume selects.
func rememberedResumeSession(t *testing.T, ctx context.Context, root home.Root) bool {
	t.Helper()
	db, err := sql.Open("sqlite", piSnapshotDSN(root))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var session sql.NullString
	err = db.QueryRowContext(ctx, `SELECT provider_session_id FROM identity_session_preferences
		WHERE remembered_harness IS NOT NULL AND remembered_harness = preferred_harness`).Scan(&session)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return session.Valid && session.String != ""
}
