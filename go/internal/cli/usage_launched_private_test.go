package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// TestLaunchedClaudeStopRecordsUsageMatchesNative is the launched half of
// TestHandRunStopRecordsUsageMatchesNative: a Claude started through
// 'tmt run' (the shared compiled fake), one full turn, and the turn end's
// Stop carrying the transcript path. With the owned Stop entry in Claude's
// settings (native setup::usage_consented) 'ls --json' shows the usage read
// from that transcript; without it nothing of usage is recorded. Native
// observe_turn attaches the follow-up to a launched turn end as to any other
// (provider_hook_command.rs:504-507, :537-541). Every arm's facts are
// logged, on the passing path too.
func TestLaunchedClaudeStopRecordsUsageMatchesNative(t *testing.T) {
	const fixtures = "../../../rust/crates/tmt-adapters/src/runtime/fixtures"
	records, err := os.ReadFile(filepath.Join(fixtures, "claude-usage-sequence.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(string(records), "\n")
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	claudeFake := filepath.Join(bin, "claude")
	buildPrivateFixture(t, ctx, claudeFake, "../../test/fixtures/fakeclaude")
	tmuxtest.TraceWrapper(t, bin)
	for _, consented := range []bool{true, false} {
		name, want := "consented", "driver:claude model:model-a usage:tokens=355113"
		if !consented {
			name, want = "no consent", "driver:claude model:model-a usage:none"
		}
		t.Run(name, func(t *testing.T) {
			facts := launchedClaudeUsage(t, ctx, launcher, flavor.EnvHome, bin, claudeFake, line+"\n", consented, nil)
			t.Logf("Go %s: %s", name, facts)
			if facts != want {
				t.Errorf("Go %s\n got: %s\nwant: %s", name, facts, want)
			}
			if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
				nativeFacts := launchedClaudeUsage(t, ctx, native, "TMT_HOME", bin, claudeFake, line+"\n", consented, nil)
				t.Logf("native %s: %s", name, nativeFacts)
				if nativeFacts != want || nativeFacts != facts {
					t.Errorf("native %s\n got: %s\nwant: %s\n  Go: %s", name, nativeFacts, want, facts)
				}
			}
		})
	}
	// Native keeps the one-hour part of a model's cache writes
	// (ModelUsage.cache_write_1h_tokens, runtime/consumption/attribution.rs
	// :8-63; read from cache_creation.ephemeral_1h_input_tokens,
	// consumption.rs:428-435). The fixture's record has 569 cache writes,
	// all for one hour. A first turn end takes the baseline of a transcript
	// without it; the record is then appended and a second turn ends, so the
	// second reading attributes it. Each arm's stored rows are logged and
	// must be the same bytes: the model row in the source's latest reading
	// and in the bucket (named, with cacheWrite1hTokens) and the compact row
	// of the driver state (six members). First run declared.
	t.Run("one-hour cache writes", func(t *testing.T) {
		if !strings.Contains(line, `"ephemeral_1h_input_tokens": 569`) || !strings.Contains(line, `"cache_creation_input_tokens": 569`) {
			t.Fatalf("the fixture's first record no longer has 569 one-hour cache writes: %s", line)
		}
		stored := launchedOneHour{record: line + "\n"}
		launchedClaudeUsage(t, ctx, launcher, flavor.EnvHome, bin, claudeFake, "", true, &stored)
		t.Logf("Go stored rows: %s", stored.rows)
		for _, member := range []string{`"cacheWriteTokens":569,"cacheWrite1hTokens":569`, `,569,569]`} {
			if !strings.Contains(stored.rows, member) {
				t.Errorf("Go stored rows hold no %s:\n%s", member, stored.rows)
			}
		}
		if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
			nativeStored := launchedOneHour{record: line + "\n"}
			launchedClaudeUsage(t, ctx, native, "TMT_HOME", bin, claudeFake, "", true, &nativeStored)
			t.Logf("native stored rows: %s", nativeStored.rows)
			if nativeStored.rows != stored.rows {
				t.Errorf("stored model rows differ\nnative: %s\n    Go: %s", nativeStored.rows, stored.rows)
			}
		}
	})
}

