//go:build darwin || linux

package cli

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestCodexChannelHooksProcess(t *testing.T) {
	if os.Getenv("TMT_TEST_CODEX_BARRIER") == "1" {
		waitForCodexStop(t)
		return
	}
	if flavor.Trial {
		t.Skip("channels are not in the trial build")
	}
	t.Parallel()
	for _, name := range []string{"eager", "model_resume"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) { w.newCodexChannelWorld().exerciseModel(name == "eager") })
		})
	}
	t.Run("atomic_publication", func(t *testing.T) {
		t.Parallel()
		codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			c := w.newCodexChannelWorld()
			s := c.start("AtomicDigest", "on", map[string]string{"MOCK_DIGEST_HOOKS": "1", "MOCK_TRUST_HOOKS": "0"})
			c.ready(s)
			defer c.quitAndCheck(s)
			dest := s.log + ".digest-step"
			absent := func() {
				if _, err := os.Stat(dest); !os.IsNotExist(err) {
					t.Fatalf("watched path must be absent: %v", err)
				}
			}
			writes := 0
			s.prepareDigestStep(t, map[string]string{"name": "atomic-publication"}, func(t *testing.T, path, data string) {
				if path == dest {
					t.Fatal("preparing on watched path")
				}
				writeFixture(t, path, "")
				absent()
				writeFixture(t, path, data)
				absent()
				writes++
			})
			done := s.onlyEvent(t, "digest-step-done", 5*time.Second)
			if writes != 1 || done["step"] != "atomic-publication" || len(s.events(t, "digest-skipped")) != 1 || len(s.events(t, "digest-handler")) != 0 {
				t.Fatalf("preparations %d, done %v", writes, done)
			}
			absent()
		})
	})
	for _, mode := range []string{"off", "on"} {
		for _, variant := range []string{"default", "setup", "legacy"} {
			t.Run("digest/"+mode+"/"+variant, func(t *testing.T) {
				t.Parallel()
				codexChannelRuntime(t, func(t *testing.T, w *cliProcessWorld) { w.newCodexChannelWorld().exerciseDigest(mode, variant) })
			})
		}
	}
}

func (s codexSession) onlyEvent(t *testing.T, name string, bound time.Duration) map[string]any {
	t.Helper()
	var events []map[string]any
	waitWithin(t, bound, name, func() bool { events = s.events(t, name); return len(events) == 1 })
	return events[0]
}

func (c *codexChannelWorld) quitAndCheck(s codexSession) {
	c.w.t.Helper()
	c.quit(s)
	waitWithin(c.w.t, 5*time.Second, "channel cleanup", func() bool { return len(c.records()) == 0 })
}

func (c *codexChannelWorld) exerciseDigest(mode, variant string) {
	w, t := c.w, c.w.t
	owner := field(w.jsonCommand("identity", "create", "DigestOwner"), "identity.id").(string)
	var trace *tmuxTrace
	if mode == "on" {
		c.base, trace = traceTmux(t, c.base)
	}
	env := map[string]string{"MOCK_DIGEST_HOOKS": "1", "MOCK_TRUST_HOOKS": "1", "MOCK_AUTOREPLY": "0", "MOCK_DIGEST_SETUP": "0", "MOCK_LEGACY_HOOKS": "0"}
	switch variant {
	case "setup":
		env["MOCK_DIGEST_SETUP"] = "1"
	case "legacy":
		env["MOCK_LEGACY_HOOKS"] = "1"
	}
	var s codexSession
	var definitions any
	var session string
	for _, resume := range []bool{false, true} {
		source := "startup"
		if resume {
			s = c.resume(s, "FocusedCodex", mode, env)
			source = "resume"
		} else {
			s = c.start("FocusedCodex", mode, env)
		}
		c.ready(s)
		got := s.onlyEvent(t, "digest-definitions", 5*time.Second)["hooks"]
		if resume && !reflect.DeepEqual(got, definitions) {
			t.Fatalf("hook definitions changed: %v -> %v", definitions, got)
		}
		definitions = got
		s.digestStep(t, "start", map[string]any{"hookEvent": "SessionStart", "source": source})
		if trace != nil {
			trace.clear()
		}
		id, _ := s.events(t, "digest-step-done")[0]["session"].(string)
		if id == "" || resume && id != session {
			t.Fatalf("session %v -> %v", session, id)
		}
		session = id
		s.digestStep(t, "prompt", map[string]any{"hookEvent": "UserPromptSubmit"})
		for _, step := range []string{"start", "prompt"} {
			if len(s.handlers(t, step)) != 1 {
				t.Fatalf("%s handlers %v", step, s.handlers(t, step))
			}
		}
		c.deliverHeldRequests(s, owner, variant, session, resume, trace)
		c.quitAndCheck(s)
	}
}

