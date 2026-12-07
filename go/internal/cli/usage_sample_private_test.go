//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestForegroundUsageSampleBeforeStopMatchesNative replays
// typescript/test/e2e/usage-hooks.e2e.test.ts "samples <provider> before Stop"
// (#1492) on a private tmux server, on both arms: `run --no-channel --save`
// starts a scripted provider that sends SessionStart and UserPromptSubmit and
// then holds before its Stop; the transcript grows while it holds, and the
// foreground owner's sampler (native consumption_sample_command.rs, Go
// cli/consumption_sample.go) must record the new counter before any Stop. The
// case keeps the launcher's sampler lines (TMT_SAMPLE_DEBUG=1) and asserts the
// three facts of the TypeScript case: the source advanced before the held
// Stop, the row is ended after the last Stop, and the bucket totals equal the
// appended delta once.
func TestForegroundUsageSampleBeforeStopMatchesNative(t *testing.T) {
	const fixtures = "../../../rust/crates/tmt-adapters/src/runtime/fixtures"
	claudeRecords, err := os.ReadFile(filepath.Join(fixtures, "claude-usage-sequence.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	claudeLines := strings.SplitAfter(strings.TrimRight(string(claudeRecords), "\n")+"\n", "\n")
	codexLine, err := os.ReadFile(filepath.Join(fixtures, "codex-token-count.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// The TypeScript case appends the same Codex record with ten more output tokens.
	var codexUpdated map[string]any
	decoder := json.NewDecoder(bytes.NewReader(codexLine))
	decoder.UseNumber()
	if err := decoder.Decode(&codexUpdated); err != nil {
		t.Fatal(err)
	}
	usage := codexUpdated["payload"].(map[string]any)["info"].(map[string]any)["total_token_usage"].(map[string]any)
	for _, key := range []string{"output_tokens", "total_tokens"} {
		value, err := usage[key].(json.Number).Int64()
		if err != nil {
			t.Fatal(err)
		}
		usage[key] = value + 10
	}
	codexAppended, err := json.Marshal(codexUpdated)
	if err != nil {
		t.Fatal(err)
	}
	providers := []usageSampleProvider{
		{name: "claude", tree: ".claude/projects/-workspace", file: usageSampleSession + ".jsonl", settings: ".claude/settings.json",
			first: claudeLines[0], appended: strings.Join(claudeLines[1:], ""), output: 5609,
			want: "admitted:true advanced:true state:ended buckets:input=5415987,output=5609"},
		{name: "codex", tree: ".codex/sessions/2026/09/29", file: "rollout-2026-10-04-" + usageSampleSession + ".jsonl", settings: ".codex/hooks.json",
			first: string(codexLine), appended: string(codexAppended) + "\n", output: 6910978,
			want: "admitted:true advanced:true state:ended buckets:input=0,output=10"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	for _, provider := range providers {
		t.Run(provider.name, func(t *testing.T) {
			facts, transcript := usageSampleCase(t, ctx, launcher, provider)
			// The facts and sampler lines of a passing case are the pair's
			// evidence (go/test/parity/pair-evidence.txt).
			t.Logf("Go %s: %s\n%s", provider.name, facts, transcript)
			if facts != provider.want {
				t.Errorf("Go %s\n got: %s\nwant: %s", provider.name, facts, provider.want)
			}
			if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
				nativeFacts, nativeTranscript := usageSampleCase(t, ctx, native, provider)
				t.Logf("native %s: %s\n%s", provider.name, nativeFacts, nativeTranscript)
				if nativeFacts != provider.want || nativeFacts != facts {
					t.Errorf("native %s\n got: %s\nwant: %s\n  Go: %s", provider.name, nativeFacts, provider.want, facts)
				}
			}
		})
	}
}

const (
	usageSampleSession = "55555555-5555-4555-8555-555555555555"
	usageSampleTurn    = "66666666-6666-4666-8666-666666666666"
)

type usageSampleProvider struct {
	name, tree, file, settings string
	first, appended            string
	output                     int64
	want                       string
}

// usageSampleCase runs one arm and returns its facts and what it observed.
func usageSampleCase(t *testing.T, ctx context.Context, launcher string, provider usageSampleProvider) (string, string) {
	t.Helper()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	home := filepath.Join(world, "sampling-home")
	tree := filepath.Join(home, provider.tree)
	if err := os.MkdirAll(tree, 0700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(tree, provider.file)
	if err := os.WriteFile(transcript, []byte(provider.first), 0600); err != nil {
		t.Fatal(err)
	}
	// The TypeScript case's installTurnEndHook.
	settings := filepath.Join(home, provider.settings)
	hooks := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'%s' __hook %s","timeout":3}]}]}}`, launcher, provider.name)
	if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(hooks), 0600); err != nil {
		t.Fatal(err)
	}
	steps := filepath.Join(world, "steps")
	bin := filepath.Join(world, "bin")
	for _, dir := range []string{steps, bin} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// The provider is a compiled process under the provider's own name, as
	// the TypeScript runtime is (native's claude-hook-fixture): fakehookcaller
	// in its launched mode keeps the launch environment and runs each step the
	// test publishes as its own child.
	fake := filepath.Join(bin, provider.name)
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakehookcaller")
	server := tmuxtest.Start(t)
	server.Run("set-option", "-gw", "pane-border-status", "off")
	status, diagnostics := filepath.Join(world, "status"), filepath.Join(world, "diagnostics")
	command := core.CommandWord(launcher) + " run --no-channel --save 'Sample Reader' " + core.CommandWord(fake) +
		" 2>" + core.CommandWord(diagnostics) + `; printf '%s\n' "$?" > ` + core.CommandWord(status) + "; IFS= read -r ignored"
	env := append(tmuxtest.GuardEnv(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath, "TMT_EXECUTABLE="+launcher,
		"TMT_HOOK_CALLER_DIR="+steps, "TMT_HOOK_CALLER_BARE=1", "TMT_HOOK_CALLER_LAUNCHED=1")
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}"}, clitest.PaneEnvironment(t, env)...)
	pane := strings.TrimSpace(server.Run(append(options, "-e", "TMT_SAMPLE_DEBUG=1", "/bin/sh -c "+core.CommandWord(command))...))
	t.Cleanup(func() {
		// A failed case must still let its provider end on its own.
		publishFixtureFile(t, filepath.Join(steps, "stop"), nil)
	})
	var observed strings.Builder
	t.Cleanup(func() {
		if t.Failed() {
			screen := server.Run("capture-pane", "-p", "-t", pane)
			t.Logf("%s %s so far:\n%s  pane: %s", filepath.Base(launcher), provider.name, observed.String(), screen)
		}
	})
	exists := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}
	hook := func(event string) string {
		payload, err := json.Marshal(map[string]string{"hook_event_name": event, "session_id": usageSampleSession,
			"turn_id": usageSampleTurn, "source": "startup", "model": "model-a", "transcript_path": transcript})
		if err != nil {
			t.Fatal(err)
		}
		return string(payload)
	}
	// until polls for at most the given time and reports whether it came true;
	// an early end of the launcher is reported as not true.
	until := func(limit time.Duration, probe func() bool) bool {
		deadline := time.NewTimer(limit)
		defer deadline.Stop()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			if probe() {
				return true
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-deadline.C:
				return probe()
			case <-ticker.C:
			}
		}
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := func() (string, int64) {
		var latest sql.NullString
		err := db.QueryRowContext(ctx, `SELECT s.latest FROM consumption_sources s JOIN identities i ON i.id=s.identity_id
 WHERE i.name='Sample Reader'`).Scan(&latest)
		if err != nil || !latest.Valid {
			return fmt.Sprintf("absent (%v)", err), -1
		}
		var decoded struct {
			Consumption struct {
				OutputTokens int64 `json:"outputTokens"`
			} `json:"consumption"`
		}
		if json.Unmarshal([]byte(latest.String), &decoded) != nil {
			return latest.String, -1
		}
		return latest.String, decoded.Consumption.OutputTokens
	}
	count := 0
	// step publishes one step, a hook payload or a CLI command, and waits for
	// the provider to finish it; the TypeScript case allows 10 s to its
	// first checkpoint.
	step := func(payload string, args ...string) {
		t.Helper()
		count++
		stage := filepath.Join(steps, fmt.Sprintf("event-%d", count))
		label := "__hook " + provider.name
		if len(args) != 0 {
			label = strings.Join(args, " ")
			publishFixtureFile(t, stage+".cmd", []byte(strings.Join(args, "\n")+"\n"))
		}
		publishFixtureFile(t, stage, []byte(payload))
		if !until(10*time.Second, func() bool { return exists(stage + ".done") }) {
			diagnostic, _ := os.ReadFile(diagnostics)
			exit, _ := os.ReadFile(status)
			t.Fatalf("%s %s: step %d (%s) never finished; launcher exit %q\n launcher stderr: %s\n%s",
				filepath.Base(launcher), provider.name, count, label, exit, diagnostic, observed.String())
		}
		out, _ := os.ReadFile(stage + ".out")
		stderr, _ := os.ReadFile(stage + ".err")
		if len(out) > 300 {
			out = append(out[:300:300], "..."...)
		}
		fmt.Fprintf(&observed, "  step %d %s %s\n    stdout=%s\n    stderr=%s\n", count, label, payload,
			strings.TrimSpace(string(out)), strings.TrimSpace(string(stderr)))
	}
	step(hook("SessionStart"))
	step(hook("UserPromptSubmit"))
	before, _ := source()
	fmt.Fprintf(&observed, "  source before the append: %s\n", before)
	appended, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appended.WriteString(provider.appended); err != nil {
		t.Fatal(err)
	}
	if err := appended.Close(); err != nil {
		t.Fatal(err)
	}
	// TypeScript: 8500 ms for "foreground counter advanced before Stop".
	advanced := until(8500*time.Millisecond, func() bool {
		_, output := source()
		return output == provider.output
	})
	after, _ := source()
	fmt.Fprintf(&observed, "  source after the append, Stop still held (advanced %t): %s\n", advanced, after)
	// No Stop has been published yet: the sample above came before any Stop.
	step("", "whoami", "--json")
	step(hook("Stop"))
	step("", "ls", "--json")
	step(hook("Stop"))
	step("", "ls", "--json")
	publishFixtureFile(t, filepath.Join(steps, "stop"), nil)
	if !until(30*time.Second, func() bool {
		data, err := os.ReadFile(status)
		return err == nil && len(data) != 0
	}) {
		t.Fatalf("%s %s: the launcher never ended\n%s", filepath.Base(launcher), provider.name, observed.String())
	}
	exit, _ := os.ReadFile(status)
	diagnostic, _ := os.ReadFile(diagnostics)
	fmt.Fprintf(&observed, "  launcher exit %q\n  launcher stderr:\n%s", strings.TrimSpace(string(exit)),
		indentLines(string(diagnostic)))
	var state sql.NullString
	var input, output sql.NullInt64
	stateErr := db.QueryRowContext(ctx, `SELECT b.runtime_state FROM bindings b JOIN identities i ON i.id=b.identity_id
 WHERE i.name='Sample Reader'`).Scan(&state)
	bucketErr := db.QueryRowContext(ctx, `SELECT SUM(c.input_tokens), SUM(c.output_tokens) FROM consumption_buckets c
 JOIN identities i ON i.id=c.identity_id WHERE i.name='Sample Reader'`).Scan(&input, &output)
	final, _ := source()
	fmt.Fprintf(&observed, "  source after the last Stop: %s\n  binding state %q (%v); bucket sums input=%v output=%v (%v)\n",
		final, state.String, stateErr, input, output, bucketErr)
	facts := fmt.Sprintf("admitted:%t advanced:%t state:%s buckets:input=%d,output=%d",
		bytes.Contains(diagnostic, []byte("tmt: sampler wait admitted\n")), advanced, state.String, input.Int64, output.Int64)
	return facts, filepath.Base(launcher) + " " + provider.name + ":\n" + observed.String()
}

func indentLines(text string) string {
	if text == "" {
		return "    (none)\n"
	}
	return "    " + strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\n    ") + "\n"
}
