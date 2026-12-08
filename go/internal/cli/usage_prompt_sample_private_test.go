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

// TestLaunchedPromptSampleFactsMatchNative pairs the reading a launched
// session's prompt takes, on the sequence of the TypeScript row "samples
// <provider> before Stop" (usage-hooks.e2e.test.ts :306-436) through the
// shared compiled fakes: a provider started by 'tmt run', a SessionStart and
// a UserPromptSubmit that both carry transcript_path, the transcript then
// appended, and one foreground sampler tick.
//
// Native reads the consumption at the prompt of a launched session
// (provider_hook_command.rs commit_main_event_turn_with :2836-2884), so the
// tick records what the turn added. Both arms are pinned on what that needs:
// after the prompt a first reading (sequence 1, a gap) and one bucket, after
// the tick the second reading (sequence 2, no gap) and the BUCKET sum of
// output tokens, which is the increment (a total cannot tell a baseline and
// an increment from one late first reading). The prompt hook must answer
// inside its two-second budget with the reading in it. Everything stored is
// logged per step.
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
		{name: "claude", fake: claudeFake, line: claudeLine + "\n", appended: claudeRest, addedOutput: 5609},
		{name: "codex", fake: codexFake, line: string(codexLine), appended: codexTenMoreOutputTokens(t, codexLine), addedOutput: 10},
	} {
		t.Run(provider.name, func(t *testing.T) {
			want := fmt.Sprintf("at the prompt: sequence=1 gap=true buckets=1; after the tick: sequence=2 gap=false bucket output=%d",
				provider.addedOutput)
			facts := launchedPromptSampleFacts(t, ctx, launcher, flavor.EnvHome, bin, provider, false)
			for _, line := range facts.lines {
				t.Logf("Go %s: %s", provider.name, line)
			}
			if facts.pinned != want {
				t.Errorf("Go %s\n got: %s\nwant: %s", provider.name, facts.pinned, want)
			}
			native := os.Getenv("TMT_GO_PARITY_NATIVE")
			if !flavor.NativeCompatible || flavor.Trial || native == "" {
				return
			}
			nativeFacts := launchedPromptSampleFacts(t, ctx, native, "TMT_HOME", bin, provider, false)
			for _, line := range nativeFacts.lines {
				t.Logf("native %s: %s", provider.name, line)
			}
			if nativeFacts.pinned != want || nativeFacts.pinned != facts.pinned {
				t.Errorf("native %s\n got: %s\nwant: %s\n  Go: %s", provider.name, nativeFacts.pinned, want, facts.pinned)
			}
		})
	}
}