func (s codexSession) digestStep(t *testing.T, name string, fields map[string]any) {
	t.Helper()
	fields["name"] = name
	s.publishDigestStep(t, fields)
	waitWithin(t, 10*time.Second, name, func() bool {
		return slices.ContainsFunc(s.events(t, "digest-step-done"), func(e map[string]any) bool { return e["step"] == name })
	})
}

func (s codexSession) handlers(t *testing.T, step string) []map[string]any {
	return slices.DeleteFunc(s.events(t, "digest-handler"), func(e map[string]any) bool { return e["step"] != step })
}

// A successful legacy Stop can write nothing. Compare its one-shot claim
// and launch diagnostic across the boundary without logging session IDs,
// provider input, handler commands or checklist text.
func (w *cliProcessWorld) codexNoticeState(id, session string) string {
	hash := sha256.Sum256([]byte(session))
	marker := "present"
	if _, err := os.Lstat(filepath.Join(w.root, "hook-notices", fmt.Sprintf("codex-%x", hash[:16]))); os.IsNotExist(err) {
		marker = "absent"
	} else if err != nil {
		marker = "unreadable"
	}
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(w.database))
	if err != nil {
		return fmt.Sprintf("marker=%s open=%v", marker, err)
	}
	defer db.Close()
	var state string
	ctx, cancel := context.WithTimeout(w.ctx, 250*time.Millisecond)
	defer cancel()
	err = db.QueryRowContext(ctx, `SELECT json_object(
   'runtime',b.runtime_state,'observedMatch',b.observed_provider_session_id=?1,
   'rememberedMatch',p.remembered_harness='codex' AND p.provider_session_id=?1,
   'launch',l.status,'step',l.step,'reason',l.reason,'detail',l.detail,
   'providerMatch',l.provider_pid=b.runtime_pid AND l.provider_start=b.runtime_start_identity)
 FROM bindings b LEFT JOIN identity_session_preferences p ON p.identity_id=b.identity_id
 LEFT JOIN launch_observations l ON l.binding_id=b.id AND l.driver='codex'
   AND l.owner_pid=b.launch_owner_pid AND l.owner_start=b.launch_owner_start_identity
 WHERE b.identity_id=?2`, session, id).Scan(&state)
	if err != nil {
		return fmt.Sprintf("marker=%s launch read=%v", marker, err)
	}
	return fmt.Sprintf("marker=%s state=%s", marker, state)
}

func (s codexSession) checkNotices(t *testing.T, wantLegacy bool, onMismatch func()) {
	t.Helper()
	var notices []any
	for _, e := range s.events(t, "digest-handler") {
		if out, _ := e["stdout"].(string); out != "" {
			doc := jsonValue(t, []byte(out)).(map[string]any)
			if doc["systemMessage"] != nil {
				notices = append(notices, doc)
			}
		}
	}
	var want []any
	if wantLegacy {
		want = []any{map[string]any{"systemMessage": "tmt: This session was started by an older tmt. Restart it to use the current hooks."}}
	}
	continuations := s.events(t, "digest-continuation")
	if !reflect.DeepEqual(notices, want) || len(continuations) != 0 {
		t.Errorf("notices %v, continuations %v", notices, continuations)
		if onMismatch != nil {
			onMismatch()
		}
		t.FailNow()
	}
}

