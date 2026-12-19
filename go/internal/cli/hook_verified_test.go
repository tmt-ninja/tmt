//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestVerifiedProviderTurn(t *testing.T) {
	bin := t.TempDir()
	buildPrivateFixture(t, t.Context(), filepath.Join(bin, flavor.Binary), "../../cmd/tmt")
	for _, driver := range []string{"claude", "codex", "agy"} {
		t.Run(driver, func(t *testing.T) {
			pkg := "fakeprovider"
			if driver == "claude" {
				pkg = "fakeclaude"
			}
			buildPrivateFixture(t, t.Context(), filepath.Join(bin, driver), "../../test/fixtures/"+pkg)
			changes := []string{"model", "clear", "resume", "compact", "rebind", "crash-restart"}
			if driver == "agy" {
				changes = append(changes, "zero-tools")
			} else {
				changes = append(changes, "quiet-only")
			}
			for _, change := range changes {
				t.Run(change, func(t *testing.T) { verifiedProviderTurn(t, bin, driver, change) })
			}
		})
	}
}

func verifiedProviderTurn(t *testing.T, bin, driver, change string) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	server := tmuxtest.Start(t)
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	launcher := filepath.Join(bin, flavor.Binary)
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	switch driver {
	case "codex":
		installPrivateCodexStop(t, world, launcher)
	case "claude":
		write(filepath.Join(world, "settings.json"), fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'%s' __hook claude","timeout":3}]}]}}`, launcher))
	case "agy":
		write(filepath.Join(world, ".gemini", "config", "hooks.json"), fmt.Sprintf(`{"tmt":{"Stop":[{"type":"command","command":"'%s' __hook agy","timeout":3}]}}`, launcher))
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	shell := `/bin/stty -echo
 "$1" run --save --no-channel Worker "$2"
 status=$?
 if [ "$3" = crash-restart ] && [ "$status" != 0 ]; then
   "$1" run --save --no-channel Worker "$2"
   status=$?
 fi
 printf '\nturn-exit=%s\n' "$status"
 IFS= read -r keep`
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "turn", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", shell, "fixture", launcher, filepath.Join(bin, driver), change},
			Env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, "ANTIGRAVITY_APP_DATA_DIR="+filepath.Join(world, ".gemini", "antigravity-cli"), flavor.EnvHome+"="+root.Dir, "PATH="+bin+":"+clitest.ToolPath, "TMT_EXECUTABLE="+launcher, "TMT_TEST_TURN_DIR="+world, "CODEX_HOME="+world, "CLAUDE_CONFIG_DIR="+world))}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if t.Failed() {
			t.Log(server.Run("capture-pane", "-p", "-t", pane.PaneID))
		}
	}()
	read := func() (*core.Binding, error) {
		var b *core.Binding
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			i, err := tx.Identities().FindByCanonicalName("worker")
			if err != nil || i == nil {
				return err
			}
			b, err = tx.Bindings().FindByIdentity(i.ID)
			return err
		})
		return b, err
	}
	ready := func(previous *core.ProcessIncarnation) *core.Binding {
		t.Helper()
		var b *core.Binding
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			b, err = read()
			return b != nil && b.Session.RuntimeState == "running" && b.Session.Runtime != nil && (previous == nil || *previous != *b.Session.Runtime), err
		})
		return b
	}
	send := func(step string) {
		server.Run("send-keys", "-t", pane.PaneID, "-l", step)
		server.Run("send-keys", "-t", pane.PaneID, "Enter")
	}
	stage := func(step string, body any) {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(world, step), raw, 0600); err != nil {
			t.Fatal(err)
		}
		send(step)
		waitForPrivateFake(t, ctx, func() (bool, error) {
			data, err := os.ReadFile(filepath.Join(world, step+".done"))
			if os.IsNotExist(err) {
				return false, nil
			}
			if len(data) > 0 {
				return false, fmt.Errorf("%s: %s", step, data)
			}
			return err == nil, err
		})
		waitPrivateHookCaptures(t, ctx, root)
	}
	initial := ready(nil)
	const old = "55555555-5555-4555-8555-555555555555"
	session := old
	start := func(source string) any {
		if driver == "agy" {
			return map[string]any{"conversationId": session, "hookEventName": "SessionStart", "modelName": "Gemini 2.5 Pro (High)"}
		}
		return map[string]any{"hook_event_name": "SessionStart", "session_id": session, "source": source, "model": "old-model"}
	}
	stage("start", start("startup"))
	verify := func(where string) *core.Binding {
		t.Helper()
		b, err := read()
		if err != nil || b == nil || b.Session.ProviderSessionID == nil || *b.Session.ProviderSessionID != session {
			t.Fatalf("%s: want %s, got %+v %v", where, session, b, err)
		}
		return b
	}
	verify("startup")
	switch change {
	case "model":
		session = "77777777-7777-4777-8777-777777777777"
	case "rebind":
		stage("rebind", nil)
	case "crash-restart":
		send("crash")
		ready(initial.Session.Runtime)
	case "clear", "resume", "compact":
		session = "66666666-6666-4666-8666-666666666666"
		stage("switch", start(change))
		verify(change)
	}
	prompt := map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": session, "prompt": "hello", "model": "new-model", "turn_id": "turn-one"}
	stop := map[string]any{"hook_event_name": "Stop", "session_id": session, "turn_id": "turn-one", "stop_hook_active": false, "last_assistant_message": "fixture reply"}
	if driver == "agy" {
		prompt = map[string]any{"conversationId": session, "invocationNum": 1, "lastUserInput": "hello", "modelName": "Gemini 2.5 Flash"}
		if change == "zero-tools" {
			prompt["hookEventName"] = "PreInvocation"
			prompt["invocationNum"] = 0
		}
		stop = map[string]any{"conversationId": session, "executionNum": 1, "fullyIdle": true, "finalModelOutput": "fixture reply"}
	}
	stage("prompt", prompt)
	b := verify("prompt")
	if change == "rebind" && (b.ID == initial.ID || b.Session.Runtime == nil || *b.Session.Runtime != *initial.Session.Runtime) {
		t.Fatal("expected new binding on original process")
	}
	id := b.IdentityID
	check := func(phase core.DigestPhase) {
		t.Helper()
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			d, err := tx.Bindings().ReadRuntimeDisplay(id)
			if err != nil {
				return err
			}
			if d == nil || d.Session != session || d.Activity == nil || d.Activity.Phase != phase || d.Activity.Runtime != *b.Session.Runtime {
				return fmt.Errorf("want %s, got %+v", phase, d)
			}
			if phase == "idle" && driver != "agy" && (d.Usage == nil || d.Usage.Tokens != map[string]uint64{"claude": 355113, "codex": 146577}[driver]) {
				return fmt.Errorf("usage missing: %+v", d.Usage)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("working")
	if change == "model" {
		// The provider can finish the old turn after the new prompt. The
		// stale Stop must not close this batch or offer its Digest.
		late := maps.Clone(stop)
		if driver == "agy" {
			late["conversationId"] = old
			late["finalModelOutput"] = "late reply"
		} else {
			late["session_id"] = old
			late["last_assistant_message"] = "late reply"
		}
		stage("late-stop", late)
		verify("late stop")
		check("working")
	}
	if driver == "agy" {
		path := filepath.Join(world, ".gemini", "antigravity-cli", "brain", session, ".system_generated", "logs", "transcript.jsonl")
		write(path, `{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":8,"output_tokens":2,"model":"gemini-4-argon","content":"fixture reply"}`+"\n")
		stop["transcriptPath"] = path
	} else {
		file, path := "claude-usage-sequence.jsonl", filepath.Join(world, "projects", "-workspace", session+".jsonl")
		if driver == "codex" {
			file, path = "codex-token-count.jsonl", filepath.Join(world, "sessions", "2026", "09", "29", "rollout-"+session+".jsonl")
		}
		raw, err := os.ReadFile(filepath.Join("testdata/runtime", file))
		if err != nil {
			t.Fatal(err)
		}
		data := string(raw)
		if driver == "claude" {
			data, _, _ = strings.Cut(data, "\n")
		}
		write(path, `{"type":"user"}`+"\n"+data+"\n")
		stop["transcript_path"] = path
	}
	if change == "quiet-only" {
		var recipient core.IdentityID = "11111111-1111-4111-8111-111111111111"
		now := hookNowMs()
		if err := store.Write(ctx, func(tx ports.StoreTx) error {
			return tx.Identities().Insert(core.Identity{ID: recipient, Name: "Reader", CanonicalName: "reader", Lifetime: core.LifetimeSaved}, now)
		}); err != nil {
			t.Fatal(err)
		}
		service := storage.NewRequestService(store, wallClock{})
		in := core.PrepareRequest{
			RequestID: "req_22222222-2222-4222-8222-222222222222", AttemptID: "33333333-3333-4333-8333-333333333333", Kind: core.RequestKindRequest,
			Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &id},
			Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient}, Recipient: &recipient,
			Message: "Confirm", ExpiresAtMs: now + 60000, RetentionDays: 1,
		}
		queued, err := service.EnqueueWithNotifications(ctx, in, core.NotificationPolicy{DeadlineMs: now + 1000, TimeoutMs: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.SubmitQuietResponseWithHint(ctx, core.SubmitResponse{RequestID: in.RequestID, Receipt: queued.Receipt, Body: "Done"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	stage("stop", stop)
	if change == "quiet-only" {
		stage("digest-stop", stop)
	}
	check("idle")
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if change == "quiet-only" {
		var held, claims int
		if err := db.QueryRowContext(ctx, `SELECT count(*),(SELECT count(*) FROM focus_checklists WHERE identity_id=?1) FROM focus_items i JOIN quiet_responses USING(request_id) WHERE i.identity_id=?1 AND i.checklist_id IS NULL`, id).Scan(&held, &claims); err != nil || held != 1 || claims != 0 {
			t.Fatalf("quiet Stop held=%d claims=%d: %v", held, claims, err)
		}
	}
	if driver == "agy" {
		// Agy records the first read as a baseline in consumption_sources.
		var locator string
		if err := db.QueryRowContext(ctx, `SELECT locator FROM consumption_sources WHERE identity_id=? AND binding_id=? AND session=? AND driver='agy' AND json_extract(latest,'$.consumption.inputTokens')=0 AND json_extract(latest,'$.consumption.outputTokens')=0`, id, b.ID, session).Scan(&locator); err != nil || locator != session+"/.system_generated/logs/transcript.jsonl" {
			t.Fatalf("agy usage: %q %v", locator, err)
		}
	}
	var lateReplies int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM recent_responses WHERE identity_id=? AND text='late reply'`, id).Scan(&lateReplies); err != nil || lateReplies != 0 {
		t.Fatalf("late replies %d %v", lateReplies, err)
	}
	var replies int
	if err = db.QueryRowContext(ctx, `SELECT count(*) FROM recent_responses r JOIN capture_entries e ON e.response_sequence=r.sequence
 JOIN capture_batches b ON b.id=e.batch_id WHERE r.identity_id=? AND b.binding_id=? AND r.session_id=? AND r.text='fixture reply' AND e.kind='final'`, id, b.ID, session).Scan(&replies); err != nil || replies != 1 {
		t.Fatalf("chat replies %d %v", replies, err)
	}
	if fence, err := store.DigestIdleBinding(ctx, id); err != nil || fence == nil || fence.ProviderSession != session || fence.Expected.ID != b.ID {
		t.Fatalf("Digest idle: %+v %v", fence, err)
	}
	send("exit")
	waitForPrivateFake(t, ctx, func() (bool, error) {
		return strings.Contains(server.Run("capture-pane", "-p", "-t", pane.PaneID), "turn-exit=0"), nil
	})
}
