//go:build darwin || linux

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
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestHandRunStopRecordsUsageMatchesNative replays the first steps of
// typescript/test/e2e/usage-hooks.e2e.test.ts "records <provider> usage only
// for the remembered conversation" (#519, #872) on a private tmux server, on
// both arms: a hand-started provider names itself, reports SessionStart and
// then a Stop with its transcript path, and `ls` must show the usage read
// from that transcript. Usage is allowed the way the TypeScript case allows
// it: the provider's settings hold the owned Stop entry (installTurnEndHook),
// with no setup record. Every step's streams and the hook queue's state are
// logged, on the passing path too. Without that entry nothing of usage is
// queued or read ("no consent"). Codex runs twice: with its turn id (a turn
// started, then ended) and with a Stop that names no turn, which is native's
// usage-only event (provider_hook_command.rs:556-560).
func TestHandRunStopRecordsUsageMatchesNative(t *testing.T) {
	const fixtures = "../../../rust/crates/tmt-adapters/src/runtime/fixtures"
	claudeRecords, err := os.ReadFile(filepath.Join(fixtures, "claude-usage-sequence.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	claudeLine, _, _ := strings.Cut(string(claudeRecords), "\n")
	codexLine, err := os.ReadFile(filepath.Join(fixtures, "codex-token-count.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	providers := []usageStopProvider{
		{name: "claude", tree: ".claude/projects/-workspace", settings: ".claude/settings.json", line: claudeLine + "\n",
			want: "driver:claude model:model-a usage:tokens=355113"},
		{name: "codex", tree: ".codex/sessions/2026/09/29", settings: ".codex/hooks.json", line: string(codexLine), turn: "66666666-6666-4666-8666-666666666666",
			want: "driver:codex model:model-a usage:tokens=146577,windowTokens=258400"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	bin := t.TempDir()
	launcher := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	// The Codex Stop that names no turn: native's usage-only event
	// (provider_hook_command.rs:513-521, :556-560), which is what the
	// TypeScript case sends.
	turnless := providers[1]
	turnless.label, turnless.turn = "codex without a turn id", ""
	providers = append(providers, turnless)
	// A Working turn whose batch is no longer open when its Stop arrives
	// on a removed queue: the direct capture creates a batch, its receipt
	// names none, and native adopts the created batch for the usage
	// follow-up (adopt_direct_batch, hook_queue/capture.rs:250-289).
	closed := providers[0]
	closed.label, closed.closedBatch = "claude with its batch closed", true
	providers = append(providers, closed)
	fakes := map[string]string{}
	for _, provider := range providers {
		fake := fakes[provider.name]
		if fake == "" {
			dir := filepath.Join(bin, provider.name+"-bin")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			fake = filepath.Join(dir, provider.name)
			buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakehookcaller")
			fakes[provider.name] = fake
		}
		label := provider.label
		if label == "" {
			label = provider.name
		}
		type usageCase struct{ consented, missingQueue bool }
		cases := []usageCase{{true, false}, {false, false}}
		// The hook queue removed before the Stop: the capture is committed
		// directly and native runs the same usage follow-up after it
		// (provider_hook_command.rs:619-623). The Stop that names no turn
		// has no direct capture (:586-592) and still gets that follow-up,
		// without a receipt.
		cases = append(cases, usageCase{true, true})
		if provider.closedBatch {
			cases = []usageCase{{true, true}}
		}
		for _, row := range cases {
			consented := row.consented
			name, want := label+"/consented", provider.want
			if !consented {
				// Without the owned Stop entry nothing of usage is queued or read.
				name, want = label+"/no consent", "driver:"+provider.name+" model:model-a usage:none"
			}
			if row.missingQueue {
				name = label + "/missing queue"
			}
			if provider.closedBatch {
				want += " receipts-with-a-batch:0 new-receipts:1 new-batches:1"
			}
			t.Run(name, func(t *testing.T) {
				facts, transcript := usageStopCase(t, ctx, launcher, fake, provider, consented, row.missingQueue)
				t.Logf("Go %s: %s\n%s", name, facts, transcript)
				if facts != want {
					t.Errorf("Go %s\n got: %s\nwant: %s", name, facts, want)
				}
				if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
					nativeFacts, nativeTranscript := usageStopCase(t, ctx, native, fake, provider, consented, row.missingQueue)
					t.Logf("native %s: %s\n%s", name, nativeFacts, nativeTranscript)
					if nativeFacts != want || nativeFacts != facts {
						t.Errorf("native %s\n got: %s\nwant: %s\n  Go: %s", name, nativeFacts, want, facts)
					}
				}
			})
		}
	}
}

const usageStopSession = "55555555-5555-4555-8555-555555555555"

type usageStopProvider struct {
	name, tree, settings, line, want string
	// turn is the turn id of a provider whose turn end needs one.
	turn string
	// label names the case when it is not the provider's name.
	label string
	// closedBatch starts a turn and closes its capture batch in the arm's
	// own store before the Stop. No command of either arm is known to
	// leave a Working turn without an open batch, so the test writes that
	// one column itself, the same statement on both arms.
	closedBatch bool
}

// usageStopCase runs one arm and returns its facts and what it observed.
func usageStopCase(t *testing.T, ctx context.Context, launcher, fake string, provider usageStopProvider, consented, missingQueue bool) (string, string) {
	t.Helper()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	home := filepath.Join(world, "provider-home")
	tree := filepath.Join(home, provider.tree)
	if err := os.MkdirAll(tree, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(tree, usageStopSession+".jsonl")
	if err := os.WriteFile(source, []byte("{\"type\":\"user\"}\n"+provider.line), 0600); err != nil {
		t.Fatal(err)
	}
	// The TypeScript case's installTurnEndHook.
	settings := filepath.Join(home, provider.settings)
	hooks := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'%s' __hook %s","timeout":3}]}]}}`, launcher, provider.name)
	if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
		t.Fatal(err)
	}
	if consented {
		if err := os.WriteFile(settings, []byte(hooks), 0600); err != nil {
			t.Fatal(err)
		}
	}
	steps := filepath.Join(world, "steps")
	if err := os.Mkdir(steps, 0700); err != nil {
		t.Fatal(err)
	}
	server := tmuxtest.Start(t)
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(),
		"HOME="+home, flavor.EnvHome+"="+root.Dir, "PATH="+world+":"+clitest.ToolPath,
		"TMT_EXECUTABLE="+launcher, "TMT_HOOK_CALLER_BARE=1"))
	if err := invoke.CheckTmuxTestObservedSocket(server.Socket, env); err != nil {
		t.Fatal(err)
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exit := filepath.Join(world, "caller-exit")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "usage-stop", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Env: env, Args: []string{"-c", `TMT_HOOK_CALLER_DIR="$2" "$1"
printf '%s\n' "$?" > "$3.tmp" && /bin/mv "$3.tmp" "$3"
IFS= read -r keep
`, "fixture", fake, steps, exit}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { publishFixtureFile(t, filepath.Join(steps, "stop"), nil) })
	var observed strings.Builder
	t.Cleanup(func() {
		if t.Failed() {
			screen, _ := host.Capture(context.Background(), pane, ports.CaptureOpts{})
			t.Logf("%s %s so far:\n%s  pane: %s", filepath.Base(launcher), provider.name, observed.String(), screen.Text)
		}
	})
	read := func(path string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(path)
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	count := 0
	// step runs a CLI command (args) or a hook (payload) as the provider's child.
	step := func(quiet bool, payload string, args ...string) string {
		t.Helper()
		count++
		stage := filepath.Join(steps, fmt.Sprintf("event-%d", count))
		label := "__hook " + provider.name + " " + payload
		if len(args) != 0 {
			label = strings.Join(args, " ")
			publishFixtureFile(t, stage+".cmd", []byte(strings.Join(args, "\n")+"\n"))
		}
		publishFixtureFile(t, stage, []byte(payload))
		read(stage + ".done")
		out, stderr := read(stage+".out"), read(stage+".err")
		if !quiet {
			shown := strings.TrimSpace(out)
			if len(shown) > 400 {
				shown = shown[:400] + "..."
			}
			fmt.Fprintf(&observed, "  %s\n    stdout=%s\n    stderr=%s\n", label, shown, strings.TrimSpace(stderr))
		}
		return out
	}
	hook := func(fields map[string]string) string {
		fields["session_id"] = usageStopSession
		payload, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(payload)
	}
	// queued is how many hook writes wait in the queue (-1: no queue yet).
	queued := func() int {
		// Never open a queue that is not there: that would create one.
		if _, err := os.Lstat(filepath.Join(root.Dir, "hook-writes.db")); err != nil {
			return -1
		}
		db, err := sql.Open("sqlite", filepath.Join(root.Dir, "hook-writes.db"))
		if err != nil {
			return -1
		}
		defer db.Close()
		var n int
		if db.QueryRowContext(ctx, "SELECT count(*) FROM hook_writes").Scan(&n) != nil {
			return -1
		}
		return n
	}
	type listedResume struct {
		Driver string         `json:"driver"`
		Model  *string        `json:"model"`
		Usage  map[string]any `json:"usage"`
	}
	listed := func(raw string) *listedResume {
		var report struct {
			Identities []struct {
				Name   string
				Resume *listedResume
			}
		}
		if json.Unmarshal([]byte(raw), &report) != nil {
			return nil
		}
		for _, item := range report.Identities {
			if item.Name == "Usage Reader" {
				return item.Resume
			}
		}
		return nil
	}
	step(false, "", "name", "Usage Reader", "-s", "--json")
	step(false, hook(map[string]string{"hook_event_name": "SessionStart", "source": "startup", "model": "model-a"}))
	stop := map[string]string{"hook_event_name": "Stop", "transcript_path": source}
	if provider.turn != "" {
		// A Codex turn end is an activity event only with its turn id, so
		// this provider's turn starts first.
		step(false, hook(map[string]string{"hook_event_name": "UserPromptSubmit", "turn_id": provider.turn, "prompt": "go"}))
		stop["turn_id"] = provider.turn
	}
	if provider.closedBatch {
		step(false, hook(map[string]string{"hook_event_name": "UserPromptSubmit", "prompt": "go"}))
		closed := editUsageStopStore(t, ctx, root.Database, "UPDATE capture_batches SET closed_ms=created_ms WHERE closed_ms IS NULL")
		fmt.Fprintf(&observed, "  capture batches closed by the test before the Stop: %d\n", closed)
		if closed != 1 {
			t.Fatalf("%s: the prompt left %d open capture batches, want the one of its turn", filepath.Base(launcher), closed)
		}
	}
	fmt.Fprintf(&observed, "  hook queue before the Stop: %d\n", queued())
	if missingQueue {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			if err := os.Remove(filepath.Join(root.Dir, "hook-writes.db") + suffix); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		fmt.Fprintf(&observed, "  hook queue removed before the Stop\n")
	}
	var captureFacts string
	var beforeStop usageStopCaptureCounts
	if provider.closedBatch {
		beforeStop = readUsageStopCaptureCounts(t, ctx, root.Database)
		if beforeStop.open != 0 {
			t.Fatalf("%s: %d capture batches reopened before the Stop", filepath.Base(launcher), beforeStop.open)
		}
	}
	step(false, hook(stop))
	if provider.closedBatch {
		afterStop := readUsageStopCaptureCounts(t, ctx, root.Database)
		fmt.Fprintf(&observed, "  capture counts before Stop: %+v; after Stop: %+v\n", beforeStop, afterStop)
		captureFacts = fmt.Sprintf(" receipts-with-a-batch:%d new-receipts:%d new-batches:%d",
			afterStop.batched, afterStop.receipts-beforeStop.receipts, afterStop.batches-beforeStop.batches)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "hook-writes.db")); missingQueue && !os.IsNotExist(err) {
		t.Errorf("the direct Stop created a hook queue: %v", err)
	}
	fmt.Fprintf(&observed, "  hook queue right after the Stop: %d\n", queued())
	// The Stop is flushed in the background; the TypeScript case waits for
	// the queue to empty. Here the list is read until usage shows, for at
	// most ten seconds, and the last list is the evidence either way.
	var last string
	var resume *listedResume
	deadline := time.Now().Add(10 * time.Second)
	for {
		last = step(true, "", "ls", "--json")
		resume = listed(last)
		// With consent the list is read until usage shows; without it, until
		// the queue is empty, which is when a usage would have been written.
		if consented && resume != nil && resume.Usage != nil || !consented && queued() <= 0 || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
	if len(last) > 1500 {
		last = last[:1500] + "..."
	}
	fmt.Fprintf(&observed, "  hook queue at the last list: %d\n  last ls --json: %s\n", queued(), strings.TrimSpace(last))
	publishFixtureFile(t, filepath.Join(steps, "stop"), nil)
	waitPrivateLaunchSettled(t, exit, root)
	facts := "resume:none"
	if resume != nil {
		model := "none"
		if resume.Model != nil {
			model = *resume.Model
		}
		usage := "none"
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
		facts = "driver:" + resume.Driver + " model:" + model + " usage:" + usage
	}
	return facts + captureFacts, filepath.Base(launcher) + " " + provider.name + ":\n" + observed.String()
}

type usageStopCaptureCounts struct {
	receipts, batched, batches, open int
}

func readUsageStopCaptureCounts(t *testing.T, ctx context.Context, database string) usageStopCaptureCounts {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+database+"?mode=ro&_pragma=busy_timeout%281000%29")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var counts usageStopCaptureCounts
	if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM hook_capture_receipts),
		(SELECT count(*) FROM hook_capture_receipts WHERE batch_id IS NOT NULL),
		(SELECT count(*) FROM capture_batches),
		(SELECT count(*) FROM capture_batches WHERE closed_ms IS NULL)`).
		Scan(&counts.receipts, &counts.batched, &counts.batches, &counts.open); err != nil {
		t.Fatal(err)
	}
	return counts
}

// editUsageStopStore waits for transient writer contention between the arm's
// completed commands and returns how many rows the fixture changed.
func editUsageStopStore(t *testing.T, ctx context.Context, database, statement string) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+database+"?_pragma=busy_timeout%285000%29")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	result, err := db.ExecContext(ctx, statement)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		t.Fatal(err)
	}
	return changed
}
