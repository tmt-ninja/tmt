package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// activityRow returns the named row of an ls
// --json document.
func activityRow(t *testing.T, stdout, name string) map[string]any {
	t.Helper()
	identities, _ := jsonObject(t, stdout)["identities"].([]any)
	for _, item := range identities {
		if row, _ := item.(map[string]any); row["name"] == name {
			return row
		}
	}
	t.Fatalf("no %q in %s", name, stdout)
	return nil
}

func activityOf(t *testing.T, row map[string]any) map[string]any {
	t.Helper()
	session, _ := row["session"].(map[string]any)
	activity, _ := session["activity"].(map[string]any)
	if activity == nil {
		t.Fatalf("no activity in %v", row)
	}
	return activity
}

// Ported: <provider> projects prompt activity and queued Stop transitions.
func TestActivityHooksProcessTransitions(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				scenario.owner().jsonCommand("name", "Fixture owner", "-s")
				const session = "11111111-1111-4111-8111-111111111111"
				hook := func(event, turn, id string) map[string]any {
					step := map[string]any{"args": []string{"__hook", provider}, "input": map[string]any{
						"hook_event_name": event, "session_id": id, "turn_id": turn, "source": "startup",
						"reason": "other", "notification_type": "permission_prompt",
					}}
					if event == "Stop" {
						scenario.flushStep(step)
					}
					return step
				}
				h := func(event, turn string) map[string]any { return hook(event, turn, session) }
				// Each list is its own step map: a checkpoint or flag set on one
				// step must not reach another.
				var steps []map[string]any
				add := func(step map[string]any) {
					steps = append(steps, step, map[string]any{"args": []string{"ls", "--json"}})
				}
				steps = append(steps, map[string]any{"args": []string{"name", "Activity Reader", "-s", "--json"}})
				for _, step := range []map[string]any{h("SessionStart", "a"), h("UserPromptSubmit", "a"), h("UserPromptSubmit", "a"),
					h("Stop", "a"), h("Stop", "a"), h("UserPromptSubmit", "b"), hook("Stop", "a", "22222222-2222-4222-8222-222222222222")} {
					add(step)
				}
				if provider == "codex" {
					add(h("Stop", "a"))
					// An interrupt ends only its own turn (#3207): a late one is ignored,
					// a repeated one and the turn's own Stop are duplicates.
					add(h("Interrupt", "a"))
					// The matching Interrupt queues its activity update like Stop.
					add(scenario.flushStep(h("Interrupt", "b")))
					add(h("Interrupt", "b"))
					add(h("Stop", "b"))
				} else {
					// Manual denial emits no clearing hook. An unrelated notification
					// must leave the last waiting observation unchanged.
					add(h("Notification", "b"))
					add(h("Notification", "b"))
					idle := h("Notification", "b")
					idle["input"].(map[string]any)["notification_type"] = "idle_prompt"
					add(idle)
					add(h("PostToolUseFailure", "b"))
					add(h("Notification", "b"))
					for range 2 {
						measured := h("PostToolUse", "b")
						measured["measure"] = true
						add(measured)
					}
					add(h("Notification", "b"))
					add(h("UserPromptSubmit", "b"))
					add(h("Notification", "b"))
					add(h("Stop", "b"))
					add(h("PostToolUse", "b"))
				}
				results := scenario.run(provider, filepath.Join(w.sandbox, "home"), steps, nil)
				requireCleanResults(t, results, len(steps))
				row := func(index int) map[string]any { return activityRow(t, results[index].Stdout, "Activity Reader") }
				activity := func(index int) map[string]any { return activityOf(t, row(index)) }
				number := func(value any) float64 {
					n, ok := value.(float64)
					if !ok {
						t.Fatalf("not a number: %v", value)
					}
					return n
				}
				same := func(a, b int) {
					t.Helper()
					if !reflect.DeepEqual(activity(a), activity(b)) {
						t.Fatalf("activity %d %v != %d %v", a, activity(a), b, activity(b))
					}
				}
				state := func(index int, want string) {
					t.Helper()
					if got := activity(index)["state"]; got != want {
						t.Fatalf("activity %d state %v, want %s", index, got, want)
					}
				}
				working := func(index int) {
					t.Helper()
					a := activity(index)
					number(a["sinceMs"])
					number(a["lastActivityMs"])
					if a["state"] != "working" || !reflect.DeepEqual(a["providers"], map[string]any{}) {
						t.Fatalf("activity %d: %v", index, a)
					}
				}
				if !reflect.DeepEqual(activity(2), map[string]any{"state": "unknown", "sinceMs": nil, "lastActivityMs": nil, "providers": map[string]any{}}) {
					t.Fatalf("activity 2: %v", activity(2))
				}
				// The remembered harness names a full driver; the level is additive and advisory.
				if row(2)["driverSupport"] != "full" {
					t.Fatalf("driver support: %v", row(2))
				}
				working(4)
				if provider == "codex" {
					// A correlated prompt with the same turn ID remains a replay.
					same(6, 4)
				} else {
					// Claude supplies no turn ID: a verified prompt starts a new turn
					// even if the previous Stop was missed and activity is still working.
					working(6)
					if number(activity(6)["sinceMs"]) < number(activity(4)["lastActivityMs"]) || activity(6)["lastActivityMs"] != activity(6)["sinceMs"] {
						t.Fatalf("new turn %v after %v", activity(6), activity(4))
					}
				}
				state(8, "idle")
				if number(activity(8)["lastActivityMs"]) < number(activity(4)["lastActivityMs"]) {
					t.Fatalf("idle %v before %v", activity(8), activity(4))
				}
				same(10, 8)
				state(12, "working")
				same(14, 12)
				last := 36
				if provider == "codex" {
					last = 20
					same(16, 12)
					same(18, 12)
					state(20, "idle")
					if number(activity(20)["lastActivityMs"]) < number(activity(12)["lastActivityMs"]) {
						t.Fatalf("interrupt idle %v before %v", activity(20), activity(12))
					}
					same(22, 20)
					same(24, 20)
				} else {
					state(16, "waiting")
					number(activity(16)["sinceMs"])
					same(18, 16)
					same(20, 16)
					for index, want := range map[int]string{22: "working", 24: "waiting", 26: "working", 30: "waiting", 32: "working", 34: "waiting", 36: "idle"} {
						state(index, want)
					}
					same(28, 26)
					same(38, 36)
					for _, index := range []int{25, 27} {
						if results[index].ElapsedMs == nil {
							t.Fatalf("step %d was not measured: %+v", index, results[index])
						}
					}
				}
				id := row(4)["id"].(string)
				batches := map[string]int64{"claude": 4, "codex": 2}[provider]
				if got := w.rows("SELECT count(*) AS n FROM capture_batches WHERE identity_id = " + sqlText(id)); !reflect.DeepEqual(got, []map[string]any{{"n": batches}}) {
					t.Fatalf("capture batches %v, want %d", got, batches)
				}
				// The runtime has exited while its shell pane remains. A process
				// observation overrides the last provider working event without renewing it.
				scenario.waitRuntimeExit(provider)
				current := scenario.owner().run("ls", "--json")
				if current.ExitCode != 0 {
					t.Fatalf("ls: %+v", current)
				}
				ended := activityRow(t, string(current.Stdout), "Activity Reader")
				if a := activityOf(t, ended); a["state"] != "ended" || a["sinceMs"] != nil || ended["driverSupport"] != "full" ||
					a["lastActivityMs"] != activity(last)["lastActivityMs"] {
					t.Fatalf("ended %v, last %v", ended, activity(last))
				}
			})
		})
	}
}

