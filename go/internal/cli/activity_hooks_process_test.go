package cli

import (
	"path/filepath"
	"reflect"
	"testing"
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
