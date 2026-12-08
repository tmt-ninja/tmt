package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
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

// TestLaunchedPromptSampleFactsMatchNative is a DIAGNOSTIC pair for the
// TypeScript row "samples <provider> before Stop" (usage-hooks.e2e.test.ts
// :306-436), which Go fails with "foreground counter advanced before Stop".
// It runs that row's sequence on each arm through the shared compiled
// fakes: a provider started by 'tmt run', a SessionStart and a
// UserPromptSubmit that both carry transcript_path, the transcript then
// appended, and one foreground sampler tick. After each step it logs what
// the arm has stored: the consumption_sources row (locator, sampled_at_ms,
// latest), the bucket totals and the listed resume facts.
//
// Native reads the consumption at the prompt of a launched session
// (provider_hook_command.rs commit_main_event_turn_with :2836-2884), so its
// later tick records an increment. What Go stores at each step is the thing
// under diagnosis, so the Go arm's stored facts are LOGGED and not pinned
// here; the head that ports the prompt-time reading pins them. Native's last
// step is pinned to the row's own expectation, and each arm's callbacks must
// succeed.
func TestLaunchedPromptSampleFactsMatchNative(t *testing.T) {
	const fixtures = "../../../rust/crates/tmt-adapters/src/runtime/fixtures"
	claudeRecords, err := os.ReadFile(filepath.Join(fixtures, "claude-usage-sequence.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	claudeLine, claudeRest, _ := strings.Cut(string(claudeRecords), "\n")
	codexLine, err := os.ReadFile(filepath.Join(fixtures, "codex-token-count.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 420*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	claudeFake, codexFake := filepath.Join(bin, "claude"), filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	buildPrivateFixture(t, ctx, codexFake, "../../test/fixtures/fakeprovider")
	tmuxtest.TraceWrapper(t, bin)
	// The row's own figures (usage-hooks.e2e.test.ts :38-56): the output
	// tokens of the whole transcript once the appended records are read.
	for _, provider := range []promptSampleProvider{
		{name: "claude", fake: claudeFake, line: claudeLine + "\n", appended: claudeRest, updatedOutput: 5609},
		{name: "codex", fake: codexFake, line: string(codexLine), appended: codexTenMoreOutputTokens(t, codexLine),
			updatedOutput: 6910978},
	} {
		t.Run(provider.name, func(t *testing.T) {
			facts := launchedPromptSampleFacts(t, ctx, launcher, flavor.EnvHome, bin, provider)
			for _, line := range facts.lines {
				t.Logf("Go %s: %s", provider.name, line)
			}
			native := os.Getenv("TMT_GO_PARITY_NATIVE")
			if !flavor.NativeCompatible || flavor.Trial || native == "" {
				return
			}
			nativeFacts := launchedPromptSampleFacts(t, ctx, native, "TMT_HOME", bin, provider)
			for _, line := range nativeFacts.lines {
				t.Logf("native %s: %s", provider.name, line)
			}
			if nativeFacts.finalOutput != provider.updatedOutput {
				t.Errorf("native %s: output tokens after the tick = %d, want %d (the appended transcript's total)",
					provider.name, nativeFacts.finalOutput, provider.updatedOutput)
			}
			// A reading is a stored consumption (latest), not a sample time or
			// a locator alone: Go's startup seed stores a locator without one.
			t.Logf("%s: output tokens after the tick: native %d, Go %d (want %d); a READING stored at the prompt (latest holds a consumption): native %t, Go %t",
				provider.name, nativeFacts.finalOutput, facts.finalOutput, provider.updatedOutput,
				nativeFacts.readingAtPrompt, facts.readingAtPrompt)
		})
	}
}

type promptSampleProvider struct {
	name, fake, line, appended string
	updatedOutput              int64
}

type promptSampleFacts struct {
	lines           []string
	readingAtPrompt bool
	finalOutput     int64
}

// codexTenMoreOutputTokens is the row's appended Codex record: the fixture's
// token count with ten more output tokens.
func codexTenMoreOutputTokens(t *testing.T, line []byte) string {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	var record map[string]any
	if err := decoder.Decode(&record); err != nil {
		t.Fatal(err)
	}
	payload, _ := record["payload"].(map[string]any)
	info, _ := payload["info"].(map[string]any)
	total, _ := info["total_token_usage"].(map[string]any)
	for _, key := range []string{"output_tokens", "total_tokens"} {
		number, _ := total[key].(json.Number)
		value, err := number.Int64()
		if err != nil {
			t.Fatalf("codex-token-count.jsonl has no %s: %v", key, err)
		}
		total[key] = json.Number(fmt.Sprint(value + 10))
	}
	out, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return string(out) + "\n"
}

// launchedPromptSampleFacts runs one arm: 'run --save Worker <provider>' in
// a private tmux pane, the two callbacks, the append and one tick, reading
// the arm's store after each.
func launchedPromptSampleFacts(t *testing.T, ctx context.Context, executable, rootKey, bin string, provider promptSampleProvider) promptSampleFacts {
	t.Helper()
	claude := provider.name == "claude"
	// Each fake's own first session.
	session := "60000000-0000-4000-8000-000000000001"
	if claude {
		session = "55555555-5555-4555-8555-555555555555"
	}
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	// payloads is where the fake reads "payload <name>" from and reports to.
	payloads, source := world, ""
	var providerEnv []string
	if claude {
		config := filepath.Join(world, "claude-config")
		payloads = filepath.Join(world, "claude-fixture")
		tree := filepath.Join(config, "projects", "-workspace")
		for _, dir := range []string{payloads, tree} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		source = filepath.Join(tree, session+".jsonl")
		// The row's installTurnEndHook: the owned Stop entry is the consent.
		hooks := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'%s' __hook claude","timeout":3}]}]}}`, executable)
		if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(hooks), 0o600); err != nil {
			t.Fatal(err)
		}
		providerEnv = []string{"CLAUDE_CONFIG_DIR=" + config, "TMT_FAKE_CLAUDE=" + payloads, "TMT_FAKE_CLAUDE_MODEL=model-a"}
	} else {
		providerHome := filepath.Join(world, "codex")
		tree := filepath.Join(providerHome, "sessions", "2026", "09", "29")
		if err := os.MkdirAll(tree, 0o700); err != nil {
			t.Fatal(err)
		}
		source = filepath.Join(tree, "rollout-"+session+".jsonl")
		installPrivateCodexStop(t, providerHome, executable)
		providerEnv = []string{"XDG_CONFIG_HOME=" + filepath.Join(world, "xdg"), "CODEX_HOME=" + providerHome,
			"TMT_GO_CODEX_HOOK_FIXTURE=" + world}
	}
	if err := os.WriteFile(source, []byte(provider.line), 0o600); err != nil {
		t.Fatal(err)
	}
	// The row's callbacks (:334-343): every member on both events.
	for name, event := range map[string]string{"start": "SessionStart", "prompt": "UserPromptSubmit"} {
		body, err := json.Marshal(map[string]any{"hook_event_name": event, "session_id": session, "turn_id": "turn-one",
			"source": "startup", "model": "model-a", "transcript_path": source})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(payloads, name+".json"), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	// TMT_SAMPLE_DEBUG is the row's own setting: the sampler names its
	// first ticks and their outcome on stderr.
	env := clitest.RequireEnvironment(t, append(append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir,
		flavor.EnvHome+"="+root.Dir, "PATH="+panePath, "TMT_EXECUTABLE="+executable, "TMT_SAMPLE_DEBUG=1"), providerEnv...))
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exitFile := filepath.Join(world, "run-exit")
	// As the launched usage pairs start them: Claude by name, Codex by path.
	args := `"$2" run --save Worker claude`
	if !claude {
		args = `"$2" run --save --no-channel Worker "$3"`
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: provider.name + "-sample", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$1"; export PATH
[ "$(command -v "$5")" = "$3" ] || { printf '97\n' > "$4"; exit 97; }
/bin/stty -echo || exit
` + args + ` 2> "$4.err"
printf '%s\n' "$?" > "$4.tmp" && /bin/mv "$4.tmp" "$4"
IFS= read -r keep
`, "fixture", panePath, executable, provider.fake, exitFile, provider.name}, Env: env}})
	if err != nil {
		t.Fatal(err)
	}
	arm := filepath.Base(executable)
	send := func(text string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", text)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	quit := "quit"
	if claude {
		quit = "exit"
	}
	t.Cleanup(func() {
		// The sampler's own account of its ticks, on the passing path too.
		stderr, _ := os.ReadFile(exitFile + ".err")
		t.Logf("%s %s: run stderr %q", arm, provider.name, stderr)
		if t.Failed() {
			t.Logf("%s %s pane: %s", arm, provider.name, server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		if _, err := os.Stat(exitFile); os.IsNotExist(err) {
			send(quit)
		}
		waitPrivateLaunchSettled(t, exitFile, root)
	})
	reported := func(name string) func() (bool, error) {
		return func() (bool, error) {
			_, err := os.Stat(filepath.Join(payloads, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		}
	}
	// callback sends one payload stage and returns what the fake reported
	// and about how long the hook took (the pane's typing and this poll's
	// step are in the figure, so it is an upper bound).
	callback := func(name string) (string, time.Duration) {
		t.Helper()
		started := time.Now()
		send("payload " + name)
		waitForPrivateFake(t, ctx, reported(name))
		elapsed := time.Since(started)
		out, err := os.ReadFile(filepath.Join(payloads, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(out), elapsed
	}
	var facts promptSampleFacts
	stored := func(step string) promptSampleStored {
		t.Helper()
		row := readPromptSampleStore(t, ctx, root)
		facts.lines = append(facts.lines, step+": "+row.text+" listed="+listedWorkerResume(t, ctx, executable, env, world))
		return row
	}
	if claude {
		waitForPrivateFake(t, ctx, reported("ready"))
		waitForPrivateFake(t, ctx, func() (bool, error) { return claudeWorkerRunning(t, ctx, root), nil })
	} else {
		waitForPrivateFake(t, ctx, reported("provider-ready"))
	}
	out, took := callback("start")
	facts.lines = append(facts.lines, fmt.Sprintf("SessionStart reported %q within %s", out, took.Round(time.Millisecond)))
	requireCallbackSucceeded(t, arm, provider.name, "SessionStart", out)
	stored("after SessionStart")
	out, took = callback("prompt")
	facts.lines = append(facts.lines, fmt.Sprintf("UserPromptSubmit reported %q within %s", out, took.Round(time.Millisecond)))
	requireCallbackSucceeded(t, arm, provider.name, "UserPromptSubmit", out)
	facts.readingAtPrompt = stored("after UserPromptSubmit").output >= 0
	file, err := os.OpenFile(source, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(provider.appended)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	// The sampler ticks every five seconds. The row waits 8.5 s for the
	// counter; this waits for it, or for two full cadences, whichever is
	// first, and then reads whatever the arm has.
	appended := time.Now()
	for time.Since(appended) < 11*time.Second {
		if readPromptSampleStore(t, ctx, root).output == provider.updatedOutput {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	last := stored(fmt.Sprintf("%s after the append", time.Since(appended).Round(100*time.Millisecond)))
	facts.finalOutput = last.output
	send(quit)
	waitForPrivateFake(t, ctx, func() (bool, error) {
		_, err := os.Stat(exitFile)
		return err == nil, nil
	})
	return facts
}

// requireCallbackSucceeded fails when a fake's reported callback did not exit
// zero. The Claude fake reports "status=N output=..."; the Codex fake fails
// its own stage on a callback error, so any report of it is a success.
func requireCallbackSucceeded(t *testing.T, arm, provider, event, report string) {
	t.Helper()
	if status, found := strings.CutPrefix(report, "status="); found && !strings.HasPrefix(status, "0 ") {
		t.Fatalf("%s %s: %s callback failed: %s", arm, provider, event, report)
	}
}

type promptSampleStored struct {
	text string
	// output is latest.consumption.outputTokens, or -1 without a reading.
	output int64
}

// readPromptSampleStore reads Worker's consumption source and bucket totals
// from the arm's store, read-only. Both arms keep them in the same tables
// (schema 046).
func readPromptSampleStore(t *testing.T, ctx context.Context, root home.Root) promptSampleStored {
	t.Helper()
	dsn := url.URL{Scheme: "file", Path: root.Database, RawQuery: "mode=ro&_pragma=busy_timeout%281000%29"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stored := promptSampleStored{output: -1}
	var locator, latest sql.NullString
	var sampledAt sql.NullInt64
	err = db.QueryRowContext(ctx, `SELECT s.locator, s.sampled_at_ms, s.latest FROM consumption_sources s
JOIN identities i ON i.id = s.identity_id WHERE i.name = 'Worker'`).Scan(&locator, &sampledAt, &latest)
	switch {
	case err == sql.ErrNoRows:
		stored.text = "source=absent"
	case err != nil:
		t.Fatal(err)
	default:
		var reading struct {
			Consumption *struct {
				OutputTokens int64 `json:"outputTokens"`
			} `json:"consumption"`
		}
		if latest.Valid && json.Unmarshal([]byte(latest.String), &reading) == nil && reading.Consumption != nil {
			stored.output = reading.Consumption.OutputTokens
		}
		show := func(value sql.NullString) string {
			if !value.Valid {
				return "NULL"
			}
			return fmt.Sprintf("%q", value.String)
		}
		stored.text = fmt.Sprintf("source locator=%s sampled=%t latest=%s", show(locator), sampledAt.Valid, show(latest))
	}
	var buckets, input, output, cached int64
	if err := db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(b.input_tokens), 0), coalesce(sum(b.output_tokens), 0),
coalesce(sum(b.cached_input_tokens), 0) FROM consumption_buckets b JOIN identities i ON i.id = b.identity_id
WHERE i.name = 'Worker'`).Scan(&buckets, &input, &output, &cached); err != nil {
		t.Fatal(err)
	}
	stored.text += fmt.Sprintf(" buckets=%d(input=%d,output=%d,cached=%d)", buckets, input, output, cached)
	return stored
}

// listedWorkerResume is Worker's resume member of 'ls --json', as printed.
func listedWorkerResume(t *testing.T, ctx context.Context, executable string, env []string, dir string) string {
	t.Helper()
	res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Args: []string{"ls", "--json"}, Env: env, Dir: dir,
		Timeout: 20 * time.Second, MaxOut: 1 << 20})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("ls --json = %v, %d, %s", err, res.ExitCode, res.Stderr)
	}
	var report struct {
		Identities []struct {
			Name   string
			Resume json.RawMessage
		}
	}
	if err := json.Unmarshal(res.Stdout, &report); err != nil {
		t.Fatalf("ls --json is not JSON: %v: %s", err, res.Stdout)
	}
	for _, item := range report.Identities {
		if item.Name == "Worker" {
			if len(item.Resume) == 0 {
				return "none"
			}
			return string(item.Resume)
		}
	}
	return "identity absent"
}