// launchedOneHour asks launchedClaudeUsage for a second turn: record is
// appended to the transcript after the first turn end, and rows receives the
// arm's stored model rows after the second.
type launchedOneHour struct{ record, rows string }

// launchedModelRows reads Worker's stored model rows, read-only: the latest
// reading's deltaByModel, each bucket's byModel and the driver state's
// compact deltaByModel. Both arms keep them in the same tables.
func launchedModelRows(t *testing.T, ctx context.Context, root home.Root) (rows string, attributed bool) {
	t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(root.Database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	member := func(document sql.NullString, path ...string) string {
		var value any
		if !document.Valid || json.Unmarshal([]byte(document.String), &value) != nil {
			return "none"
		}
		for _, key := range path {
			object, _ := value.(map[string]any)
			value = object[key]
		}
		if value == nil {
			return "none"
		}
		// The member's own bytes, as stored.
		var raw map[string]json.RawMessage
		current := json.RawMessage(document.String)
		for _, key := range path {
			if json.Unmarshal(current, &raw) != nil {
				return "none"
			}
			current = raw[key]
		}
		return string(current)
	}
	var latest, state sql.NullString
	err = db.QueryRowContext(ctx, `SELECT s.latest, p.driver_state FROM identities i
LEFT JOIN consumption_sources s ON s.identity_id = i.id
LEFT JOIN identity_session_preferences p ON p.identity_id = i.id WHERE i.name = 'Worker'`).Scan(&latest, &state)
	if err != nil {
		t.Fatal(err)
	}
	var buckets []string
	details, err := db.QueryContext(ctx, `SELECT b.details FROM consumption_buckets b JOIN identities i ON i.id = b.identity_id
WHERE i.name = 'Worker' ORDER BY b.from_ms`)
	if err != nil {
		t.Fatal(err)
	}
	defer details.Close()
	for details.Next() {
		var document sql.NullString
		if err := details.Scan(&document); err != nil {
			t.Fatal(err)
		}
		if row := member(document, "byModel"); row != "none" {
			buckets = append(buckets, row)
		}
	}
	if err := details.Err(); err != nil {
		t.Fatal(err)
	}
	reading := member(latest, "consumption", "deltaByModel")
	if !latest.Valid {
		reading = "unsampled"
	}
	rows = fmt.Sprintf("latest=%s buckets=%s state=%s", reading, strings.Join(buckets, "|"),
		member(state, "consumption", "value", "deltaByModel"))
	return rows, reading != "unsampled" && reading != "none" && reading != "[]"
}

// launchedClaudeUsage runs one arm: 'run --save Worker claude' in a private
// tmux pane, the fake's startup and prompt, a Stop with the transcript path,
// then the listed resume facts of Worker.
func launchedClaudeUsage(t *testing.T, ctx context.Context, executable, rootKey, bin, claudeFake, record string, consented bool,
	second *launchedOneHour,
) string {
	t.Helper()
	// The shared fake's own session.
	const session = "55555555-5555-4555-8555-555555555555"
	server := tmuxtest.Start(t)
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	claudeDir, config := filepath.Join(world, "claude-fixture"), filepath.Join(world, "claude-config")
	tree := filepath.Join(config, "projects", "-workspace")
	for _, dir := range []string{claudeDir, tree} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(tree, session+".jsonl")
	if err := os.WriteFile(source, []byte("{\"type\":\"user\"}\n"+record), 0o600); err != nil {
		t.Fatal(err)
	}
	if consented {
		// The TypeScript usage case's installTurnEndHook: the owned Stop entry.
		hooks := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'%s' __hook claude","timeout":3}]}]}}`, executable)
		if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(hooks), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stop, err := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": session,
		"stop_hook_active": false, "transcript_path": source})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "stop.json"), stop, 0o600); err != nil {
		t.Fatal(err)
	}
	if second != nil {
		prompt, err := json.Marshal(map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": session, "prompt": "private prompt"})
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string][]byte{"prompt2.json": prompt, "stop2.json": stop} {
			if err := os.WriteFile(filepath.Join(claudeDir, name), body, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir,
		"PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+executable,
		"CLAUDE_CONFIG_DIR="+config, "TMT_FAKE_CLAUDE="+claudeDir, "TMT_FAKE_CLAUDE_MODEL=model-a"))
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	marks := filepath.Join(world, "step")
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "claude-usage", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$4"; export PATH
[ "$(command -v claude)" = "$2" ] || { printf '97\n' > "$3.run"; exit 97; }
/bin/stty -echo || exit
"$1" run --save Worker claude 2> "$3.err"; printf '%s\n' "$?" > "$3.run.tmp" && /bin/mv "$3.run.tmp" "$3.run"
printf '0\n' > "$3.settled.tmp" && /bin/mv "$3.settled.tmp" "$3.settled"
IFS= read -r keep
`, "fixture", executable, claudeFake, marks, panePath},
			Env: env}})
	if err != nil {
		t.Fatal(err)
	}
	var last string
	t.Cleanup(func() {
		if t.Failed() {
			stderr, _ := os.ReadFile(marks + ".err")
			reported, _ := os.ReadFile(filepath.Join(claudeDir, "stop"))
			t.Logf("%s: Stop reported %q; run stderr %q; last ls --json: %s\npane: %s", filepath.Base(executable),
				reported, stderr, last, server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	})
	t.Cleanup(func() { waitPrivateLaunchSettled(t, marks+".settled", root) })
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
	type listedResume struct {
		Driver string         `json:"driver"`
		Model  *string        `json:"model"`
		Usage  map[string]any `json:"usage"`
	}
	list := func() *listedResume {
		t.Helper()
		res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Args: []string{"ls", "--json"}, Env: env, Dir: world,
			Timeout: 20 * time.Second, MaxOut: 1 << 20})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("ls --json = %v, %d, %s", err, res.ExitCode, res.Stderr)
		}
		last = strings.TrimSpace(string(res.Stdout))
		var report struct {
			Identities []struct {
				Name   string
				Resume *listedResume
			}
		}
		if err := json.Unmarshal(res.Stdout, &report); err != nil {
			t.Fatalf("ls --json is not JSON: %v: %s", err, res.Stdout)
		}
		for _, item := range report.Identities {
			if item.Name == "Worker" {
				return item.Resume
			}
		}
		return nil
	}
	poll("claude ready", exists(filepath.Join(claudeDir, "ready")))
	poll("claude admitted", func() bool { return claudeWorkerRunning(t, ctx, root) })
	send("startup")
	poll("claude startup", exists(filepath.Join(claudeDir, "startup")))
	send("context-prompt")
	poll("claude prompt", exists(filepath.Join(claudeDir, "context-prompt")))
	send("payload stop")
	poll("claude Stop", exists(filepath.Join(claudeDir, "stop")))
	// The follow-up is flushed in the background. With consent the list is
	// read until usage shows; without it for a fixed number of reads that
	// outlasts the consented arm's wait. Both are bounded at ten seconds.
	var resume *listedResume
	deadline := time.Now().Add(10 * time.Second)
	for reads := 1; ; reads++ {
		resume = list()
		if consented && resume != nil && resume.Usage != nil || !consented && reads >= 10 || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
	if second != nil {
		// The first turn end has taken its baseline once a reading is
		// stored. Then the record arrives and a second turn ends.
		within := func(what string, ready func() bool) {
			t.Helper()
			for limit := time.Now().Add(10 * time.Second); !ready(); {
				if time.Now().After(limit) {
					rows, _ := launchedModelRows(t, ctx, root)
					t.Fatalf("%s: %s within 10 s; stored rows: %s", filepath.Base(executable), what, rows)
				}
				select {
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
		within("no first reading", func() bool {
			rows, _ := launchedModelRows(t, ctx, root)
			return !strings.HasPrefix(rows, "latest=unsampled")
		})
		file, err := os.OpenFile(source, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString(second.record)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatal(err)
		}
		send("payload prompt2")
		poll("claude second prompt", exists(filepath.Join(claudeDir, "prompt2")))
		send("payload stop2")
		poll("claude second Stop", exists(filepath.Join(claudeDir, "stop2")))
		within("the appended record was not attributed", func() bool {
			_, attributed := launchedModelRows(t, ctx, root)
			return attributed
		})
		second.rows, _ = launchedModelRows(t, ctx, root)
	}
	send("exit")
	poll("claude run exit", exists(marks+".run"))
	if resume == nil {
		return "resume:none"
	}
	model, usage := "none", "none"
	if resume.Model != nil {
		model = *resume.Model
	}
	if resume.Usage != nil {
		var parts []string
		for key, value := range resume.Usage {
			if key != "observedAtMs" {
				parts = append(parts, fmt.Sprintf("%s=%v", key, value))
			}
		}
		slices.Sort(parts)
		usage = strings.Join(parts, ",")
	}
	return "driver:" + resume.Driver + " model:" + model + " usage:" + usage
}

// TestLaunchedCodexStopRecordsUsageMatchesNative is the same proof for a
// Codex started through 'tmt run' (the shared compiled fake's hook
// fixture): its session start, one turn started and ended, the Stop carrying
// the rollout's path through the fake's 'payload' stage. With the owned Stop
// entry in CODEX_HOME/hooks.json the list shows the usage of that rollout.
// The arms must agree on the whole line. There is no no-consent case here:
// without that entry 'run' registers another Stop observer and the fake's
// own registration check refuses to start ("invalid Stop registration",
// seat run 47925594631), so the launched refusal is not expressible with
// this fixture; the hand-run pair and the follow-up unit hold it.
func TestLaunchedCodexStopRecordsUsageMatchesNative(t *testing.T) {
	const fixtures = "../../../rust/crates/tmt-adapters/src/runtime/fixtures"
	record, err := os.ReadFile(filepath.Join(fixtures, "codex-token-count.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	fake := filepath.Join(bin, "codex")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	tmuxtest.TraceWrapper(t, bin)
	for _, consented := range []bool{true} {
		name, want := "consented", " usage:tokens=146577,windowTokens=258400"
		t.Run(name, func(t *testing.T) {
			facts := launchedCodexUsage(t, ctx, launcher, flavor.EnvHome, bin, fake, string(record), consented)
			t.Logf("Go %s: %s", name, facts)
			if !strings.HasPrefix(facts, "driver:codex ") || !strings.HasSuffix(facts, want) {
				t.Errorf("Go %s\n got: %s\nwant: driver:codex ...%s", name, facts, want)
			}
			if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
				nativeFacts := launchedCodexUsage(t, ctx, native, "TMT_HOME", bin, fake, string(record), consented)
				t.Logf("native %s: %s", name, nativeFacts)
				if nativeFacts != facts || !strings.HasSuffix(nativeFacts, want) {
					t.Errorf("native %s\n got: %s\nwant: ...%s\n  Go: %s", name, nativeFacts, want, facts)
				}
			}
		})
	}
}

// launchedCodexUsage runs one arm: 'run --save --no-channel Worker codex' in
// a private tmux pane, then the listed resume facts of Worker.
func launchedCodexUsage(t *testing.T, ctx context.Context, executable, rootKey, bin, fake, record string, consented bool) string {
	t.Helper()
	// The fake's first thread and the turn its 'turn-start' stage names.
	const session, turn = "60000000-0000-4000-8000-000000000001", "turn-one"
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	providerHome := filepath.Join(world, "codex")
	tree := filepath.Join(providerHome, "sessions", "2026", "09", "29")
	if err := os.MkdirAll(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(tree, "rollout-"+session+".jsonl")
	if err := os.WriteFile(source, []byte("{\"type\":\"user\"}\n"+record), 0o600); err != nil {
		t.Fatal(err)
	}
	if consented {
		installPrivateCodexStop(t, providerHome, executable)
	}
	stop, err := json.Marshal(map[string]any{"hook_event_name": "Stop", "session_id": session, "turn_id": turn,
		"stop_hook_active": false, "transcript_path": source})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(world, "stop.json"), stop, 0o600); err != nil {
		t.Fatal(err)
	}
	server := tmuxtest.Start(t)
	panePath, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, "XDG_CONFIG_HOME="+filepath.Join(world, "xdg"),
		rootKey+"="+root.Dir, flavor.EnvHome+"="+root.Dir, "PATH="+panePath,
		"CODEX_HOME="+providerHome, "TMT_EXECUTABLE="+executable, "TMT_GO_CODEX_HOOK_FIXTURE="+world))
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exitFile := filepath.Join(world, "run-exit")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "codex-usage", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", `
PATH="$1"; export PATH
[ "$(command -v codex)" = "$3" ] || exit 97
/bin/stty -echo || exit
"$2" run --save --no-channel Worker "$3" 2> "$4.err"
printf '%s\n' "$?" > "$4.tmp" && /bin/mv "$4.tmp" "$4"
IFS= read -r keep
`, "fixture", panePath, executable, fake, exitFile}, Env: env}})
	if err != nil {
		t.Fatal(err)
	}
	send := func(stage string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	var last string
	t.Cleanup(func() {
		if t.Failed() {
			stderr, _ := os.ReadFile(exitFile + ".err")
			reported, _ := os.ReadFile(filepath.Join(world, "stop"))
			t.Logf("%s: Stop reported %q; run stderr %q; last ls --json: %s\npane: %s", filepath.Base(executable),
				reported, stderr, last, server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
		if _, err := os.Stat(exitFile); os.IsNotExist(err) {
			send("quit")
		}
		waitPrivateLaunchSettled(t, exitFile, root)
	})
	stage := func(name, report string) {
		t.Helper()
		if name != "" {
			send(name)
		}
		waitForPrivateFake(t, ctx, func() (bool, error) {
			_, err := os.Stat(filepath.Join(world, report))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
	}
	stage("", "provider-ready")
	stage("start", "start")
	stage("turn-start@1", "turn-start@1")
	stage("payload stop", "stop")
	type listedResume struct {
		Driver string         `json:"driver"`
		Model  *string        `json:"model"`
		Usage  map[string]any `json:"usage"`
	}
	var resume *listedResume
	deadline := time.Now().Add(10 * time.Second)
	for reads := 1; ; reads++ {
		res, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: executable, Args: []string{"ls", "--json"}, Env: env, Dir: world,
			Timeout: 20 * time.Second, MaxOut: 1 << 20})
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("ls --json = %v, %d, %s", err, res.ExitCode, res.Stderr)
		}
		last = strings.TrimSpace(string(res.Stdout))
		var report struct {
			Identities []struct {
				Name   string
				Resume *listedResume
			}
		}
		if err := json.Unmarshal(res.Stdout, &report); err != nil {
			t.Fatalf("ls --json is not JSON: %v: %s", err, res.Stdout)
		}
		resume = nil
		for _, item := range report.Identities {
			if item.Name == "Worker" {
				resume = item.Resume
			}
		}
		// With consent the list is read until usage shows; without it for a
		// fixed number of reads. Both are bounded at ten seconds.
		if consented && resume != nil && resume.Usage != nil || !consented && reads >= 10 || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
	if resume == nil {
		return "resume:none"
	}
	model, usage := "none", "none"
	if resume.Model != nil {
		model = *resume.Model
	}
	if resume.Usage != nil {
		var parts []string
		for key, value := range resume.Usage {
			if key != "observedAtMs" {
				parts = append(parts, fmt.Sprintf("%s=%v", key, value))
			}
		}
		slices.Sort(parts)
		usage = strings.Join(parts, ",")
	}
	return "driver:" + resume.Driver + " model:" + model + " usage:" + usage
}