// groupAlive reports whether any process of process group pgid remains.
func (w *cliProcessWorld) groupAlive(pgid int64) bool {
	w.t.Helper()
	return w.tool("/usr/bin/pgrep", "-g", strconv.FormatInt(pgid, 10)).ExitCode == 0
}

// Ported: a Stop returns while Core is locked and its queued activity
// commits after release.
func TestActivityHooksProcessStopUnderCoreLock(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		hook := func(event string) map[string]any {
			return map[string]any{"args": []string{"__hook", "claude"},
				"input": map[string]any{"hook_event_name": event, "session_id": "locked-session", "source": "startup"}}
		}
		checkpoint := filepath.Join(w.sandbox, "before-stop")
		stop := hook("Stop")
		stop["checkpoint"] = checkpoint
		read := func() string {
			data, err := json.Marshal(w.rows("SELECT driver_state FROM identity_session_preferences"))
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		pending := func() int64 {
			db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(filepath.Join(w.root, "hook-writes.db")))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var count int64
			if err := db.QueryRowContext(w.ctx, "SELECT count(*) FROM hook_writes").Scan(&count); err != nil {
				t.Fatal(err)
			}
			return count
		}
		wait := func(what string, done func() bool) {
			t.Helper()
			deadline := time.Now().Add(5 * time.Second)
			for !done() {
				if time.Now().After(deadline) {
					t.Fatalf("%s: timed out", what)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
		var before string
		var lock *sql.Conn
		var worker int64
		t.Cleanup(func() {
			if lock != nil {
				_, _ = lock.ExecContext(context.Background(), "ROLLBACK")
				_ = lock.Close()
			}
			if worker != 0 {
				// The owned Stop worker must exit before the world is removed.
				wait("owned Stop worker exited", func() bool { return !w.groupAlive(worker) })
			}
		})
		writer, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = writer.Close() })
		results := scenario.run("claude", filepath.Join(w.sandbox, "locked home"), []map[string]any{
			{"args": []string{"name", "Locked Activity", "-s"}}, hook("SessionStart"), hook("UserPromptSubmit"), stop,
		}, map[string]func(){checkpoint: func() {
			before = read()
			if !strings.Contains(before, "working") {
				t.Fatalf("before Stop %s", before)
			}
			conn, err := writer.Conn(w.ctx)
			if err == nil {
				lock = conn
				_, err = conn.ExecContext(w.ctx, "BEGIN IMMEDIATE")
			}
			if err != nil {
				t.Fatal(err)
			}
		}})
		// The Stop returned while the writer lock was held.
		if len(results) != 4 || *results[3].Code != 0 || results[3].Stdout != "" || results[3].Stderr != "" {
			t.Fatalf("Stop under lock %+v", results)
		}
		if read() != before || pending() != 1 {
			t.Fatalf("Stop wrote through the lock: %s, pending %d", read(), pending())
		}
		entries, err := os.ReadDir(w.root)
		if err != nil {
			t.Fatal(err)
		}
		var logs []string
		for _, entry := range entries {
			if regexp.MustCompile(`^hook-flush-[0-9a-f-]+\.log$`).MatchString(entry.Name()) {
				logs = append(logs, entry.Name())
			}
		}
		if len(logs) != 1 {
			t.Fatalf("flush logs %v", logs)
		}
		data, err := os.ReadFile(filepath.Join(w.root, logs[0]))
		if err != nil {
			t.Fatal(err)
		}
		match := regexp.MustCompile(`(?m)^flusher_pid=(\d+)$`).FindStringSubmatch(string(data))
		if match == nil {
			t.Fatalf("flush log %s", data)
		}
		worker, _ = strconv.ParseInt(match[1], 10, 64)
		if !w.groupAlive(worker) {
			t.Fatalf("flusher %d is not running", worker)
		}
		if _, err := lock.ExecContext(w.ctx, "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
		_ = lock.Close()
		lock = nil
		wait("queued Stop committed and its owned worker exited", func() bool { return pending() == 0 && !w.groupAlive(worker) })
		if !strings.Contains(read(), "idle") {
			t.Fatalf("after release %s", read())
		}
	})
}