func (c *codexChannelWorld) deliverHeldRequests(s codexSession, owner, variant, session string, resume bool, trace *tmuxTrace) {
	w, t := c.w, c.w.t
	id := w.rows("SELECT id FROM identities WHERE name='FocusedCodex'")[0]["id"].(string)
	// Like the Docker API client, keep the private tmux tool path for
	// delivery but supply no caller pane or inherited server.
	caller := c.base.withoutPane()
	delete(caller.env, "TMUX")
	api := func(op string, input map[string]any) map[string]any {
		t.Helper()
		client := *caller
		var cancel context.CancelFunc
		client.ctx, cancel = context.WithTimeout(caller.ctx, 5*time.Second)
		defer cancel()
		r := client.api("digest."+op, input, "")
		if r.status != 0 {
			t.Fatalf("%s: %+v", op, r)
		}
		return r.body
	}
	rev := 0
	if resume {
		rev = 2
	}
	policy := map[string]any{"identityId": id, "ownerIdentityId": owner, "setterIdentityId": owner, "expectedRevision": rev}
	set := maps.Clone(policy)
	set["untilMs"] = time.Now().Add(10 * time.Minute).UnixMilli()
	if r := api("policy.set", set); r["active"] != true {
		t.Fatalf("set %v", r)
	}
	texts := []string{"First ordered decision", "Second ordered review"}
	var requests []string
	for i, kind := range []string{"decision", "review"} {
		r := c.base.jsonCommand("talk", "FocusedCodex", texts[i], "--kind", kind, "--detach")
		if r["status"] != "queued" || r["digest"] != true {
			t.Fatalf("held %v", r)
		}
		requests = append(requests, sqlText(r["requestId"].(string)))
	}
	batch := func() []map[string]any {
		return w.rows("SELECT state FROM focus_checklists WHERE identity_id=" + sqlText(id) + " ORDER BY created_at_ms,id")
	}
	before := len(batch())
	target := map[string]any{"identityId": id}
	checkpoint := api("checklist.history", target)["throughSequence"].(float64)
	s.digestStep(t, "stale", map[string]any{"session": "stale-session"})
	s.digestStep(t, "recursive", map[string]any{"active": true})
	s.digestStep(t, "subagent", map[string]any{"hookEvent": "SubagentStop"})
	if len(batch()) != before {
		t.Fatal("unexpected checklist")
	}
	s.checkNotices(t, false, nil)
	s.digestStep(t, "working-again", map[string]any{"hookEvent": "UserPromptSubmit", "turn": "working-again"})
	var bypass []string
	for _, args := range [][]string{{"urgent bypass", "--urgent"}, {"owner bypass", "--identity", owner}} {
		r := c.base.jsonCommand(append([]string{"talk", "FocusedCodex", "--detach"}, args...)...)
		if _, ok := r["digest"]; ok {
			t.Fatalf("bypass %v", r)
		}
		bypass = append(bypass, sqlText(r["requestId"].(string)))
	}
	waitWithin(t, 10*time.Second, "bypasses settled and checklist released", func() bool {
		if len(w.rows("SELECT 1 FROM request_attempts WHERE request_id IN ("+strings.Join(bypass, ",")+") AND status IN ('prepared','sending')")) != 0 {
			return false
		}
		p := api("policy.show", map[string]any{"identities": []string{id}})["policies"].([]any)[0].(map[string]any)
		v, exists := p["activeChecklist"]
		return exists && v == nil
	})
	// A bypass can deliver a held request itself. Only flush work still
	// outstanding after both bypasses settle and the boundary Stop runs.
	wantLegacy := variant == "legacy" && !resume
	var prior string
	if wantLegacy {
		prior = w.codexNoticeState(id, session)
	}
	started := time.Now()
	s.digestStep(t, "boundary", map[string]any{"turn": "working-again"})
	s.checkNotices(t, wantLegacy, func() {
		t.Logf("boundary Stop channel=%t variant=%s resume=%t wantLegacy=%t elapsed=%s before=[%s] after=[%s]",
			s.channel, variant, resume, wantLegacy, time.Since(started), prior, w.codexNoticeState(id, session))
		for _, done := range s.events(t, "digest-step-done") {
			if done["step"] == "boundary" {
				t.Logf("boundary thread matches SessionStart=%t", done["session"] == session)
			}
		}
		for _, handler := range s.events(t, "digest-handler") {
			command, _ := handler["command"].(string)
			stdout, _ := handler["stdout"].(string)
			stderr, _ := handler["stderr"].(string)
			t.Logf("handler step=%v legacy=%t ok=%v exit=%v signal=%v stdoutBytes=%d stderrBytes=%d",
				handler["step"], strings.Contains(command, " __focus-hook "), handler["ok"], handler["exitCode"], handler["signal"], len(stdout), len(stderr))
		}
		t.Logf("checklists before=%d now=%v queue=%+v", before, batch(), pendingClaudeWrites(t, w.root))
	})
	api("checklist.dueNow", target)
	for i, request := range requests {
		captured := func() []map[string]any {
			return w.rows("SELECT prompt_text FROM request_passthrough WHERE request_id=" + request + " AND records_reply=1")
		}
		if len(captured()) == 0 {
			if r := api("checklist.flush", target); r["state"] != "delivered" {
				t.Fatalf("flush %v, handlers %v", r, s.handlers(t, "boundary"))
			}
		}
		turn := fmt.Sprintf("held-%d", i)
		rows := captured()
		if !s.channel && len(rows) == 0 {
			// The line alone starts no capture. Its prompt hook hands over the
			// checklist and binds the capture to that turn.
			lines := slices.DeleteFunc(s.events(t, "paste"), func(e map[string]any) bool {
				line, _ := e["line"].(string)
				return !strings.HasPrefix(line, "▚ TMT · 1 item waiting · ")
			})
			if len(lines) != i+1 {
				t.Fatalf("wake lines %v", lines)
			}
			line := lines[i]["line"].(string)
			s.digestStep(t, turn, map[string]any{"hookEvent": "UserPromptSubmit", "turn": turn, "prompt": line})
			var text string
			for _, e := range s.handlers(t, turn) {
				if out, _ := e["stdout"].(string); out != "" {
					text = field(jsonObject(t, out), "hookSpecificOutput.additionalContext").(string)
				}
			}
			if strings.Count(text, "TMT Digest checklist") != 1 || !strings.Contains(text, texts[i]) || strings.Contains(text, texts[1-i]) ||
				!strings.Contains(text, "your final message is recorded as the reply") || strings.Contains(text, "--receipt") {
				t.Fatalf("context %q", text)
			}
			if rows := w.rows("SELECT bound_turn,state,prompt_text FROM request_passthrough WHERE request_id=" + request); len(rows) != 1 ||
				rows[0]["bound_turn"] != turn || rows[0]["state"] != "bound" || rows[0]["prompt_text"] != line {
				t.Fatalf("capture %v", rows)
			}
			s.digestStep(t, turn+"-stop", map[string]any{"turn": turn})
			continue
		}
		if len(rows) != 1 {
			t.Fatalf("expected one captured prompt for %s, got %v", request, rows)
		}
		text := rows[0]["prompt_text"].(string)
		if s.channel && len(slices.DeleteFunc(s.events(t, "queue"), func(e map[string]any) bool { return e["content"] != text })) != 1 {
			t.Fatalf("expected one queue entry for %q", text)
		}
		if strings.Count(text, "TMT Digest checklist") != 1 || !strings.Contains(text, texts[i]) || strings.Contains(text, texts[1-i]) ||
			!strings.Contains(text, "your final message is recorded as the reply") || strings.Contains(text, "--receipt") {
			t.Fatalf("prompt %q", text)
		}
		s.digestStep(t, turn, map[string]any{"hookEvent": "UserPromptSubmit", "turn": turn, "prompt": text})
		s.digestStep(t, turn+"-stop", map[string]any{"turn": turn})
	}
	if trace != nil && (trace.count("list-panes") == 0 || len(writes(trace, s.pane)) != 0 || len(s.events(t, "paste")) != 0) {
		t.Fatalf("unexpected transport: %v", trace.invocations())
	}
	if rows := batch()[before:]; !reflect.DeepEqual(rows, []map[string]any{{"state": "delivered"}, {"state": "delivered"}}) {
		t.Fatalf("checklists %v", rows)
	}
	history := func(after any) map[string]any {
		return api("checklist.history", map[string]any{"identityId": id, "after": after})
	}
	h := history(checkpoint)
	checkCodexHistory(t, h["checklists"].([]any), checkpoint)
	if more := history(h["throughSequence"])["checklists"].([]any); len(more) != 0 {
		t.Fatalf("additional history %v", more)
	}
	if len(w.rows("SELECT 1 FROM request_responses WHERE request_id IN ("+strings.Join(requests, ",")+")")) != 0 {
		t.Fatal("unexpected replies")
	}
	stops := s.handlers(t, "boundary")
	if len(stops) != 2 {
		t.Fatalf("stops %v", stops)
	}
	for _, e := range stops {
		if e["ok"] != true || e["stderr"] != "" {
			t.Fatalf("stop %v", e)
		}
	}
	state := w.rows("SELECT driver_state FROM identity_session_preferences WHERE identity_id=" + sqlText(id))[0]["driver_state"].(string)
	if _, exists := jsonValue(t, []byte(state)).(map[string]any)["consumption"]; variant != "setup" && exists {
		t.Fatalf("consumption %s", state)
	}
	s.digestStep(t, "empty", map[string]any{"turn": "held-1"})
	s.checkNotices(t, variant == "legacy" && !resume, nil)
	policy["expectedRevision"] = rev + 1
	if r := api("policy.clear", policy); r["active"] != false {
		t.Fatalf("clear %v", r)
	}
}