// TestLaunchedCodexPromptReplayShowsItsContextMatchesNative delivers one
// turn's prompt to a launched Codex twice. Native returns the prompt's
// context both times: the activity of an unchanged turn is dropped
// (tmt-core binding/session/activity.rs :92-113), nothing is committed
// (provider_hook_command.rs :2936) and the rendered context is still encoded
// and returned (:2757-2784), for a launched caller as for any other
// (observe :1464, observe_main_event :2530, no branch on the launch owner).
func TestLaunchedCodexPromptReplayShowsItsContextMatchesNative(t *testing.T) {
	codexLine, err := os.ReadFile("../../../rust/crates/tmt-adapters/src/runtime/fixtures/codex-token-count.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	codexFake := filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, codexFake, "../../test/fixtures/fakeprovider")
	tmuxtest.TraceWrapper(t, bin)
	provider := promptSampleProvider{name: "codex", fake: codexFake, line: string(codexLine)}
	const want = `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"Extension ctxfix (informational): \"launched replay context\"\n"}}`
	check := func(arm string, facts promptSampleFacts) {
		t.Helper()
		for _, line := range facts.lines {
			t.Logf("%s codex: %s", arm, line)
		}
		if strings.TrimSpace(facts.first) != want {
			t.Errorf("%s: the prompt reported\n got: %s\nwant: %s", arm, facts.first, want)
		}
		if facts.again != facts.first {
			t.Errorf("%s: the same prompt again reported\n got: %s\nwant the first report: %s", arm, facts.again, facts.first)
		}
	}
	facts := launchedPromptSampleFacts(t, ctx, launcher, flavor.EnvHome, bin, provider, true)
	check("Go", facts)
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if !flavor.NativeCompatible || flavor.Trial || native == "" {
		return
	}
	nativeFacts := launchedPromptSampleFacts(t, ctx, native, "TMT_HOME", bin, provider, true)
	check("native", nativeFacts)
	if nativeFacts.first != facts.first || nativeFacts.again != facts.again {
		t.Errorf("the arms differ\n    Go: %q then %q\nnative: %q then %q", facts.first, facts.again, nativeFacts.first, nativeFacts.again)
	}
}

type promptSampleProvider struct {
	name, fake, line, appended string
	// addedOutput is the output tokens the appended records add.
	addedOutput int64
}

type promptSampleFacts struct {
	lines []string
	// pinned is the compared line: the reading at the prompt and after the tick.
	pinned string
	// first and again are what the prompt hook reported for one turn's
	// prompt and for the same payload delivered a second time (replay only).
	first, again string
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
func launchedPromptSampleFacts(t *testing.T, ctx context.Context, executable, rootKey, bin string, provider promptSampleProvider, replay bool) promptSampleFacts {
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
	// "again" is the prompt's own payload under a second name: the same
	// session and turn, delivered twice.
	for name, event := range map[string]string{"start": "SessionStart", "prompt": "UserPromptSubmit", "again": "UserPromptSubmit"} {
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
	if replay {
		// A prompt's context is what its extensions contribute, so the
		// replay needs one: the extension-context scenario's, enabled the
		// way that scenario enables it.
		if err := os.WriteFile(filepath.Join(world, "tmt-ctxfix"), []byte(`#!/bin/sh
case "$1/$2/$3" in
  __tmt-hooks/1/capabilities) printf 'TMT-HOOKS/1\ncontext_v1\n' ;;
  __tmt-hooks/1/context)
    /bin/cat > /dev/null || exit 2
    printf 'context\n' >> "${0%/*}/ctxfix-calls" || exit 2
    printf '%s\n' '{"summary":"launched replay context"}'
    ;;
  *) exit 2 ;;
esac
`), 0o700); err != nil {
			t.Fatal(err)
		}
		enable := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir,
			flavor.EnvHome+"="+root.Dir, "PATH="+world+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable))
		result, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Env: enable, Dir: world,
			Args: []string{"extension", "hooks", "enable", "ctxfix", "--json"}, Timeout: 10 * time.Second, MaxOut: 8192})
		if err != nil || result.ExitCode != 0 {
			t.Fatalf("%s: extension hooks enable ctxfix: %+v (%v)", filepath.Base(executable), result, err)
		}
	}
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
	// The figure holds the pane's typing and a poll step besides the hook,
	// so it bounds the hook, and the reading in it, from above.
	if took >= 2*time.Second {
		t.Errorf("%s %s: the prompt hook with its reading took %s, outside the two-second budget", arm, provider.name, took)
	}
	atPrompt := stored("after UserPromptSubmit")
	if replay {
		facts.first = out
		out, took = callback("again")
		facts.lines = append(facts.lines, fmt.Sprintf("UserPromptSubmit again, the same turn, reported %q within %s", out, took.Round(time.Millisecond)))
		requireCallbackSucceeded(t, arm, provider.name, "UserPromptSubmit again", out)
		facts.again = out
		calls, _ := os.ReadFile(filepath.Join(world, "ctxfix-calls"))
		facts.lines = append(facts.lines, fmt.Sprintf("the extension's context calls so far: %q", calls))
		stored("after the same prompt again")
		send(quit)
		waitForPrivateFake(t, ctx, func() (bool, error) {
			_, err := os.Stat(exitFile)
			return err == nil, nil
		})
		return facts
	}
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
	// counter; this waits for a reading after the prompt's, or for two full
	// cadences, whichever is first, and then reads whatever the arm has.
	appended := time.Now()
	for time.Since(appended) < 11*time.Second {
		if readPromptSampleStore(t, ctx, root).sequence > atPrompt.sequence {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	last := stored(fmt.Sprintf("%s after the append", time.Since(appended).Round(100*time.Millisecond)))
	facts.pinned = fmt.Sprintf("at the prompt: sequence=%d gap=%t buckets=%d; after the tick: sequence=%d gap=%t bucket output=%d",
		atPrompt.sequence, atPrompt.gap, atPrompt.buckets, last.sequence, last.gap, last.bucketOutput)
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
	// sequence and gap are latest.consumption's; sequence is -1 without a
	// reading. buckets and bucketOutput are the fine buckets' count and sum.
	sequence, buckets, bucketOutput int64
	gap                             bool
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
	stored := promptSampleStored{sequence: -1}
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
				Sequence int64 `json:"sequence"`
				Gap      bool  `json:"gap"`
			} `json:"consumption"`
		}
		if latest.Valid && json.Unmarshal([]byte(latest.String), &reading) == nil && reading.Consumption != nil {
			stored.sequence, stored.gap = reading.Consumption.Sequence, reading.Consumption.Gap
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
	stored.buckets, stored.bucketOutput = buckets, output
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
