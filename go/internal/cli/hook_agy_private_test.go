//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestPrivateAgyStartupMatchesNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	world := t.TempDir()
	fake, launcher := filepath.Join(world, "agy"), filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	server := tmuxtest.Start(t)
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	native := ""
	if flavor.NativeCompatible {
		native = os.Getenv("TMT_GO_PARITY_NATIVE")
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+clitest.ToolPath,
		"TMT_EXECUTABLE="+launcher, "TMT_GO_AGY_DIGEST_FIXTURE="+world, "TMT_GO_AGY_NATIVE_ORACLE="+native)
	pane, err := host.Launch(ctx, ports.LaunchSpec{
		Server: server.Socket, Session: "t", Window: "agy-startup", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh",
			Args: []string{"-c", `/bin/stty -echo && "$1"; printf '\nfixture-agy-exit=%s\n' "$?"; IFS= read -r keep`, "fixture", fake},
			Env:  clitest.RequireEnvironment(t, env)},
	})
	if err != nil {
		t.Fatal(err)
	}
	readStage := func(name string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			raw, err := os.ReadFile(filepath.Join(world, name))
			if os.IsNotExist(err) {
				return false, nil
			}
			data = raw
			return err == nil, err
		})
		return string(data)
	}
	send := func(stage string) {
		t.Helper()
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	readStage("provider-ready")
	if _, err := host.EnsureServerID(ctx, pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := host.ProbeBinding(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Panes[0].Incarnation == nil {
		t.Fatalf("private pane probe = %+v, %v", probe, err)
	}
	identity := core.Identity{ID: "44444444-4444-4444-8444-444444444444", Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "77777777-7777-4777-8777-777777777777", IdentityID: identity.ID,
		Server: probe.Server, PaneID: pane.PaneID, PanePID: probe.Panes[0].PID, PaneIncarnation: probe.Panes[0].Incarnation}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(identity, hookNowMs())
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execSQL := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	execSQL(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
		pane_pid,pane_incarnation,bound_at,last_verified_at) VALUES (?,?,'tmux',?,?,?,?,?,?,?,'2100','2100')`,
		binding.ID, identity.ID, pane.PaneID, binding.Server.ID, binding.Server.Socket, binding.Server.PID,
		binding.Server.StartTime, binding.PanePID, *binding.PaneIncarnation)
	if published, err := host.PublishBinding(ctx, binding, identity); err != nil || !published {
		t.Fatalf("private binding marker = %t, %v", published, err)
	}
	forged := ports.ProcessSpec{
		Args: []string{"__hook", "agy"}, Dir: world,
		Env:     append(env, fmt.Sprintf("TMUX=%s,%d,0", server.Socket, binding.Server.PID), "TMUX_PANE="+pane.PaneID),
		Timeout: 3 * time.Second, MaxOut: 4096,
	}
	for _, binary := range []string{launcher, native} {
		if binary == "" {
			continue
		}
		forged.Path = binary
		forged.Stdin = []byte(`{"conversationId":"agy-fixture-session","hookEventName":"SessionStart"}`)
		forgedAt := hookNowMs()
		run, err := clitest.RunSpec(ctx, forged)
		if err != nil || run.ExitCode != 0 || string(run.Stdout) != "{}" {
			t.Fatalf("forged callback: %+v, %v", run, err)
		}
		before := assertAgyStartRefusal(t, ctx, db, string(run.Stderr), "private_process_unverified", forgedAt)
		forged.Stdin = []byte(`{"conversationId":"another-session","invocationNum":1}`)
		run, err = clitest.RunSpec(ctx, forged)
		if err != nil || run.ExitCode != 0 || string(run.Stdout) != "{}" {
			t.Fatalf("forged prompt: %+v, %v", run, err)
		}
		after := assertAgyStartRefusal(t, ctx, db, string(run.Stderr), "private_process_unverified", forgedAt)
		if after != before {
			t.Fatalf("forged prompt changed the existing refusal: %s to %s", before, after)
		}
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM identity_session_preferences").Scan(&count); err != nil || count != 0 {
		t.Fatalf("forged callback wrote %d preference rows: %v", count, err)
	}

	type result struct{ output, binding, prefs, modelDocument string }
	run := func(stage string) result {
		t.Helper()
		start := hookNowMs()
		send(stage)
		got := result{output: readStage(stage)}
		if !strings.HasPrefix(got.output, `{"injectSteps":[{"systemMessage":{"systemMessage":`) ||
			!strings.Contains(got.output, string(identity.ID)) {
			t.Fatalf("%s context = %q", stage, got.output)
		}
		if err := db.QueryRowContext(ctx, `SELECT json_array(id,identity_id,transport,pane_id,server_id,socket_path,
			server_pid,server_start_time,pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state,last_transition,
			runtime_pid,runtime_start_identity,observed_provider_session_id,launch_owner_pid,launch_owner_start_identity,
			runtime_start_refusal,plain_program) FROM bindings WHERE id=?`, binding.ID).Scan(&got.binding); err != nil {
			t.Fatal(err)
		}
		var stamp uint64
		if err := db.QueryRowContext(ctx, `SELECT json_array(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,
			driver_state_version,stale_at_ms,resume_pending_at_ms,channel), driver_state,
			json_extract(driver_state,'$.observed.observedAtMs') FROM identity_session_preferences WHERE identity_id=?`, identity.ID).
			Scan(&got.prefs, &got.modelDocument, &stamp); err != nil || stamp < start || stamp > hookNowMs() {
			t.Fatalf("%s preferences = %q, timestamp = %d, %v", stage, got.prefs, stamp, err)
		}
		// The same live process is used by both binaries. Only the wall-clock
		// observation differs, so compare the rest of the persisted JSON bytes.
		stampToken := fmt.Sprintf(`"observedAtMs":%d`, stamp)
		if strings.Count(got.modelDocument, stampToken) != 1 {
			t.Fatalf("%s stored observation bytes = %q", stage, got.modelDocument)
		}
		got.modelDocument = strings.Replace(got.modelDocument, stampToken, `"observedAtMs":0`, 1)
		return got
	}
	got := run("startup")
	if !strings.Contains(got.binding, `"running","started"`) ||
		!strings.Contains(got.prefs, `"agy","agy","default","agy-fixture-session"`) ||
		got.modelDocument != `{"model":"gemini-2.5-pro-high","observed":{"model":"gemini-2.5-pro-high","observedAtMs":0}}` {
		t.Fatalf("started binding = %s, preferences = %s, model = %s", got.binding, got.prefs, got.modelDocument)
	}
	// The worker already owns a live binding. A delivered request is also
	// unread, so both the prompt text effect and ephemeral count are visible.
	const message = "hello agy"
	const request = "req_22222222-2222-4222-8222-222222222222"
	seedPrompt := func() {
		preparedAt := hookNowMs()
		execSQL(`INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,
		wait_active,status,inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
		message_text,message_bytes,message_expires_at_ms,wake_state,recipient_attention_revision)
		VALUES ('33333333-3333-4333-8333-333333333333',?,'inbox',?,0,'queued',0,0,?,?,?,?,?,?,'sent',1)`,
			request, identity.ID, preparedAt, preparedAt+60_000, preparedAt+60_000, message, len(message), preparedAt+60_000)
	}
	seedPrompt()
	type promptSnapshot struct {
		Output, State, Batches, Inputs, Turns, Wakes string
	}
	promptRun := func(prefix string) []promptSnapshot {
		t.Helper()
		var results []promptSnapshot
		expected := fmt.Sprintf(`{"injectSteps":[{"ephemeralMessage":"Incoming X items: 1 unacknowledged; pull with %s inbox --identity '%s' --json\n"}]}`,
			flavor.Binary, identity.ID)
		for _, stage := range []string{"first", "foreign", "later-noop", "promptless", "later-waiting"} {
			if stage == "later-waiting" {
				execSQL("UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state','waiting') WHERE identity_id=?", identity.ID)
			}
			var beforeCursor uint64
			if err := db.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&beforeCursor); err != nil {
				t.Fatal(err)
			}
			name := prefix + stage
			send(name)
			snapshot := promptSnapshot{Output: readStage(name)}
			want := expected
			if stage == "foreign" {
				want = "{}"
			}
			if snapshot.Output != want {
				t.Fatalf("%s output = %q, want %q", name, snapshot.Output, want)
			}
			for _, row := range []struct {
				query string
				out   *string
			}{
				{`SELECT json_array(driver_state_version,json_replace(driver_state,'$.activity.sinceMs',0,
					'$.activity.lastActivityMs',0,'$.observed.observedAtMs',0)) FROM identity_session_preferences`, &snapshot.State},
				{`SELECT json_group_array(json_array(driver,session_id,runtime_pid,runtime_start,provider_turn,
					closed_ms IS NULL,kept_owner_identity_id)) FROM
					(SELECT * FROM capture_batches ORDER BY closed_ms IS NULL,created_ms,id)`, &snapshot.Batches},
				{`SELECT json_group_array(json_array(request_id,source,delivery,
					(SELECT closed_ms IS NULL FROM capture_batches b WHERE b.id=e.batch_id))) FROM
					(SELECT * FROM capture_entries ORDER BY sequence) e`, &snapshot.Inputs},
				{`SELECT json_group_array(json_array(request_id,ended_ms IS NULL)) FROM request_turns`, &snapshot.Turns},
				{`SELECT json_group_array(json_array(ended_ms IS NULL,baseline,measured)) FROM wake_turns`, &snapshot.Wakes},
			} {
				if err := db.QueryRowContext(ctx, row.query).Scan(row.out); err != nil {
					t.Fatalf("%s projection: %v", name, err)
				}
			}
			if stage == "foreign" || stage == "later-noop" {
				var afterCursor uint64
				if err := db.QueryRowContext(ctx, "SELECT value FROM change_cursor WHERE id=1").Scan(&afterCursor); err != nil ||
					afterCursor != beforeCursor {
					t.Fatalf("%s changed the cursor %d to %d: %v", name, beforeCursor, afterCursor, err)
				}
				previous := results[len(results)-1]
				previous.Output = snapshot.Output
				if snapshot != previous {
					t.Fatalf("%s changed rows: %+v, prior %+v", name, snapshot, previous)
				}
			}
			results = append(results, snapshot)
		}
		if first, last := results[0], results[len(results)-1]; !strings.Contains(first.State, `"state":"working"`) ||
			first.Turns != `[["`+request+`",1]]` || first.Wakes != `[[1,null,0]]` ||
			first.Inputs != `[["`+request+`","incoming","delivered",1]]` ||
			!strings.Contains(last.State, `"model":"claude-opus-4-6"`) ||
			!strings.Contains(last.Batches, `null,0,null],["agy"`) ||
			last.Wakes != first.Wakes || last.Turns != first.Turns ||
			last.Inputs != `[["`+request+`","incoming","delivered",0]]` {
			t.Fatalf("first invocation or later boundary = %+v", results)
		}
		return results
	}
	prompts := promptRun("")
	type stopSnapshot struct {
		Phase, Model, Finals, Turns, Wakes string
		OpenBatches, Receipts              int
	}
	stopsRun := func(prefix, binary string) []stopSnapshot {
		t.Helper()
		config := filepath.Join(world, ".gemini", "config", "hooks.json")
		if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
			t.Fatal(err)
		}
		command := "'" + strings.ReplaceAll(binary, "'", "'\\''") + "' __hook agy"
		hooks := fmt.Sprintf(`{"tmt":{"Stop":[{"type":"command","command":%q,"timeout":3}]}}`, command)
		if err := os.WriteFile(config, []byte(hooks), 0600); err != nil {
			t.Fatal(err)
		}
		var results []stopSnapshot
		for _, stage := range []string{"stop-activity-owned", "stop-activity", "stop-final", "stop-repeat",
			"stop-continued", "stop-continued-again", "before-interrupt", "stop-interrupt", "stop-interrupt-repeat"} {
			name := prefix + stage
			send(name)
			got := readStage(name)
			if stage != "before-interrupt" && got != "{}" {
				t.Fatalf("%s output = %q, want empty provider object", name, got)
			}
			if stage == "stop-activity-owned" {
				if err := os.Remove(config); err != nil {
					t.Fatal(err)
				}
			} else {
				waitPrivateHookCaptures(t, ctx, root)
				waitForPrivateFake(t, ctx, func() (bool, error) {
					logs, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log"))
					return len(logs) == 0, err
				})
			}
			var snap stopSnapshot
			for _, row := range []struct {
				query string
				out   any
			}{
				{"SELECT json_extract(driver_state,'$.activity.state') FROM identity_session_preferences", &snap.Phase},
				{"SELECT json_extract(driver_state,'$.observed.model') FROM identity_session_preferences", &snap.Model},
				{"SELECT json_group_array(text) FROM (SELECT text FROM recent_responses ORDER BY sequence)", &snap.Finals},
				{"SELECT json_group_array(ended_ms IS NOT NULL) FROM request_turns", &snap.Turns},
				{"SELECT json_group_array(ended_ms IS NOT NULL) FROM wake_turns", &snap.Wakes},
				{"SELECT count(*) FROM capture_batches WHERE closed_ms IS NULL", &snap.OpenBatches},
				{"SELECT count(*) FROM hook_capture_receipts", &snap.Receipts},
			} {
				if err := db.QueryRowContext(ctx, row.query).Scan(row.out); err != nil {
					t.Fatalf("%s trace: %v", name, err)
				}
			}
			results = append(results, snap)
			if stage == "stop-activity" {
				// A same-batch late final still settles the exact current turn
				// even when the earlier activity-only observer already idled it.
				execSQL("UPDATE request_turns SET ended_ms=NULL WHERE request_id=?", request)
				execSQL("UPDATE wake_turns SET ended_ms=NULL WHERE identity_id=?", identity.ID)
			}
		}
		for i, want := range []struct {
			phase, finals, turns  string
			openBatches, receipts int
		}{
			{"working", `[]`, "[0]", 1, 0},
			{"idle", `[]`, "[1]", 1, 1},
			{"idle", `["ordinary final"]`, "[1]", 1, 2},
			{"idle", `["ordinary final"]`, "[1]", 1, 3},
			{"idle", `["ordinary final","continued final"]`, "[1]", 1, 4},
			{"idle", `["ordinary final","continued final","later continuation"]`, "[1]", 1, 5},
			{"working", `["ordinary final","continued final","later continuation"]`, "[1]", 1, 5},
			{"idle", `["ordinary final","continued final","later continuation"]`, "[1]", 0, 6},
			{"idle", `["ordinary final","continued final","later continuation"]`, "[1]", 0, 6},
		} {
			snap := results[i]
			if snap.Phase != want.phase || snap.Finals != want.finals || snap.Turns != want.turns ||
				snap.Wakes != want.turns || snap.OpenBatches != want.openBatches || snap.Receipts != want.receipts {
				t.Fatalf("%s Stop step %d = %+v, want %+v", prefix, i, snap, want)
			}
		}
		var claims int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM focus_checklists").Scan(&claims); err != nil || claims != 0 {
			t.Fatalf("ordinary Stop produced %d Digest claims: %v", claims, err)
		}
		if results[4].Model != "gemini-next" {
			t.Fatalf("continuation did not retain concrete model: %+v", results[4])
		}
		return results
	}
	stops := stopsRun("", launcher)
	type toolSnapshot struct {
		Phase, Rows string
		Visible     int
	}
	toolsRun := func(prefix, executable string) []toolSnapshot {
		t.Helper()
		var out []toolSnapshot
		for _, stage := range []string{"tool-idle", "tool-before", "tool-invalid", "tool-foreign", "tool-pre", "tool-replay",
			"tool-post", "tool-form-failure", "tool-recover"} {
			if stage == "tool-replay" {
				execSQL("UPDATE provider_forms SET sent_ms=opened_ms WHERE binding_id=?", binding.ID)
			}
			if stage == "tool-form-failure" {
				execSQL(`CREATE TRIGGER fail_gy_form BEFORE INSERT ON provider_forms BEGIN SELECT RAISE(ABORT,'fixture form error'); END`)
			}
			name := prefix + stage
			send(name)
			if got := readStage(name); stage != "tool-before" && got != "{}" {
				t.Fatalf("%s output = %q, want empty provider object", name, got)
			}
			if stage == "tool-form-failure" {
				execSQL("DROP TRIGGER fail_gy_form")
			}
			var snapshot toolSnapshot
			if err := db.QueryRowContext(ctx, "SELECT json_extract(driver_state,'$.activity.state') FROM identity_session_preferences").Scan(&snapshot.Phase); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRowContext(ctx, `SELECT json_group_array(json_array(kind,document,provider_session,provider_version,sent_ms IS NOT NULL))
				FROM (SELECT * FROM provider_forms ORDER BY opened_ms,form_id)`).Scan(&snapshot.Rows); err != nil {
				t.Fatal(err)
			}
			apiResult, err := clitest.RunSpec(ctx, ports.ProcessSpec{
				Path: executable, Args: []string{"api"}, Dir: world, Env: env,
				Stdin: []byte(`{"version":1,"operation":"forms.list","input":{}}`), Timeout: 3 * time.Second, MaxOut: 8192,
			})
			var listed struct {
				Forms []map[string]any `json:"forms"`
			}
			if err != nil || apiResult.ExitCode != 0 || apiResult.Truncated ||
				json.Unmarshal(apiResult.Stdout, &listed) != nil || listed.Forms == nil {
				t.Fatalf("%s forms.list = %s (%v)", name, apiResult.Stdout, err)
			}
			snapshot.Visible = len(listed.Forms)
			for _, form := range listed.Forms {
				if _, correlated := form["toolUseId"]; correlated || form["answerable"] != false || form["answerIn"] != "terminal" {
					t.Fatalf("%s unexpectedly exposed correlation or client keys: %v", name, form)
				}
			}
			out = append(out, snapshot)
		}
		for i, want := range []struct {
			phase string
			text  string
			shown int
		}{
			{"idle", "", 0}, {"working", "", 0}, {"working", "", 0}, {"working", "", 0},
			{"waiting", "First question?", 1}, {"waiting", "First question?", 1}, {"working", "First question?", 0},
			{"waiting", "First question?", 0}, {"waiting", "Next question?", 1},
		} {
			snap := out[i]
			if snap.Phase != want.phase || snap.Visible != want.shown ||
				want.text == "" && snap.Rows != "[]" ||
				want.text != "" && !strings.Contains(snap.Rows, want.text) {
				t.Fatalf("%s tool %d = %+v, want %+v", prefix, i, snap, want)
			}
		}
		sent := strings.Replace(out[4].Rows, ",0]]", ",1]]", 1)
		if out[5].Rows != sent || out[6].Rows != sent || out[7].Rows != sent ||
			strings.Contains(out[8].Rows, "First question?") {
			t.Fatalf("replay, failed writer or prune changed the wrong form rows: %+v", out)
		}
		return out
	}
	tools := toolsRun("", launcher)
	if native != "" {
		execSQL(`UPDATE bindings SET runtime_state='unknown',last_transition=NULL,runtime_pid=NULL,runtime_start_identity=NULL,
			observed_provider_session_id=NULL WHERE id=?`, binding.ID)
		execSQL("DELETE FROM identity_session_preferences WHERE identity_id=?", identity.ID)
		execSQL("DELETE FROM provider_forms WHERE binding_id=?", binding.ID)
		execSQL("DELETE FROM hook_capture_receipts WHERE identity_id=?", identity.ID)
		execSQL("DELETE FROM capture_entries WHERE identity_id=?", identity.ID)
		execSQL("DELETE FROM recent_responses WHERE identity_id=?", identity.ID)
		execSQL("DELETE FROM capture_batches WHERE identity_id=?", identity.ID)
		execSQL("DELETE FROM request_turns WHERE request_id=?", request)
		execSQL("DELETE FROM wake_turns WHERE identity_id=?", identity.ID)
		execSQL("DELETE FROM request_attempts WHERE request_id=?", request)
		want := run("native-startup")
		if got != want {
			t.Fatalf("Go startup = %+v\nnative startup = %+v", got, want)
		}
		seedPrompt()
		if nativePrompts := promptRun("native-"); !slices.Equal(nativePrompts, prompts) {
			t.Fatalf("Go PreInvocation = %+v\nnative = %+v", prompts, nativePrompts)
		}
		if nativeStops := stopsRun("native-", native); !slices.Equal(nativeStops, stops) {
			t.Fatalf("Go Stop = %+v\nnative = %+v", stops, nativeStops)
		}
		if nativeTools := toolsRun("native-", native); !slices.Equal(nativeTools, tools) {
			t.Fatalf("Go tools = %+v\nnative = %+v", tools, nativeTools)
		}
		t.Log("native startup, PreInvocation, Stop and tool/form output and rows matched")
	} else {
		t.Log("native pair not run: nativecompat and configured native oracle required")
	}
	send("quit")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return strings.Contains(server.Run("capture-pane", "-p", "-t", pane.PaneID), "fixture-agy-exit=0\n"), nil
	})
}

func TestAgyPromptContextKeepsNativeExtensionQuotesAndBounds(t *testing.T) {
	item := exthooks.ContextContribution{Extension: "fixture", Summary: "line\nnext\u2028<value>"}
	contents := boundedPromptContext(core.CallerContextSnapshot{}, []exthooks.ContextContribution{item})
	if contents != "Extension fixture (informational): \"line\\nnext\u2028<value>\"\n" {
		t.Fatalf("native prompt context = %q", contents)
	}
	var items []exthooks.ContextContribution
	for range 10 {
		items = append(items, exthooks.ContextContribution{Extension: "fixture", Summary: strings.Repeat("世界", 100)})
	}
	contents = boundedPromptContext(core.CallerContextSnapshot{}, items)
	if !strings.HasSuffix(contents, "Context shortened to the output limit.\n") || len(contents) > hookContextLimit {
		t.Fatalf("bounded prompt context has %d bytes", len(contents))
	}
}

func TestPrivateAgyInitialPromptAdoptionMatchesNative(t *testing.T) {
	checkPrivateAgyAdoptionFixtures(t, []agyAdoptionFixture{
		{name: "child first"},
		{name: "exec pane first", execPane: true, preferred: new("codex"), channel: new(false)},
		{name: "promptless", preferred: new("codex"), channel: new(true)},
		{name: "later"},
		{name: "failed prompt", preferred: new("codex"), channel: new(false)},
		{name: "remembered resume", remembered: true, preferred: new("codex"), channel: new(true)},
		{name: "remembered resume with failed prompt", remembered: true, preferred: new("agy"), channel: new(false)},
		{name: "remembered later invocation", remembered: true, preferred: new("agy"), channel: new(false)},
		{name: "remembered pane process", remembered: true, execPane: true, preferred: new("agy")},
		{name: "plain exec first prompt with matching remembered thread", execPane: true,
			plainPrompt: &agyPlainPromptFixture{stage: "adopt-first", remembered: "agy-fixture-session"}},
		{name: "plain exec first prompt with no remembered thread", execPane: true,
			plainPrompt: &agyPlainPromptFixture{stage: "adopt-first"}},
		{name: "plain exec later prompt with matching remembered thread", execPane: true,
			plainPrompt: &agyPlainPromptFixture{stage: "adopt-later", remembered: "agy-fixture-session"}},
		{name: "plain exec first prompt with wrong remembered thread", execPane: true,
			plainPrompt: &agyPlainPromptFixture{stage: "adopt-first", remembered: "other-session"}},
		{name: "driver mismatch before pane process", execPane: true, preferred: new("codex"), refusal: "driver_mismatch"},
		{name: "replace gone with SessionStart", replacement: &agyReplacementFixture{old: "gone", callback: "startup", want: "started"}},
		{name: "replace reused PID with first prompt", replacement: &agyReplacementFixture{old: "reused", callback: "adopt-first", want: "resumed"}},
		{name: "replace live Ended with SessionStart", replacement: &agyReplacementFixture{old: "ended", callback: "startup", want: "started"}},
		{name: "refuse live Running replacement", replacement: &agyReplacementFixture{old: "live", callback: "startup"}},
		{name: "refuse suspended replacement", replacement: &agyReplacementFixture{old: "suspended", callback: "startup"}},
		{name: "refuse live incumbent at remembered prompt", replacement: &agyReplacementFixture{old: "live", callback: "adopt-first"}},
		{name: "refresh same Agy session", replacement: &agyReplacementFixture{old: "same-running", callback: "startup", want: "started"}},
		{name: "refuse conflicting same Agy session", replacement: &agyReplacementFixture{old: "same-conflict", callback: "startup"}},
		{name: "turn over same Agy incarnation", replacement: &agyReplacementFixture{old: "same-turnover", callback: "startup", want: "started"}},
		{name: "refuse ended incarnation at SessionStart", replacement: &agyReplacementFixture{old: "same-ended", callback: "startup"}},
		{name: "replacement survives failed prompt", replacement: &agyReplacementFixture{old: "gone", callback: "adopt-first", want: "resumed", failPrompt: true}},
		{name: "child Stop", stop: "adopt-stop", preferred: new("codex"), channel: new(false)},
		{name: "exec pane Stop", stop: "adopt-stop", execPane: true},
		{name: "activity-only Stop", stop: "adopt-stop-only"},
		{name: "installed observer", stop: "adopt-stop-only", skipStop: true, installStop: true},
		{name: "empty interrupt", stop: "adopt-stop-interrupt", skipStop: true},
		{name: "exec pane interrupt", stop: "adopt-stop-interrupt", execPane: true, seedTurn: true},
		{name: "missing pane marker", stop: "adopt-stop", skipStop: true, missingMarker: true},
		{name: "stored pane-start drift with intact marker", stop: "adopt-stop", stalePaneStart: true},
	})
}

func TestPrivateAgyStartupSelectionsMatchNative(t *testing.T) {
	checkPrivateAgyAdoptionFixtures(t, []agyAdoptionFixture{
		{name: "Agy starts without current selection", replacement: &agyReplacementFixture{old: "none", selection: "empty"}},
		{name: "Agy replaces without current selection", replacement: &agyReplacementFixture{old: "gone", selection: "empty"}},
		{name: "Agy restores retained selection", replacement: &agyReplacementFixture{old: "none", selection: "retained"}},
		{name: "Agy refuses another current driver despite retained selection", replacement: &agyReplacementFixture{old: "live", selection: "foreign", refusal: "driver_mismatch"}},
		{name: "Agy refuses another preferred driver despite retained selection", replacement: &agyReplacementFixture{old: "none", selection: "preferred", refusal: "driver_mismatch"}},
		{name: "Agy replaces gone plain program", replacement: &agyReplacementFixture{old: "gone", plain: true, selection: "foreign"}},
		{name: "Agy replaces live ended plain program", replacement: &agyReplacementFixture{old: "ended", plain: true, selection: "foreign"}},
		{name: "Agy refuses live plain program", replacement: &agyReplacementFixture{old: "live", plain: true, selection: "foreign", refusal: "admission_refused"}},
		{name: "Agy refuses pane process over plain program", execPane: true, replacement: &agyReplacementFixture{old: "gone", plain: true, selection: "foreign", refusal: "pane_process"}},
	})
}

func TestPrivateAgySameProcessPlainExecMatchesNative(t *testing.T) {
	checkPrivateAgyAdoptionFixtures(t, []agyAdoptionFixture{
		{name: "owned child", replacement: &agyReplacementFixture{old: "same-plain", plain: true, selection: "foreign", ownedPlain: true}},
		{name: "owned child with activity", replacement: &agyReplacementFixture{old: "same-plain", plain: true, selection: "foreign", ownedPlain: true, plainActivity: true}},
		{name: "preset failure keeps the owned start", replacement: &agyReplacementFixture{old: "same-plain", plain: true, selection: "foreign", ownedPlain: true, failPreset: true}},
		{name: "exec pane", execPane: true, replacement: &agyReplacementFixture{old: "same-plain", plain: true, selection: "foreign"}},
	})
}

func TestPrivateAgySameChildFirstPromptMatchesNative(t *testing.T) {
	var fixtures []agyAdoptionFixture
	for _, tc := range []agyFirstPromptFixture{
		{name: "ordinary", state: "running", transition: "started", ordinary: true},
		{name: "same key", state: "unknown", transition: "ended"},
		{name: "ended boundary turnover", state: "unknown", transition: "ended", different: true},
		{name: "resumed boundary turnover", state: "unknown", transition: "resumed", different: true},
		{name: "wrong boundary", state: "unknown", transition: "cleared", different: true, refusal: "admission_refused"},
		{name: "ended runtime", state: "ended", transition: "ended", refusal: "admission_refused"},
		{name: "wrong remembered key", state: "unknown", transition: "ended", foreignSession: true},
		{name: "wrong remembered driver", state: "unknown", transition: "ended", foreignDriver: true},
		{name: "later invocation", state: "unknown", transition: "ended", later: true},
		{name: "same key failed prompt", state: "unknown", transition: "ended", failPrompt: true},
		{name: "failed prompt after turnover", state: "unknown", transition: "ended", different: true, failPrompt: true},
	} {
		// Keep each case distinct while sharing the private binaries.
		fixtures = append(fixtures, agyAdoptionFixture{name: tc.name, firstPrompt: &tc})
	}
	checkPrivateAgyAdoptionFixtures(t, fixtures)
}

func checkPrivateAgyAdoptionFixtures(t *testing.T, fixtures []agyAdoptionFixture) {
	t.Helper()
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	launcher, fake := filepath.Join(world, flavor.Binary), filepath.Join(world, "agy")
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	buildPrivateFixture(t, ctx, fake, "../../test/fixtures/fakeprovider")
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			var goRows string
			t.Run("Go", func(t *testing.T) {
				goFixture := tc
				goFixture.skipStop = tc.skipStop || tc.stalePaneStart
				goRows = goFixture.run(t, ctx, world, launcher, fake)
			})
			t.Run("Rust", func(t *testing.T) {
				if !flavor.NativeCompatible || native == "" {
					t.Skip("nativecompat and configured native oracle required")
				}
				rustRows := tc.run(t, ctx, world, native, fake)
				// Each run already pins its exact stored outcome, including
				// the intentional difference for a stale stored pane start.
				if !tc.stalePaneStart && rustRows != goRows {
					t.Fatalf("unowned callback state differs\nGo:   %s\nRust: %s", goRows, rustRows)
				}
			})
		})
	}
}

type agyAdoptionFixture struct {
	name                                                           string
	execPane, remembered                                           bool
	preferred                                                      *string
	channel                                                        *bool
	stop, refusal                                                  string
	firstPrompt                                                    *agyFirstPromptFixture
	plainPrompt                                                    *agyPlainPromptFixture
	replacement                                                    *agyReplacementFixture
	skipStop, installStop, seedTurn, missingMarker, stalePaneStart bool
}

func (f agyAdoptionFixture) run(t *testing.T, ctx context.Context, world, executable, fake string) string {
	t.Helper()
	private := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(private, "state"))
	server := tmuxtest.Start(t)
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "config"), flavor.EnvHome+"="+root.Dir,
		"PATH="+world+":"+clitest.ToolPath)
	status := filepath.Join(private, "status")
	statusTemp := core.CommandWord(status + ".tmp")
	// Publish the exit status only after the child has exited and the status is complete.
	command := `/bin/stty -echo && agy; printf '%s\n' "$?" > ` + statusTemp +
		" && /bin/mv " + statusTemp + " " + core.CommandWord(status) + "; IFS= read -r keep"
	if f.execPane {
		command = `/bin/stty -echo && exec agy`
	}
	script := "export " + core.CommandWord("TMT_EXECUTABLE="+executable) + " " +
		core.CommandWord("TMT_GO_AGY_DIGEST_FIXTURE="+private) + " TMT_GO_AGY_RECORD_ARGV=1 TMT_GO_AGY_SPLIT_HOOK_OUTPUT=1 " +
		core.CommandWord("ANTIGRAVITY_APP_DATA_DIR="+filepath.Join(private, "agy-home")) + "; " + command
	options := append([]string{"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", "-c", private}, clitest.PaneEnvironment(t, env)...)
	// Multiple command arguments make tmux execute this shell directly. With
	// one command string it adds a shell that may remain the pane PID on Linux.
	paneID := strings.TrimSpace(server.Run(append(options, "/bin/sh", "-c", script)...))
	pane := ports.PaneRef{Server: server.Socket, PaneID: paneID}
	t.Cleanup(func() {
		if t.Failed() && !f.execPane {
			t.Logf("adoption pane: %s", strings.TrimSpace(server.Run("capture-pane", "-p", "-t", paneID)))
		}
	})
	read := func(stage string) string {
		t.Helper()
		var out []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			data, err := os.ReadFile(filepath.Join(private, stage))
			if os.IsNotExist(err) {
				if result, statusErr := os.ReadFile(status); statusErr == nil && len(result) != 0 {
					t.Fatalf("fake Antigravity exited before %s: %q", stage, result)
				}
				return false, nil
			}
			out = data
			return err == nil, err
		})
		return string(out)
	}
	send := func(stage string) {
		t.Helper()
		server.Run("send-keys", "-t", pane.PaneID, "-l", stage)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	ready := read("provider-ready")
	defer func() {
		send("quit")
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		waitForPrivateFake(t, cleanup, func() (bool, error) {
			if f.execPane {
				panes := strings.Fields(server.Run("list-panes", "-a", "-F", "#{pane_id}"))
				return !slices.Contains(panes, pane.PaneID), nil
			}
			data, err := os.ReadFile(status)
			if os.IsNotExist(err) {
				return false, nil
			}
			if err == nil && strings.TrimSpace(string(data)) != "0" {
				t.Fatalf("private fake Antigravity exit = %q", data)
			}
			return err == nil, err
		})
	}()
	var argv []string
	if err := json.Unmarshal([]byte(read("argv")), &argv); err != nil || len(argv) != 1 {
		t.Fatalf("fake provider argv = %q: %v", argv, err)
	}
	path, err := filepath.EvalSymlinks(argv[0])
	want, wantErr := filepath.EvalSymlinks(fake)
	if err != nil || wantErr != nil || path != want {
		t.Fatalf("executed %q, expected private fake %q: %v / %v", path, want, err, wantErr)
	}
	if _, err := host.EnsureServerID(ctx, pane.Server); err != nil {
		t.Fatal(err)
	}
	probe, err := host.ProbeBinding(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Panes[0].Incarnation == nil {
		t.Fatalf("private adoption pane = %+v: %v", probe, err)
	}
	paneProcess := probe.Panes[0]
	if (fmt.Sprint(paneProcess.PID) == ready) != f.execPane {
		t.Fatalf("fixture pane PID %d, provider %s, exec=%t", paneProcess.PID, ready, f.execPane)
	}

	const member core.IdentityID = "44444444-4444-4444-8444-444444444444"
	identity := core.Identity{ID: member, Name: "Worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "77777777-7777-4777-8777-777777777777", IdentityID: member,
		Server: probe.Server, PaneID: pane.PaneID, PanePID: paneProcess.PID, PaneIncarnation: paneProcess.Incarnation}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error { return tx.Identities().Insert(identity, hookNowMs()) }); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	write := func(stmt string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	write("PRAGMA busy_timeout=1000")
	write(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
		pane_pid,pane_incarnation,bound_at,last_verified_at) VALUES (?,?,'tmux',?,?,?,?,?,?,?,'2100','2100')`,
		binding.ID, member, pane.PaneID, binding.Server.ID, binding.Server.Socket, binding.Server.PID,
		binding.Server.StartTime, binding.PanePID, *binding.PaneIncarnation)
	if published, err := host.PublishBinding(ctx, binding, identity); err != nil || !published {
		t.Fatalf("private named pane marker = %t: %v", published, err)
	}
	callback := func(stage string) string {
		t.Helper()
		send(stage)
		return read(stage)
	}
	if f.plainPrompt != nil {
		return f.plainPrompt.run(t, ctx, binding, db, callback, read, write)
	}
	if f.execPane && (f.replacement == nil || !f.replacement.plain) {
		var runtimePID, session *string
		since := hookNowMs()
		if out := callback("adopt-session-start"); out != "{}" {
			t.Fatalf("SessionStart admitted the pane process: %q", out)
		}
		assertAgyStartRefusal(t, ctx, db, read("adopt-session-start-stderr"), "pane_process", since)
		if err := db.QueryRowContext(ctx, "SELECT runtime_pid,observed_provider_session_id FROM bindings").Scan(&runtimePID, &session); err != nil ||
			runtimePID != nil || session != nil {
			t.Fatalf("SessionStart wrote pane runtime %v, session %v: %v", runtimePID, session, err)
		}
		// Native can record a refusal diagnostic. Each adoption fixture starts
		// from the default binding that adopt_initial_session requires.
		write("UPDATE bindings SET runtime_start_refusal=NULL WHERE id=?", binding.ID)
	}
	if f.firstPrompt != nil {
		var pid int
		if _, err := fmt.Sscan(ready, &pid); err != nil {
			t.Fatal(err)
		}
		observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
		if err != nil || observed.State != runtime.Alive || !observed.Incarnation.Valid() {
			t.Fatalf("private Agy child = %+v, %v", observed, err)
		}
		return f.firstPrompt.run(t, ctx, binding, db, observed.Incarnation, callback, read, write)
	}
	if f.replacement != nil {
		return f.replacement.run(t, ctx, server, host.ProbeBinding, binding, db, ready, callback, read, write)
	}
	if f.remembered {
		write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel,remembered_harness,
			runtime_mode,provider_session_id,stale_at_ms,resume_pending_at_ms)
			VALUES (?,?,?,'agy','default','agy-fixture-session',1,2)`, member, f.preferred, f.channel)
		if !f.execPane {
			write(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
				VALUES ('prior',?,?,'agy','agy-fixture-session',123,'prior',?)`, member, binding.ID, hookNowMs())
		}
	} else if f.preferred != nil {
		write("INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel) VALUES (?,?,?)", member, f.preferred, f.channel)
	}

	if f.refusal != "" {
		since := hookNowMs()
		if out := callback("refuse-start"); out != "{}" {
			t.Fatalf("wrong-driver startup returned %q", out)
		}
		assertAgyStartRefusal(t, ctx, db, read("refuse-start-stderr"), f.refusal, since)
		return f.refusal
	}
	if f.stop != "" {
		if f.stalePaneStart {
			write("UPDATE bindings SET pane_incarnation=? WHERE id=?", *binding.PaneIncarnation+"-fixture-drift", binding.ID)
		}
		if f.missingMarker {
			if cleared, err := host.ClearBinding(ctx, binding, identity); err != nil || !cleared {
				t.Fatalf("clear fixture marker = %t: %v", cleared, err)
			}
		}
		if f.installStop {
			config := filepath.Join(private, "home", ".gemini", "config", "hooks.json")
			if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
				t.Fatal(err)
			}
			command := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "' __hook agy"
			hooks := fmt.Sprintf(`{"tmt":{"Stop":[{"type":"command","command":%q,"timeout":3}]}}`, command)
			if err := os.WriteFile(config, []byte(hooks), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if f.seedTurn {
			if out := callback("adopt-first"); out != "{}" {
				t.Fatalf("initial turn returned unexpected context: %q", out)
			}
		}
		if out := callback(f.stop); out != "{}" {
			t.Fatalf("independent Stop returned context: %q", out)
		}
		return f.assertStopRows(t, f.waitForStopRows(t, ctx, root, db, ready))
	}
	seedAgyAdoptionIncoming(write, member)
	stage, hasTurn := "adopt-first", true
	switch f.name {
	case "promptless":
		stage = "adopt-promptless"
	case "later", "remembered later invocation":
		stage, hasTurn = "adopt-later", false
	case "failed prompt", "remembered resume with failed prompt":
		hasTurn = false
		write(`CREATE TRIGGER fail_adoption_prompt BEFORE INSERT ON capture_batches
			BEGIN SELECT RAISE(ABORT,'fixture: prompt write failed'); END`)
	}
	since := hookNowMs()
	response := callback(stage)
	if f.name == "remembered pane process" {
		assertAgyStartRefusal(t, ctx, db, read(stage+"-stderr"), "pane_process", since)
	}
	expected := fmt.Sprintf(`{"injectSteps":[{"ephemeralMessage":"Incoming X items: 1 unacknowledged; pull with %s inbox --identity '%s' --json\n"}]}`, flavor.Binary, member)
	refused := f.name == "remembered later invocation" || f.name == "remembered pane process"
	if f.remembered && hasTurn && !refused {
		if !strings.HasPrefix(response, `{"injectSteps":[{"systemMessage":{"systemMessage":`) ||
			!strings.Contains(response, "Incoming X items: 1 unacknowledged") {
			t.Fatalf("resumed lifecycle context = %q", response)
		}
		expected = response // Compare the complete encoded context with Rust.
	}
	if f.name == "failed prompt" || f.name == "remembered resume with failed prompt" || refused {
		expected = "{}"
	}
	if response != expected {
		t.Fatalf("adopted prompt output = %q, want %q", response, expected)
	}
	var rows string
	if err := db.QueryRowContext(ctx, `SELECT json_array(
		b.runtime_state,b.last_transition,b.observed_provider_session_id,COALESCE(CAST(b.runtime_pid AS TEXT)=?,0),
		b.runtime_start_identity IS NOT NULL,b.launch_owner_pid,b.launch_owner_start_identity,
		p.preferred_harness,p.channel,p.remembered_harness,p.runtime_mode,p.provider_session_id,
		p.driver_state_version,json_remove(p.driver_state,'$.activity.pid','$.activity.start','$.activity.sinceMs',
			'$.activity.lastActivityMs','$.observed.observedAtMs'),
		COALESCE(json_extract(p.driver_state,'$.activity.pid')=b.runtime_pid AND
			json_extract(p.driver_state,'$.activity.start')=b.runtime_start_identity,0),
		(SELECT COUNT(*) FROM capture_batches WHERE id<>'prior'),(SELECT COUNT(*) FROM capture_entries WHERE kind='input'),
		(SELECT closed_ms IS NOT NULL FROM capture_batches WHERE id='prior'),p.stale_at_ms,p.resume_pending_at_ms)
		FROM bindings b JOIN identity_session_preferences p ON p.identity_id=b.identity_id`, ready).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	pref, _ := json.Marshal(f.preferred)
	channel := "null"
	if f.channel != nil {
		channel = "0"
		if *f.channel {
			channel = "1"
		}
	}
	prefix := `["running","started","agy-fixture-session",1,1,null,null,` + string(pref) + "," + channel +
		`,"agy","default","agy-fixture-session",`
	suffix := "null,null,0,0,0,null,null,null]"
	if hasTurn {
		inputs := 1
		if f.name == "promptless" {
			inputs = 0
		}
		suffix = fmt.Sprintf(`5,{"activity":{"session":"agy-fixture-session","state":"working","turn":null},"observed":{"model":"gemini-2.5-pro-high"}},1,1,%d,null,null,null]`, inputs)
	}
	if f.remembered {
		prefix = `["running","resumed","agy-fixture-session",1,1,null,null,"agy",` + channel +
			`,"agy","default","agy-fixture-session",`
		switch {
		case refused:
			prefix = `["unknown",null,null,0,0,null,null,` + string(pref) + "," + channel +
				`,"agy","default","agy-fixture-session",`
			suffix = "null,null,0,0,0,0,1,2]"
			if f.execPane {
				suffix = "null,null,0,0,0,null,1,2]"
			}
		case hasTurn:
			prefix = `["running","resumed","agy-fixture-session",1,1,null,null,"agy",null,"agy","default","agy-fixture-session",`
			suffix = `5,{"model":"gemini-2.5-pro-high","activity":{"session":"agy-fixture-session","state":"working","turn":null},"observed":{"model":"gemini-2.5-pro-high"}},1,1,1,1,null,null]`
		default:
			suffix = `5,{"model":"gemini-2.5-pro-high","observed":{"model":"gemini-2.5-pro-high"}},0,0,0,1,null,null]`
		}
	}
	if rows != prefix+suffix {
		t.Fatalf("adopted rows = %s, want %s", rows, prefix+suffix)
	}
	if f.remembered && hasTurn && !refused {
		replay := callback("adopt-repeat")
		if !strings.HasPrefix(replay, `{"injectSteps":[{"ephemeralMessage":`) {
			t.Fatalf("already admitted prompt returned %q", replay)
		}
		return response + "\n" + rows + "\n" + replay
	}
	return response + "\n" + rows
}

func seedAgyAdoptionIncoming(write func(string, ...any), member core.IdentityID) {
	now := hookNowMs()
	write(`INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,
		wait_active,status,inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
		message_text,message_bytes,message_expires_at_ms,wake_state,recipient_attention_revision)
		VALUES ('33333333-3333-4333-8333-333333333333','req_22222222-2222-4222-8222-222222222222',
		'inbox',?,0,'queued',0,0,?,?,?,?,?,?,'sent',1)`,
		member, now, now+60_000, now+60_000, "hello agy", 9, now+60_000)
}

type agyPlainPromptFixture struct {
	stage, remembered string
}

func (p agyPlainPromptFixture) run(t *testing.T, ctx context.Context, binding core.Binding, db *sql.DB,
	callback, read func(string) string, write func(string, ...any),
) string {
	t.Helper()
	const session = "agy-fixture-session"
	// The live Agy is the pane shell's exact post-exec incarnation, while
	// Core still remembers that incarnation as a sessionless plain shell.
	write(`UPDATE bindings SET runtime_state='running',last_transition='started',runtime_pid=?,
		runtime_start_identity=?,plain_program='sh' WHERE id=?`, binding.PanePID, *binding.PaneIncarnation, binding.ID)
	if p.remembered != "" {
		write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel,remembered_harness,
			runtime_mode,provider_session_id,stale_at_ms,resume_pending_at_ms)
			VALUES (?,'agy',0,'agy','default',?,1,2)`, binding.IdentityID, p.remembered)
	}
	seedAgyAdoptionIncoming(write, binding.IdentityID)

	snapshot := func() (rows, refusal string) {
		t.Helper()
		if err := db.QueryRowContext(ctx, `SELECT json_array(
			b.runtime_state,b.last_transition,b.plain_program,
			COALESCE(b.runtime_pid=?,0),COALESCE(b.runtime_start_identity=?,0),
			b.observed_provider_session_id,b.launch_owner_pid,b.launch_owner_start_identity,
			CASE WHEN p.identity_id IS NOT NULL THEN json_array(
				p.preferred_harness,p.channel,p.remembered_harness,p.runtime_mode,p.provider_session_id,
				p.driver_state_version,p.driver_state,p.stale_at_ms,p.resume_pending_at_ms) END,
			(SELECT COUNT(*) FROM identity_resume_records WHERE identity_id=b.identity_id),
			(SELECT COUNT(*) FROM request_turns),
			(SELECT COUNT(*) FROM wake_turns WHERE identity_id=b.identity_id),
			(SELECT COUNT(*) FROM capture_batches WHERE identity_id=b.identity_id),
			(SELECT COUNT(*) FROM capture_entries WHERE identity_id=b.identity_id),
			(SELECT COUNT(*) FROM hook_capture_receipts),
			(SELECT COUNT(*) FROM recent_responses WHERE identity_id=b.identity_id)),
			COALESCE(json_remove(b.runtime_start_refusal,'$.atMs'),'null')
			FROM bindings b LEFT JOIN identity_session_preferences p USING(identity_id) WHERE b.id=?`,
			binding.PanePID, *binding.PaneIncarnation, binding.ID).Scan(&rows, &refusal); err != nil {
			t.Fatal(err)
		}
		return rows, refusal
	}
	before, initialRefusal := snapshot()
	if !strings.HasPrefix(before, `["running","started","sh",1,1,null,null,null,`) || initialRefusal != "null" {
		t.Fatalf("plain-exec precondition: rows=%s refusal=%s", before, initialRefusal)
	}
	since := hookNowMs()
	out, diagnostics := callback(p.stage), read(p.stage+"-stderr")
	after, refusal := snapshot()
	t.Logf("plain-exec %s (remembered %q): stdout=%q stderr=%q before=%s after=%s refusal=%s",
		p.stage, p.remembered, out, diagnostics, before, after, refusal)
	if after != before || out != "{}" {
		t.Errorf("plain-exec prompt changed session or capture state: %s -> %s, stdout=%q", before, after, out)
	}
	if p.stage == "adopt-first" && p.remembered == session {
		// Native invokes the Resumed lifecycle fallback, but a running,
		// sessionless plain runtime has no owner for name_launch.
		assertAgyStartRefusal(t, ctx, db, diagnostics, "admission_refused", since)
	} else if refusal != "null" || diagnostics != "" {
		t.Errorf("plain-exec prompt changed refusal: row=%s stderr=%q", refusal, diagnostics)
	}
	return out + "\n" + diagnostics + "\n" + after + "\n" + refusal
}

func (f agyAdoptionFixture) stopRows(t *testing.T, ctx context.Context, db *sql.DB, ready string) string {
	t.Helper()
	rows, _, err := readAgyStopRows(ctx, db, ready, "")
	if err != nil {
		t.Fatalf("final stopRows SELECT: %v", err)
	}
	return f.assertStopRows(t, rows)
}

func (f agyAdoptionFixture) assertStopRows(t *testing.T, rows string) string {
	t.Helper()
	pref, _ := json.Marshal(f.preferred)
	channel := "null"
	if f.channel != nil {
		channel = "0"
		if *f.channel {
			channel = "1"
		}
	}
	preferences := string(pref) + "," + channel
	want := `["running","started","agy-fixture-session",1,1,null,` + preferences +
		`,"agy","default","agy-fixture-session",null,null,null,0,0,0,[["no_admitted_start",1]],`
	if f.stop == "adopt-stop" {
		want += `[["worker_error",1]]]`
	} else {
		want += `[]]`
	}
	switch {
	case f.skipStop:
		want = `["unknown",null,null,0,0,null,` + preferences + `,null,null,null,null,null,null,0,0,0,[],[]]`
	case f.seedTurn:
		want = `["running","started","agy-fixture-session",1,1,null,` + preferences +
			`,"agy","default","agy-fixture-session",5,"idle",null,1,0,0,[["committed",0]],[]]`
	}
	if rows != want {
		t.Fatalf("independent Stop rows = %s, want %s", rows, want)
	}
	return rows
}

// waitForStopRows waits for a settled fixture snapshot without replaying Stop.
func (f agyAdoptionFixture) waitForStopRows(t *testing.T, ctx context.Context, root home.Root, db *sql.DB, ready string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	var queue *storage.HookQueue
	defer func() {
		if queue != nil {
			_ = queue.Close()
		}
	}()

	wantReceipt := "no_admitted_start"
	if f.seedTurn {
		wantReceipt = "committed"
	}
	var rows string
	probe := func() (string, error) {
		if queue == nil {
			var err error
			queue, err = storage.OpenHookQueue(ctx, root, 100*time.Millisecond)
			if err != nil {
				return "queue open", err
			}
		}
		entry, err := queue.NextUncommitted(ctx, nil)
		if err != nil {
			return "queue read", err
		}
		if entry != nil {
			return "uncommitted event remains", nil
		}
		logs, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log"))
		if err != nil || len(logs) != 0 {
			return "flusher has not exited", err
		}
		snapshot, hasReceipt, err := readAgyStopRows(ctx, db, ready, wantReceipt)
		if err != nil {
			return "final stopRows SELECT", err
		}
		if !f.skipStop && !hasReceipt {
			return "missing Stop receipt " + wantReceipt, nil
		}
		rows = snapshot
		return "", nil
	}
	for {
		waiting, err := probe()
		if waiting == "" {
			return rows
		}
		// The driver's low byte is SQLite's primary result code. Only
		// SQLITE_BUSY is transient for this fixture, including extended BUSY codes.
		const sqliteBusy = 5
		var coded interface{ Code() int }
		if err != nil && (!errors.As(err, &coded) || coded.Code()&0xff != sqliteBusy) {
			t.Fatalf("fixture Stop readiness wait: %s: %v", waiting, err)
		}
		select {
		case <-ctx.Done():
			if err != nil {
				t.Fatalf("fixture Stop readiness wait: %s: %v (last read: %v)", waiting, ctx.Err(), err)
			}
			t.Fatalf("fixture Stop readiness wait: %s: %v", waiting, ctx.Err())
		case <-ticker.C:
		}
	}
}

func readAgyStopRows(ctx context.Context, db *sql.DB, ready, wantReceipt string) (string, bool, error) {
	var rows string
	var hasReceipt bool
	err := db.QueryRowContext(ctx, `SELECT json_array(b.runtime_state,b.last_transition,
		b.observed_provider_session_id,COALESCE(CAST(b.runtime_pid AS TEXT)=?,0),
		b.runtime_start_identity IS NOT NULL,b.launch_owner_pid,p.preferred_harness,p.channel,
		p.remembered_harness,p.runtime_mode,p.provider_session_id,p.driver_state_version,
		json_extract(p.driver_state,'$.activity.state'),json_extract(p.driver_state,'$.model'),
		(SELECT COUNT(*) FROM capture_batches),(SELECT COUNT(*) FROM capture_batches WHERE closed_ms IS NULL),
		(SELECT COUNT(*) FROM recent_responses),
		json((SELECT json_group_array(json_array(outcome,batch_id IS NULL)) FROM hook_capture_receipts)),
		json((SELECT json_group_array(json_array(failure,batch_id IS NULL)) FROM capture_entries WHERE kind='failure'))),
		EXISTS(SELECT 1 FROM hook_capture_receipts WHERE outcome=?)
		FROM bindings b LEFT JOIN identity_session_preferences p ON p.identity_id=b.identity_id`, ready, wantReceipt).Scan(&rows, &hasReceipt)
	return rows, hasReceipt, err
}

type agyReplacementFixture struct {
	old, callback, want              string
	failPrompt, failPreset           bool
	plain, ownedPlain, plainActivity bool
	selection, refusal               string
}

func (f agyReplacementFixture) run(t *testing.T, ctx context.Context, server *tmuxtest.Server,
	probe func(context.Context, ports.PaneRef) (core.EndpointProbe, error),
	binding core.Binding, db *sql.DB, ready string, callback, read func(string) string, write func(string, ...any),
) string {
	t.Helper()
	command := "exec /bin/cat"
	if f.old == "suspended" {
		command = "exec /bin/sh -i"
	}
	oldPane := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(server.Run(
		"new-window", "-d", "-t", "=t:", "-P", "-F", "#{pane_id}", command))}
	oldProbe, err := probe(ctx, oldPane)
	if err != nil || len(oldProbe.Panes) != 1 || oldProbe.Panes[0].Incarnation == nil {
		t.Fatalf("private incumbent pane = %+v: %v", oldProbe, err)
	}
	old := runtime.Incarnation{PID: int(oldProbe.Panes[0].PID), Start: *oldProbe.Panes[0].Incarnation}
	observer := runtime.Observer{Process: process.Runner{}}
	expectIncumbent := func(ctx context.Context, state runtime.State) {
		t.Helper()
		waitForPrivateFake(t, ctx, func() (bool, error) {
			got, err := observer.Observe(ctx, old.PID)
			return got.State == state && (state == runtime.Gone || got.Incarnation == old), err
		})
	}
	expectIncumbent(ctx, runtime.Alive)
	start, state, transition := old.Start, "running", "started"
	switch f.old {
	case "gone":
		server.Run("kill-pane", "-t", oldPane.PaneID)
		expectIncumbent(ctx, runtime.Gone)
	case "reused":
		start = "ps-v1:Mon Jan 1 00:00:00 2001"
	case "ended":
		state, transition = "unknown", "ended"
	case "suspended":
		// Stop the foreground job using the private pane's terminal. The
		// same interactive shell owns the stopped job and reaps it.
		pidPath := filepath.Join(t.TempDir(), "incumbent")
		job := `printf '%s\n' "$$" > ` + core.CommandWord(pidPath) + "; exec /bin/cat"
		server.Run("send-keys", "-t", oldPane.PaneID, "-l", "/bin/sh -c "+core.CommandWord(job))
		server.Run("send-keys", "-t", oldPane.PaneID, "Enter")
		var child runtime.Incarnation
		waitForPrivateFake(t, ctx, func() (bool, error) {
			value, err := os.ReadFile(pidPath)
			if os.IsNotExist(err) || err == nil && len(value) == 0 {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			var pid int
			if _, err := fmt.Sscan(string(value), &pid); err != nil {
				return false, err
			}
			got, err := observer.Observe(ctx, pid)
			if err == nil && got.State == runtime.Alive && got.Incarnation.Valid() {
				child = got.Incarnation
			}
			return child.Valid(), err
		})
		if child.PID == old.PID {
			t.Fatal("private suspended fixture requires a separate shell and foreground job")
		}
		old = child
		start = old.Start
		t.Cleanup(func() {
			if t.Failed() {
				t.Logf("private incumbent pane: %s", server.Run("capture-pane", "-p", "-t", oldPane.PaneID))
			}
		})
		server.Run("send-keys", "-t", oldPane.PaneID, "C-z")
		expectIncumbent(ctx, runtime.Suspended)
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			got, err := observer.Observe(cleanup, old.PID)
			if err == nil && got.Match(old) == runtime.Gone {
				return
			}
			if err != nil || got.State != runtime.Suspended || got.Incarnation != old {
				t.Errorf("private suspended incumbent changed before cleanup: %+v, %v", got, err)
				return
			}
			job := fmt.Sprintf("kill -KILL %d; wait %d", old.PID, old.PID)
			server.Run("send-keys", "-t", oldPane.PaneID, "-l", job)
			server.Run("send-keys", "-t", oldPane.PaneID, "Enter")
			expectIncumbent(cleanup, runtime.Gone)
		}()
	}
	var candidatePID int
	if _, err := fmt.Sscan(ready, &candidatePID); err != nil {
		t.Fatalf("candidate PID = %q: %v", ready, err)
	}
	candidate, err := observer.Observe(ctx, candidatePID)
	if err != nil || candidate.State != runtime.Alive || !candidate.Incarnation.Valid() {
		t.Fatalf("private Agy candidate = %+v: %v", candidate, err)
	}
	if f.selection != "" {
		return f.checkSelectionStart(t, ctx, binding, db, candidate.Incarnation, old, state, transition, callback, read, write)
	}
	same := strings.HasPrefix(f.old, "same-")
	var ownerPID any = binding.PanePID
	var ownerStart any = *binding.PaneIncarnation
	if same {
		old = candidate.Incarnation
		start = old.Start
		ownerPID, ownerStart = nil, nil
	}
	switch f.old {
	case "same-ended":
		state, transition = "ended", "ended"
	case "same-turnover":
		state, transition = "unknown", "ended"
	}
	remembered := "agy-fixture-session"
	if f.callback == "startup" && f.old != "same-running" {
		remembered = "older-agy-session"
	}
	write(`UPDATE bindings SET runtime_state=?,last_transition=?,runtime_pid=?,runtime_start_identity=?,
		observed_provider_session_id=?,launch_owner_pid=?,launch_owner_start_identity=? WHERE id=?`,
		state, transition, old.PID, start, remembered, ownerPID, ownerStart, binding.ID)
	write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel,remembered_harness,
		runtime_mode,provider_session_id,stale_at_ms,resume_pending_at_ms)
		VALUES (?,'agy',1,'agy','default',?,1,2)`, binding.IdentityID, remembered)
	write(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES ('prior',?,?,'agy',?,?,?,?)`, binding.IdentityID, binding.ID, remembered, old.PID, start, hookNowMs())
	seededAt := hookNowMs()
	write(`INSERT INTO focus_checklists(id,identity_id,attempt_token,through_sequence,state,created_at_ms,
		projection,opportunity,sealed_count,settled_at_ms)
		VALUES ('prior-continuation',?,'prior-attempt',1,'delivered',?,'full','turn_boundary',1,?)`,
		binding.IdentityID, seededAt, seededAt)
	if f.failPrompt {
		write(`CREATE TRIGGER fail_replacement_prompt BEFORE INSERT ON capture_batches
			BEGIN SELECT RAISE(ABORT,'fixture: replacement prompt write failed'); END`)
	}

	startedAt := hookNowMs()
	out := callback(f.callback)
	var continuation string
	var confirmed *uint64
	if err := db.QueryRowContext(ctx, `SELECT json_array(id,identity_id,attempt_token,through_sequence,state,
		created_at_ms=?,projection,opportunity,sealed_count,settled_at_ms=?),confirmed_at_ms
		FROM focus_checklists WHERE id='prior-continuation'`, seededAt, seededAt).Scan(&continuation, &confirmed); err != nil {
		t.Fatal(err)
	}
	wantContinuation := fmt.Sprintf(`["prior-continuation","%s","prior-attempt",1,"delivered",1,"full","turn_boundary",1,1]`, binding.IdentityID)
	wantConfirmed := f.want != "" && f.old != "same-running" || state != "running"
	if continuation != wantContinuation || !wantConfirmed && confirmed != nil ||
		wantConfirmed && (confirmed == nil || *confirmed < startedAt || *confirmed > hookNowMs()) {
		t.Fatalf("replacement continuation = %s, confirmed at %v", continuation, confirmed)
	}
	if f.want == "" {
		reason := "previous_session_live"
		switch f.old {
		case "suspended":
			reason = "previous_session_unknown"
		case "same-ended", "same-conflict":
			reason = "admission_refused"
		}
		assertAgyStartRefusal(t, ctx, db, read(f.callback+"-stderr"), reason, startedAt)
	} else {
		var wantDiagnostic string
		if f.failPrompt {
			wantDiagnostic = flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"
		}
		if diagnostic := read(f.callback + "-stderr"); diagnostic != wantDiagnostic {
			t.Fatalf("replacement diagnostic = %q, want %q", diagnostic, wantDiagnostic)
		}
	}
	wantContext := f.want != "" && !f.failPrompt
	if wantContext && !strings.HasPrefix(out, `{"injectSteps":[{"systemMessage":{"systemMessage":`) || !wantContext && out != "{}" {
		t.Fatalf("replacement context = %q, want lifecycle context=%t", out, wantContext)
	}
	var rows string
	if err := db.QueryRowContext(ctx, `SELECT json_array(b.runtime_state,b.last_transition,
		COALESCE(b.runtime_pid=? AND b.runtime_start_identity=?,0),
		b.runtime_pid=? AND b.runtime_start_identity=?,b.observed_provider_session_id,
		b.launch_owner_pid=?,b.launch_owner_start_identity=?,p.preferred_harness,p.channel,p.remembered_harness,
		p.runtime_mode,p.provider_session_id,p.stale_at_ms,p.resume_pending_at_ms,p.driver_state_version,
		json_remove(p.driver_state,'$.observed.observedAtMs','$.activity.pid','$.activity.start',
			'$.activity.sinceMs','$.activity.lastActivityMs'),
		(SELECT COUNT(*) FROM capture_batches WHERE closed_ms IS NULL),
		(SELECT COUNT(*) FROM capture_batches WHERE id='prior' AND closed_ms IS NOT NULL))
		FROM bindings b JOIN identity_session_preferences p ON p.identity_id=b.identity_id`,
		candidatePID, candidate.Incarnation.Start, old.PID, start, binding.PanePID, *binding.PaneIncarnation).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if f.want == "" {
		var sameCandidate, closedBatch int
		owner := "1,1"
		if same {
			sameCandidate, owner = 1, "null,null"
		}
		if f.old == "same-ended" {
			closedBatch = 1
		}
		want := fmt.Sprintf(`["%s","%s",%d,1,"%s",%s,"agy",1,"agy","default","%s",1,2,null,null,%d,%d]`,
			state, transition, sameCandidate, remembered, owner, remembered, 1-closedBatch, closedBatch)
		if rows != want {
			t.Fatalf("refused replacement rows = %s, want %s", rows, want)
		}
		return out + "\n" + rows
	}
	document := `{"model":"gemini-2.5-pro-high","observed":{"model":"gemini-2.5-pro-high"}}`
	open := 0
	if f.want == "resumed" && !f.failPrompt {
		document = `{"model":"gemini-2.5-pro-high","activity":{"session":"agy-fixture-session","state":"working","turn":null},"observed":{"model":"gemini-2.5-pro-high"}}`
		open = 1
	}
	var sameCandidate int
	closed := 1
	if same {
		sameCandidate = 1
	}
	if f.old == "same-running" {
		open, closed = 1, 0
	}
	want := fmt.Sprintf(`["running","%s",1,%d,"agy-fixture-session",null,null,"agy",1,"agy","default","agy-fixture-session",null,null,5,%s,%d,%d]`,
		f.want, sameCandidate, document, open, closed)
	if rows != want {
		t.Fatalf("replacement rows = %s, want %s", rows, want)
	}
	return out + "\n" + rows
}

// checkSelectionStart compares native launched(Agy) followed by remember.
// PID and start differ by fixture, so compare them to the proved process.
func (f agyReplacementFixture) checkSelectionStart(t *testing.T, ctx context.Context, binding core.Binding, db *sql.DB,
	candidate, old runtime.Incarnation, state, transition string, callback, read func(string) string, write func(string, ...any),
) string {
	t.Helper()
	const session = "agy-fixture-session"
	samePlain := f.old == "same-plain"
	var ownerPID, ownerStart any = binding.PanePID, *binding.PaneIncarnation
	if samePlain {
		old = candidate
		if !f.ownedPlain {
			ownerPID, ownerStart = nil, nil
		}
	}
	if f.old != "none" {
		var plain, previous any = nil, "old-session"
		if f.plain {
			plain, previous = "sh", nil
		}
		write(`UPDATE bindings SET runtime_state=?,last_transition=?,runtime_pid=?,runtime_start_identity=?,
			observed_provider_session_id=?,launch_owner_pid=?,launch_owner_start_identity=?,plain_program=? WHERE id=?`,
			state, transition, old.PID, old.Start, previous, ownerPID, ownerStart, plain, binding.ID)
		write(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
			VALUES ('previous',?,?,'agy','old-session',?,?,?)`, binding.IdentityID, binding.ID, old.PID, old.Start, hookNowMs())
		now := hookNowMs()
		write(`INSERT INTO focus_checklists(id,identity_id,attempt_token,through_sequence,state,created_at_ms,
			projection,opportunity,sealed_count,settled_at_ms)
			VALUES ('previous',?,'previous',1,'delivered',?,'full','turn_boundary',1,?)`, binding.IdentityID, now, now)
	}
	if samePlain {
		write(`UPDATE bindings SET runtime_start_refusal=? WHERE id=?`,
			`{"driver":"agy","session":"old-session","reason":"admission_refused","atMs":10}`, binding.ID)
	}
	if f.ownedPlain {
		write(`INSERT INTO launch_observations(binding_id,preferences_fingerprint,owner_pid,owner_start,
			driver,created_at_ms,expires_at_ms,status) VALUES (?,?,?,?,'agy',100,200,'intent')`,
			binding.ID, strings.Repeat("1", 64), ownerPID, ownerStart)
		preset := fmt.Sprintf(`{"executable":"agy","model":null,"effort":null,"env":{},"binding":%q,"owner_pid":%d,"owner_start":%q,"harness":null,"session":null}`,
			binding.ID, binding.PanePID, *binding.PaneIncarnation)
		write(`INSERT INTO identity_metadata(identity_id,key,value) VALUES (?,'resume.launch',?)`, binding.IdentityID, preset)
		if f.failPreset {
			write(`CREATE TRIGGER fail_agy_preset BEFORE UPDATE OF value ON identity_metadata
				WHEN OLD.key='resume.launch'
				BEGIN SELECT RAISE(ABORT,'fixture: preset update failed'); END`)
		}
	}
	if f.selection == "foreign" {
		write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel,remembered_harness,
			runtime_mode,provider_session_id,driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms)
			VALUES (?,'codex',1,'codex','embedded','codex-old',1,'{"model":"gpt-old"}',11,12)`, binding.IdentityID)
	}
	if f.selection == "preferred" {
		write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel)
			VALUES (?,'codex',1)`, binding.IdentityID)
	}
	if f.selection != "empty" {
		write(`INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id,
			driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms,channel)
			VALUES (?,'agy','default','agy-retained',1,'{"model":"gemini-retained"}',13,14,0)`, binding.IdentityID)
	}
	if f.plainActivity {
		document := fmt.Sprintf(`{"model":"gemini-retained","activity":{"session":"agy-retained","pid":%d,"start":%q,"state":"working","turn":null,"sinceMs":101,"lastActivityMs":102}}`,
			candidate.PID, candidate.Start)
		write("UPDATE identity_resume_records SET driver_state_version=3,driver_state=? WHERE harness='agy'", document)
	}
	write(`INSERT INTO identity_resume_records(identity_id,harness,runtime_mode,provider_session_id,
		driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms,channel)
		VALUES (?,'pi','default','pi-retained',1,'{"model":"pi-old"}',15,16,1)`, binding.IdentityID)
	snapshot := func() string {
		t.Helper()
		var rows string
		err := db.QueryRowContext(ctx, `SELECT json_array(b.runtime_state,b.last_transition,
			COALESCE(b.runtime_pid=? AND b.runtime_start_identity=?,0),b.observed_provider_session_id,
			CASE WHEN b.launch_owner_pid IS NULL THEN 1
				WHEN b.launch_owner_pid=? AND b.launch_owner_start_identity=? THEN 0 ELSE -1 END,b.plain_program,
			p.preferred_harness,p.channel,p.remembered_harness,p.runtime_mode,p.provider_session_id,
			p.driver_state_version,CASE
				WHEN json_type(p.driver_state,'$.noStartupIdle') IS NOT NULL
					THEN json_remove(p.driver_state,'$.noStartupIdle.pid','$.noStartupIdle.start') || ''
				WHEN json_type(p.driver_state,'$.activity') IS NOT NULL
					THEN json_remove(p.driver_state,'$.activity.pid','$.activity.start') || ''
				ELSE p.driver_state END,p.stale_at_ms,p.resume_pending_at_ms,
			json((SELECT json_group_array(json_array(harness,runtime_mode,provider_session_id,
				driver_state_version,driver_state,stale_at_ms,resume_pending_at_ms,channel))
				FROM (SELECT * FROM identity_resume_records ORDER BY harness))),
			(SELECT closed_ms IS NOT NULL FROM capture_batches WHERE id='previous'),
			(SELECT confirmed_at_ms IS NOT NULL FROM focus_checklists WHERE id='previous'))
			FROM bindings b LEFT JOIN identity_session_preferences p ON p.identity_id=b.identity_id`,
			candidate.PID, candidate.Start, binding.PanePID, *binding.PaneIncarnation).Scan(&rows)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	before := snapshot()
	since := hookNowMs()
	out := callback("adopt-session-start")
	after := snapshot()
	if f.refusal != "" {
		assertAgyStartRefusal(t, ctx, db, read("adopt-session-start-stderr"), f.refusal, since)
		if after != before || out != "{}" {
			t.Fatalf("Agy refusal changed coordinates or history: %s -> %s, output %s", before, after, out)
		}
		return out + "\n" + after
	}
	diagnostic := read("adopt-session-start-stderr")
	if f.failPreset {
		if want := flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"; out != "{}" || diagnostic != want {
			t.Fatalf("failed preset association = %q, stderr %q, want {} and %q", out, diagnostic, want)
		}
	} else if !strings.HasPrefix(out, `{"injectSteps":[{"systemMessage":{"systemMessage":`) || diagnostic != "" {
		t.Fatalf("Agy selection start did not return exact bound context: %q, stderr %q", out, diagnostic)
	}
	channel, document := "null", "null,null"
	if f.selection != "empty" {
		channel, document = "0", fmt.Sprintf("1,%q", `{"model":"gemini-retained"}`)
	}
	history := fmt.Sprintf(`["pi","default","pi-retained",1,%q,15,16,1]`, `{"model":"pi-old"}`)
	if f.selection == "foreign" {
		history = fmt.Sprintf(`["codex","embedded","codex-old",1,%q,11,12,1],%s`, `{"model":"gpt-old"}`, history)
	}
	closed := "1,1"
	if f.old == "none" {
		closed = "null,null"
	}
	owner := 1
	if samePlain {
		closed = "1,0"
		var cleared bool
		if err := db.QueryRowContext(ctx, "SELECT runtime_start_refusal IS NULL FROM bindings").Scan(&cleared); err != nil || !cleared {
			t.Fatalf("same-process plain start cleared refusal = %t: %v", cleared, err)
		}
	}
	if f.ownedPlain {
		owner = 0
		document = fmt.Sprintf("6,%q", `{"model":"gemini-retained","noStartupIdle":{"session":"agy-fixture-session"}}`)
		proof := "$.noStartupIdle"
		if f.plainActivity {
			document = fmt.Sprintf("3,%q", `{"model":"gemini-retained","activity":{"session":"agy-retained","state":"working","turn":null,"sinceMs":101,"lastActivityMs":102}}`)
			proof = "$.activity"
		}
		var exact bool
		err := db.QueryRowContext(ctx, `SELECT json_extract(driver_state,?)=?
			AND json_extract(driver_state,?)=? FROM identity_session_preferences`,
			proof+".pid", candidate.PID, proof+".start", candidate.Start).Scan(&exact)
		if err != nil || !exact {
			t.Fatalf("startup document matches exact runtime = %t: %v", exact, err)
		}
		var launch, preset string
		err = db.QueryRowContext(ctx, `SELECT json_array(status,driver,created_at_ms,expires_at_ms,preferences_fingerprint,
			step,reason,detail,provider_pid,provider_session) FROM launch_observations
			WHERE binding_id=? AND owner_pid=? AND owner_start=?`, binding.ID, ownerPID, ownerStart).Scan(&launch)
		if err != nil || launch != fmt.Sprintf(`["admitted","agy",100,200,%q,null,null,null,null,null]`, strings.Repeat("1", 64)) {
			t.Fatalf("exact settled launch = %s: %v", launch, err)
		}
		err = db.QueryRowContext(ctx, `SELECT json_set(value,'$.binding','binding','$.owner_pid',0,'$.owner_start','owner')
			FROM identity_metadata WHERE identity_id=? AND key='resume.launch'
			AND json_extract(value,'$.binding')=?
			AND json_extract(value,'$.owner_pid')=? AND json_extract(value,'$.owner_start')=?`,
			binding.IdentityID, binding.ID, ownerPID, ownerStart).Scan(&preset)
		wantPreset := `{"executable":"agy","model":"gemini-retained","effort":null,"env":{},"binding":"binding","owner_pid":0,"owner_start":"owner","harness":"agy","session":"agy-fixture-session"}`
		if f.failPreset {
			wantPreset = `{"executable":"agy","model":null,"effort":null,"env":{},"binding":"binding","owner_pid":0,"owner_start":"owner","harness":null,"session":null}`
		}
		if err != nil || preset != wantPreset {
			t.Fatalf("exact launch preset = %s, want %s: %v", preset, wantPreset, err)
		}
	}
	want := fmt.Sprintf(`["running","started",1,%q,%d,null,"agy",%s,"agy","default",%q,%s,null,null,[%s],%s]`,
		session, owner, channel, session, document, history, closed)
	if after != want {
		t.Fatalf("Agy selection rows = %s, want %s", after, want)
	}
	return out + "\n" + after
}

type agyFirstPromptFixture struct {
	name, state, transition, refusal                   string
	different, ordinary, foreignSession, foreignDriver bool
	later, failPrompt                                  bool
}

func (f agyFirstPromptFixture) run(t *testing.T, ctx context.Context, binding core.Binding, db *sql.DB,
	child runtime.Incarnation, callback, read func(string) string, write func(string, ...any),
) string {
	t.Helper()
	const session = "agy-fixture-session"
	old, remembered, driver, mode := session, session, "agy", "default"
	if f.different {
		old = "old-session"
	}
	if f.foreignSession {
		remembered = "other-session"
	}
	if f.foreignDriver {
		driver, mode = "codex", "embedded"
	}
	write(`UPDATE bindings SET runtime_state=?,last_transition=?,runtime_pid=?,runtime_start_identity=?,
		observed_provider_session_id=? WHERE id=?`, f.state, f.transition, child.PID, child.Start, old, binding.ID)
	write(`INSERT INTO identity_session_preferences(identity_id,preferred_harness,channel,
		remembered_harness,runtime_mode,provider_session_id,stale_at_ms,resume_pending_at_ms)
		VALUES (?,?,1,?,?,?,1,2)`, binding.IdentityID, driver, driver, mode, remembered)
	write(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES ('before-prompt',?,?,'agy',?,?,?,?)`, binding.IdentityID, binding.ID, old, child.PID, child.Start, hookNowMs())
	now := hookNowMs()
	write(`INSERT INTO focus_checklists(id,identity_id,attempt_token,through_sequence,state,created_at_ms,
		projection,opportunity,sealed_count,settled_at_ms)
		VALUES ('before-prompt',?,'before-prompt',1,'delivered',?,'full','turn_boundary',1,?)`, binding.IdentityID, now, now)
	if f.failPrompt {
		write(`CREATE TRIGGER fail_same_child_prompt BEFORE INSERT ON capture_batches
			BEGIN SELECT RAISE(ABORT,'fixture: prompt failed'); END`)
	}
	stage := "adopt-first"
	if f.later {
		stage = "adopt-later"
	}
	since := hookNowMs()
	out := callback(stage)
	if f.refusal != "" {
		assertAgyStartRefusal(t, ctx, db, read(stage+"-stderr"), f.refusal, since)
	}
	admitted := f.refusal == "" && !f.foreignSession && !f.foreignDriver && !f.later
	var rows string
	err := db.QueryRowContext(ctx, `SELECT json_array(b.runtime_state,b.last_transition,
		COALESCE(b.runtime_pid=? AND b.runtime_start_identity=?,0),b.launch_owner_pid IS NULL,
		b.observed_provider_session_id,p.remembered_harness,p.provider_session_id,p.stale_at_ms,p.resume_pending_at_ms,
		json_extract(p.driver_state,'$.model'),json_extract(p.driver_state,'$.activity.state'),
		(SELECT closed_ms IS NOT NULL FROM capture_batches WHERE id='before-prompt'),
		(SELECT count(*) FROM capture_batches WHERE id<>'before-prompt' AND closed_ms IS NULL),
		(SELECT confirmed_at_ms IS NOT NULL FROM focus_checklists WHERE id='before-prompt'))
		FROM bindings b JOIN identity_session_preferences p ON p.identity_id=b.identity_id`, child.PID, child.Start).Scan(&rows)
	if err != nil {
		t.Fatal(err)
	}
	state, transition, model, activity, stale, pending := f.state, f.transition, "null", "null", "1", "2"
	closed, newBatch, confirmed := 0, 0, 0
	if f.refusal != "" && f.state != "running" {
		closed, confirmed = 1, 1
	}
	if admitted {
		if !f.ordinary {
			state, transition, old, stale, pending = "running", "resumed", session, "null", "null"
			model = `"gemini-2.5-pro-high"`
		}
		if f.different {
			closed, confirmed = 1, 1
		}
		if !f.failPrompt {
			closed, newBatch, activity, confirmed = 1, 1, `"working"`, 1
		}
	}
	wantContext := admitted && !f.ordinary && !f.failPrompt
	if wantContext && !strings.HasPrefix(out, `{"injectSteps":[{"systemMessage":{"systemMessage":`) ||
		!wantContext && out != "{}" {
		t.Fatalf("Agy first prompt output = %q, want lifecycle context=%t", out, wantContext)
	}
	want := fmt.Sprintf(`[%q,%q,1,1,%q,%q,%q,%s,%s,%s,%s,%d,%d,%d]`,
		state, transition, old, driver, remembered, stale, pending, model, activity, closed, newBatch, confirmed)
	if rows != want {
		t.Fatalf("Agy first prompt rows = %s, want %s", rows, want)
	}
	return out + "\n" + rows
}

func assertAgyStartRefusal(t *testing.T, ctx context.Context, db *sql.DB, stderr, reason string, since uint64) string {
	t.Helper()
	if want := flavor.Binary + ": lifecycle context unavailable; continuing without context.\n"; stderr != want {
		t.Fatalf("Agy refusal stderr = %q, want %q", stderr, want)
	}
	var raw string
	var at uint64
	err := db.QueryRowContext(ctx, `SELECT runtime_start_refusal,json_extract(runtime_start_refusal,'$.atMs') FROM bindings`).Scan(&raw, &at)
	want := fmt.Sprintf(`{"driver":"agy","session":"agy-fixture-session","reason":%q,"atMs":%d}`, reason, at)
	if err != nil || raw != want || at < since || at > hookNowMs() {
		t.Fatalf("Agy refusal row = %q, %v, want %q and a current timestamp", raw, err, want)
	}
	return raw
}