func checkCodexHistory(t *testing.T, rows []any, checkpoint float64) {
	t.Helper()
	if len(rows) != 2 {
		t.Fatalf("history %v", rows)
	}
	var previous float64
	for i, row := range rows {
		r := row.(map[string]any)
		for _, key := range []string{"claimedAtMs", "settledAtMs", "settlementSequence"} {
			if _, ok := r[key].(float64); !ok {
				t.Fatalf("missing %s: %v", key, r)
			}
		}
		next, present := r["nextItemAfter"]
		items := r["items"].([]any)
		if !present || next != nil || len(items) != 1 || r["settlementSequence"].(float64) <= checkpoint ||
			r["outcome"] != "delivered" || r["opportunity"] != "idle" ||
			r["sealedCount"] != float64(1) || r["retainedCount"] != float64(1) || r["membershipComplete"] != true {
			t.Fatalf("history %v", r)
		}
		item := items[0].(map[string]any)
		if !slices.Equal(slices.Sorted(maps.Keys(item)), []string{"contextObservedAtMs", "contextTokensAtArrival", "createdAtMs", "phaseAtArrival", "sequence"}) {
			t.Fatalf("item %v", item)
		}
		seq := item["sequence"].(float64)
		if i > 0 && seq <= previous {
			t.Fatalf("out of order %v", rows)
		}
		previous = seq
	}
}