// formsOf returns a forms.list result's forms, with each generated formId,
// identityId and openedMs checked for shape and removed.
func formsOf(t *testing.T, stdout, identity string) []any {
	t.Helper()
	forms, ok := jsonObject(t, stdout)["forms"].([]any)
	if !ok {
		t.Fatalf("forms.list %s", stdout)
	}
	for _, item := range forms {
		form := item.(map[string]any)
		id, _ := form["formId"].(string)
		owner, _ := form["identityId"].(string)
		if _, ok := form["openedMs"].(float64); !ok || id == "" || owner == "" || identity != "" && owner != identity {
			t.Fatalf("form %v", form)
		}
		delete(form, "formId")
		delete(form, "identityId")
		delete(form, "openedMs")
	}
	return forms
}

// Ported: Claude form hooks record forms that close with waiting and refuse
// every answer (#6424), with its Agy row.
func TestActivityHooksProcessClaudeForms(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		const session = "33333333-3333-4333-8333-333333333333"
		hook := func(event string, extra map[string]any) map[string]any {
			input := map[string]any{"hook_event_name": event, "session_id": session, "source": "startup"}
			for key, value := range extra {
				input[key] = value
			}
			step := map[string]any{"args": []string{"__hook", "claude"}, "input": input}
			if event == "Stop" {
				scenario.flushStep(step)
			}
			return step
		}
		api := func(operation string, input map[string]any) map[string]any {
			return map[string]any{"args": []string{"api"}, "input": map[string]any{"version": 1, "operation": operation, "input": input}}
		}
		list := func() map[string]any { return api("forms.list", map[string]any{}) }
		question := map[string]any{"question": "Which file?", "header": "File", "multiSelect": false,
			"options": []any{map[string]any{"label": "a.txt", "description": "first"}, map[string]any{"label": "b.txt"}}}
		home := filepath.Join(w.sandbox, "forms home")
		results := scenario.run("claude", home, []map[string]any{
			{"args": []string{"name", "Form Reader", "-s", "--json"}},
			hook("SessionStart", nil), hook("UserPromptSubmit", nil),
			hook("PreToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_use_id": "toolu_q", "tool_input": map[string]any{"questions": []any{question}}}),
			list(), // 4: the open question
			api("forms.answer", map[string]any{"formId": "00000000-0000-4000-8000-000000000000", "answer": map[string]any{"choices": []any{[]any{0}}}}), // 5: unknown form
			hook("PostToolUse", map[string]any{"tool_name": "AskUserQuestion", "tool_use_id": "toolu_q"}),
			list(), // 7: answered in the pane, so closed
			hook("PermissionRequest", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}),
			list(), // 9: the permission form
			hook("Stop", nil),
			list(), // 11: the turn ended
			hook("UserPromptSubmit", nil),
			hook("PreToolUse", map[string]any{"tool_name": "ExitPlanMode", "tool_use_id": "toolu_p", "tool_input": map[string]any{"plan": "1. write hello.txt"}}),
			list(), // 14: the plan approval
		}, nil)
		if len(results) != 15 {
			t.Fatalf("%d results", len(results))
		}
		// Hooks decide nothing: each prints nothing and succeeds.
		for _, index := range []int{3, 6, 8, 10, 13} {
			if r := results[index]; *r.Code != 0 || r.Stdout != "" || r.Stderr != "" {
				t.Fatalf("hook %d %+v", index, r)
			}
		}
		opened := []any{map[string]any{"kind": "question", "questions": []any{map[string]any{"text": "Which file?", "header": "File", "choice": "single",
			"options": []any{map[string]any{"label": "a.txt", "description": "first"}, map[string]any{"label": "b.txt"}}, "freeText": true}},
			"truncated": false, "answerable": false, "answerIn": "terminal"}}
		if got := formsOf(t, results[4].Stdout, ""); !reflect.DeepEqual(got, opened) {
			t.Fatalf("open question %v", got)
		}
		if field(jsonObject(t, results[5].Stdout), "error.code") != "FORM_NOT_FOUND" {
			t.Fatalf("answer %+v", results[5])
		}
		for _, index := range []int{7, 11} {
			if got := formsOf(t, results[index].Stdout, ""); len(got) != 0 {
				t.Fatalf("forms %d %v", index, got)
			}
		}
		if got := formsOf(t, results[9].Stdout, ""); len(got) != 1 {
			t.Fatalf("permission forms %v", got)
		} else {
			requireSubset(t, got[0].(map[string]any), map[string]any{"kind": "permission", "answerable": false,
				"tool": map[string]any{"name": "Bash", "summary": `{"command":"ls"}`}})
		}
		if got := formsOf(t, results[14].Stdout, ""); len(got) != 1 {
			t.Fatalf("plan forms %v", got)
		} else {
			requireSubset(t, got[0].(map[string]any), map[string]any{"kind": "planApproval", "plan": "1. write hello.txt"})
		}

		// Agy row (#6424): PreToolUse ask_question opens a question form and
		// PostToolUse / PreInvocation close it. Provenance:
		// agy-customizations/docs/hooks.md and Antigravity CLI's ask_question schema.
		const agySession = "44444444-4444-4444-8444-444444444444"
		agyHook := func(input map[string]any) map[string]any {
			input["conversationId"] = agySession
			return map[string]any{"args": []string{"__hook", "agy"}, "input": input}
		}
		agyAsk := func(id string) map[string]any {
			return agyHook(map[string]any{"hookEventName": "PreToolUse", "toolCall": map[string]any{"id": id, "name": "ask_question",
				"args": map[string]any{"questions": []any{map[string]any{"question": "Which file?", "is_multi_select": false, "options": []any{"a.txt", "b.txt"}}}}}})
		}
		agyPane := scenario.shell()
		agyIdentity := scenario.callerIn(agyPane).jsonCommand("name", "Agy Form Reader", "-s")["id"].(string)
		agyList := func() map[string]any { return api("forms.list", map[string]any{"identityId": agyIdentity}) }
		steps, report := scenario.writeScenario("agy-forms", []map[string]any{
			agyHook(map[string]any{}), agyHook(map[string]any{"invocationNum": 1}), agyAsk("call_q1"), agyList(),
			agyHook(map[string]any{"hookEventName": "PostToolUse", "toolCall": map[string]any{"id": "call_q1", "name": "ask_question", "args": map[string]any{}}}),
			agyList(), agyAsk("call_q2"), agyList(), agyHook(map[string]any{"invocationNum": 2}), agyList(),
		})
		agy := scenario.launchIn(agyPane, home, report, nil, scenario.runtime["agy"], w.executable, steps, report)
		if len(agy) != 10 {
			t.Fatalf("%d agy results", len(agy))
		}
		for _, index := range []int{2, 4, 6, 8} {
			if r := agy[index]; *r.Code != 0 || strings.TrimSpace(r.Stdout) != "{}" || r.Stderr != "" {
				t.Fatalf("agy hook %d %+v", index, r)
			}
		}
		agyOpened := []any{map[string]any{"kind": "question", "questions": []any{map[string]any{"text": "Which file?", "choice": "single",
			"options": []any{map[string]any{"label": "a.txt"}, map[string]any{"label": "b.txt"}}, "freeText": true}},
			"truncated": false, "answerable": false, "answerIn": "terminal"}}
		if got := formsOf(t, agy[3].Stdout, agyIdentity); !reflect.DeepEqual(got, agyOpened) {
			t.Fatalf("agy question %v", got)
		}
		for index, want := range map[int]int{5: 0, 7: 1, 9: 0} {
			if got := formsOf(t, agy[index].Stdout, agyIdentity); len(got) != want {
				t.Fatalf("agy forms %d %v, want %d", index, got, want)
			}
		}
	})
}