// The fixture runs this helper as the queue barrier, passing the same directory
// and schema arguments as the Docker wait-hook-flush script.
func waitForCodexStop(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 {
		t.Fatalf("barrier arguments %q", args)
	}
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(filepath.Join(args[0], "hook-writes.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version string
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != args[1] {
		t.Fatalf("queue version %s: %v", version, err)
	}
	waitWithin(t, 5*time.Second, "queued Stop acknowledged", func() bool {
		var n int
		return db.QueryRow("SELECT count(*) FROM hook_writes").Scan(&n) == nil && n == 0
	})
}

func (c *codexChannelWorld) exerciseModel(eager bool) {
	w, t := c.w, c.w.t
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	barrier := filepath.Join(t.TempDir(), "wait-stop")
	if err := clitest.LinkScript(barrier, "#!/bin/sh\nunset TMUX TMUX_PANE\nexport TMT_TEST_CODEX_BARRIER=1\nexec "+shellWord(exe)+" \"$@\" >&2\n"); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"MOCK_ACTIVITY_HOOKS": "1", "MOCK_HOOK_FLUSH_WAIT": string(mustJSON(t, map[string]string{"node": barrier, "script": "-test.run=^TestCodexChannelHooksProcess$", "directory": w.root}))}
	name, model := "HookModel", "fixture-first-model"
	if eager {
		name, model = "EagerHook", "fixture-eager-model"
		env["MOCK_EAGER_HOOK_MODEL"] = model
	} else {
		env["MOCK_HOOK_MODEL"] = model
		env["TMT_HOOK_DEBUG"] = "1"
	}
	var trace *tmuxTrace
	c.base, trace = traceTmux(t, c.base)
	s := c.start(name, "on", env)
	c.ready(s)
	original := field(c.records()[0], "ready.thread")
	for _, resume := range []bool{false, true} {
		if resume {
			model = "fixture-resumed-model"
			env["MOCK_HOOK_MODEL"] = model
			s = c.resume(s, name, "on", env)
			c.ready(s)
			events := s.events(t, "thread-resume")
			if len(s.events(t, "thread-start")) != 0 || len(events) != 1 || field(events[0], "params.threadId") != original || field(events[0], "params.model") != "fixture-first-model" {
				t.Fatalf("resume events %v", events)
			}
			args := s.events(t, "started")[0]["args"].([]any)
			i := slices.Index(args, any("-m"))
			if args[0] != "resume" || !slices.Contains(args, any("--remote")) || i < 0 || i+1 >= len(args) || args[i+1] != "fixture-first-model" || args[len(args)-1] != original {
				t.Fatalf("resume args %v", args)
			}
		}
		record := c.records()[0]
		if field(record, "ready.thread") != original {
			t.Fatalf("wrong thread %v", record)
		}
		pid := int64(field(record, "foreground.process.pid").(float64))
		server := int64(field(record, "ready.server.pid").(float64))
		trace.clear()
		if !eager {
			c.base.jsonCommand("talk", name, "observe hook model", "--detach")
		}
		hook := s.onlyEvent(t, "hook", 10*time.Second)
		if hook["ok"] != true || hook["stderr"] != "" || hook["thread"] != original || eager && hook["elapsedMs"].(float64) >= 2500 {
			t.Fatalf("SessionStart %v", hook)
		}
		doc := jsonValue(t, []byte(hook["stdout"].(string))).(map[string]any)
		if !strings.Contains(field(doc, "hookSpecificOutput.additionalContext").(string), name) {
			t.Fatalf("hook output %v", doc)
		}
		snapshot := func() map[string]any {
			row := w.rows("SELECT b.runtime_state,b.runtime_pid,b.runtime_start_identity,b.observed_provider_session_id,p.provider_session_id,p.driver_state FROM bindings b JOIN identity_session_preferences p ON b.identity_id=p.identity_id JOIN identities i ON i.id=b.identity_id WHERE i.name=" + sqlText(name))[0]
			if row["runtime_pid"] != pid || row["runtime_start_identity"] != field(record, "foreground.process.start") || pid == server {
				t.Fatalf("foreground %v, stored %v", record, row)
			}
			row["driver"] = jsonValue(t, []byte(row["driver_state"].(string)))
			return row
		}
		saved := snapshot()
		if saved["observed_provider_session_id"] != original || saved["provider_session_id"] != original || field(saved, "driver.model") != model {
			t.Fatalf("model %s thread %v saved %v", model, original, saved)
		}
		if eager {
			c.base.jsonCommand("talk", name, "prove verified Stop", "--detach")
		}
		c.checkTurn(s, snapshot)
		bound := 5 * time.Second
		if eager {
			bound = 10 * time.Second
			if len(s.events(t, "thread-start")) != 1 || len(s.events(t, "thread-resume")) != 0 {
				t.Fatal("expected one fresh thread")
			}
		} else if !reflect.DeepEqual(field(c.records()[0], "foreground.process"), field(record, "foreground.process")) || len(s.events(t, "queue")) != 1 || len(s.events(t, "paste")) != 0 || len(writes(trace, s.pane)) != 0 {
			t.Fatalf("foreground changed or delivery bypassed channel: %v", trace.invocations())
		}
		c.quit(s)
		waitWithin(t, bound, "owned app-server and enrollment gone", func() bool { return !w.processAlive(server) && len(c.records()) == 0 })
		if eager {
			return
		}
	}
}

func (c *codexChannelWorld) checkTurn(s codexSession, snapshot func() map[string]any) {
	w, t := c.w, c.w.t
	check := func(event string, bound time.Duration, state string) {
		t.Helper()
		result := s.onlyEvent(t, event, bound)
		row := snapshot()
		// The prompt may name requests that still wait. How many depends on
		// whether a capture of one is still live.
		waiting := event == "prompt-hook" && strings.Contains(result["stdout"].(string), `"additionalContext":"Waiting for your reply: `)
		if result["ok"] != true || result["stderr"] != "" || result["stdout"] != "" && !waiting || row["runtime_state"] != "running" || field(row, "driver.activity.state") != state {
			t.Fatalf("%s %v, snapshot %v", event, result, row)
		}
	}
	check("prompt-hook", 10*time.Second, "working")
	deadline := time.Now().Add(10 * time.Second)
	func() {
		writer, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Close()
		conn, err := writer.Conn(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err = conn.ExecContext(w.ctx, "BEGIN IMMEDIATE"); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := conn.ExecContext(w.ctx, "ROLLBACK"); err != nil {
				t.Error(err)
			}
		}()
		writeFixture(t, s.log+".finish-turn", "")
		if event := s.onlyEvent(t, "stop-queued", time.Until(deadline)); event["ok"] != true {
			t.Fatalf("queued %v", event)
		}
		queue, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(filepath.Join(w.root, "hook-writes.db")))
		if err != nil {
			t.Fatal(err)
		}
		defer queue.Close()
		var count int
		if err := queue.QueryRowContext(w.ctx, "SELECT count(*) FROM hook_writes").Scan(&count); err != nil || count < 1 || field(snapshot(), "driver.activity.state") != "working" {
			t.Fatalf("pending %d: %v", count, err)
		}
		waitWithin(t, time.Until(deadline), "Stop acknowledgment barrier", func() bool { return len(s.events(t, "stop-waiting")) == 1 || len(s.events(t, "stop-hook")) == 1 })
		if len(s.events(t, "stop-hook")) != 0 || len(s.events(t, "stop-waiting")) != 1 {
			t.Fatal("Stop acknowledged while writer held")
		}
	}()
	check("stop-hook", time.Until(deadline), "idle")
}
